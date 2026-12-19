# The control plane on Azure Container Apps with a managed Postgres. The gateway and toolbox are not here: a gateway
# runs next to the agents it guards.

resource "azurerm_resource_group" "this" {
  name     = "${var.name}-rg"
  location = var.location
}

resource "azurerm_log_analytics_workspace" "this" {
  name                = "${var.name}-logs"
  location            = azurerm_resource_group.this.location
  resource_group_name = azurerm_resource_group.this.name
  retention_in_days   = 30
}

resource "azurerm_container_app_environment" "this" {
  name                       = "${var.name}-env"
  location                   = azurerm_resource_group.this.location
  resource_group_name        = azurerm_resource_group.this.name
  log_analytics_workspace_id = azurerm_log_analytics_workspace.this.id
}

resource "random_password" "secret" {
  for_each = toset(["postgres", "app_db", "relay_db", "admin_token", "compiler_token", "judge_token"])
  length   = 40
  special  = false
}

# The compiler signs rule bundles. Gateways pin the public half, so the key has to survive restarts. It is also kept
# in Terraform state, so protect the state. TODO(phase-2b): keep it in Key Vault.
resource "tls_private_key" "signing" {
  algorithm   = "ECDSA"
  ecdsa_curve = "P256"
}

resource "random_string" "suffix" {
  length  = 6
  special = false
  upper   = false
}

resource "azurerm_postgresql_flexible_server" "this" {
  name                          = "${var.name}-db-${random_string.suffix.result}"
  location                      = azurerm_resource_group.this.location
  resource_group_name           = azurerm_resource_group.this.name
  version                       = "17"
  administrator_login           = "pgadmin"
  administrator_password        = random_password.secret["postgres"].result
  sku_name                      = "B_Standard_B1ms"
  storage_mb                    = 32768
  public_network_access_enabled = true # a demo setting. Use a private network for real data.
  lifecycle {
    ignore_changes = [zone]
  }
}

resource "azurerm_postgresql_flexible_server_database" "tollgate" {
  name      = "tollgate"
  server_id = azurerm_postgresql_flexible_server.this.id
}

# 0.0.0.0 is Azure's way of saying "services inside Azure".
resource "azurerm_postgresql_flexible_server_firewall_rule" "azure" {
  name             = "azure-services"
  server_id        = azurerm_postgresql_flexible_server.this.id
  start_ip_address = "0.0.0.0"
  end_ip_address   = "0.0.0.0"
}

locals {
  db_host = azurerm_postgresql_flexible_server.this.fqdn
}

resource "azurerm_container_app" "compiler" {
  name                         = "${var.name}-compiler"
  resource_group_name          = azurerm_resource_group.this.name
  container_app_environment_id = azurerm_container_app_environment.this.id
  revision_mode                = "Single"

  secret {
    name  = "token"
    value = random_password.secret["compiler_token"].result
  }
  secret {
    name  = "signing-key.pem"
    value = tls_private_key.signing.private_key_pem_pkcs8
  }
  ingress {
    external_enabled           = false
    target_port                = 8081
    allow_insecure_connections = true # traffic stays inside the environment
    traffic_weight {
      latest_revision = true
      percentage      = 100
    }
  }
  template {
    min_replicas = 1
    max_replicas = 2
    volume {
      name         = "secrets"
      storage_type = "Secret"
    }
    container {
      name   = "compiler"
      image  = var.images.compiler
      cpu    = 0.25
      memory = "0.5Gi"
      env {
        name  = "TG_COMPILER_ADDR"
        value = "0.0.0.0:8081"
      }
      env {
        name        = "TG_COMPILER_TOKEN"
        secret_name = "token"
      }
      env {
        name  = "TG_SIGNING_KEY_FILE"
        value = "/secrets/signing-key.pem"
      }
      volume_mounts {
        name = "secrets"
        path = "/secrets"
      }
    }
  }
}

resource "azurerm_container_app" "judge" {
  name                         = "${var.name}-judge"
  resource_group_name          = azurerm_resource_group.this.name
  container_app_environment_id = azurerm_container_app_environment.this.id
  revision_mode                = "Single"

  secret {
    name  = "token"
    value = random_password.secret["judge_token"].result
  }
  ingress {
    external_enabled           = false
    target_port                = 8084
    allow_insecure_connections = true
    traffic_weight {
      latest_revision = true
      percentage      = 100
    }
  }
  template {
    min_replicas = 1
    max_replicas = 2
    container {
      name   = "canary-judge"
      image  = var.images.canary_judge
      cpu    = 0.25
      memory = "0.5Gi"
      env {
        name  = "TG_JUDGE_ADDR"
        value = "0.0.0.0:8084"
      }
      env {
        name        = "TG_JUDGE_TOKEN"
        secret_name = "token"
      }
    }
  }
}

resource "azurerm_container_app" "api" {
  name                         = "${var.name}-api"
  resource_group_name          = azurerm_resource_group.this.name
  container_app_environment_id = azurerm_container_app_environment.this.id
  revision_mode                = "Single"

  secret {
    name  = "database-url"
    value = "Host=${local.db_host};Port=5432;Database=tollgate;Username=tollgate_app;Password=${random_password.secret["app_db"].result};SSL Mode=Require"
  }
  secret {
    name  = "admin-token"
    value = random_password.secret["admin_token"].result
  }
  secret {
    name  = "compiler-token"
    value = random_password.secret["compiler_token"].result
  }
  secret {
    name  = "judge-token"
    value = random_password.secret["judge_token"].result
  }
  ingress {
    external_enabled = true
    target_port      = 8080
    traffic_weight {
      latest_revision = true
      percentage      = 100
    }
  }
  template {
    min_replicas = 1
    max_replicas = 1 # the rollout controller runs inside this service
    container {
      name   = "policy-api"
      image  = var.images.policy_api
      cpu    = 0.5
      memory = "1Gi"
      env {
        name        = "TG_DATABASE_URL"
        secret_name = "database-url"
      }
      env {
        name        = "TG_ADMIN_TOKEN"
        secret_name = "admin-token"
      }
      env {
        name  = "TG_COMPILER_URL"
        value = "http://${azurerm_container_app.compiler.name}"
      }
      env {
        name        = "TG_COMPILER_TOKEN"
        secret_name = "compiler-token"
      }
      env {
        name  = "TG_JUDGE_URL"
        value = "http://${azurerm_container_app.judge.name}"
      }
      env {
        name        = "TG_JUDGE_TOKEN"
        secret_name = "judge-token"
      }
      env {
        name  = "TG_OIDC_AUTHORITY"
        value = "https://login.microsoftonline.com/${data.azuread_client_config.current.tenant_id}/v2.0"
      }
      env {
        name  = "TG_OIDC_AUDIENCE"
        value = azuread_application.api.client_id
      }
    }
  }
}

resource "azurerm_container_app" "relay" {
  name                         = "${var.name}-relay"
  resource_group_name          = azurerm_resource_group.this.name
  container_app_environment_id = azurerm_container_app_environment.this.id
  revision_mode                = "Single"

  secret {
    name  = "database-url"
    value = "postgres://tollgate_relay:${random_password.secret["relay_db"].result}@${local.db_host}:5432/tollgate?sslmode=require"
  }
  ingress {
    external_enabled = true
    target_port      = 8082
    traffic_weight {
      latest_revision = true
      percentage      = 100
    }
  }
  template {
    min_replicas = 1
    max_replicas = 3
    container {
      name   = "relay"
      image  = var.images.relay
      cpu    = 0.25
      memory = "0.5Gi"
      env {
        name        = "TG_RELAY_DATABASE_URL"
        secret_name = "database-url"
      }
      env {
        name  = "TG_RELAY_ADDR"
        value = "0.0.0.0:8082"
      }
    }
  }
}
