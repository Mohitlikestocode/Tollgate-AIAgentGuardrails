# The Entra ID side of ADR 0020: one app registration that stands for the API, with the four Tollgate roles. An
# administrator then gives people a role under Enterprise applications. App registrations cost nothing.

data "azuread_client_config" "current" {}

locals {
  roles = {
    Viewer   = "See rules, rollouts and incidents."
    Editor   = "Change rules, start rollouts outside production, and stop any rollout."
    Approver = "Everything an editor can do, and change what runs in production."
    Admin    = "Everything, including SDK keys."
  }
}

resource "random_uuid" "role" {
  for_each = local.roles
}

resource "random_uuid" "scope" {}

resource "azuread_application" "api" {
  display_name     = "${var.name}-api"
  sign_in_audience = "AzureADMyOrg" # this tenant only
  owners           = [data.azuread_client_config.current.object_id]

  api {
    requested_access_token_version = 2 # the API checks the v2.0 issuer
    oauth2_permission_scope {
      id                         = random_uuid.scope.result
      value                      = "access"
      type                       = "User"
      admin_consent_display_name = "Use Tollgate"
      admin_consent_description  = "Use Tollgate as the signed-in person."
      user_consent_display_name  = "Use Tollgate"
      user_consent_description   = "Use Tollgate as you."
    }
  }

  dynamic "app_role" {
    for_each = local.roles
    content {
      id                   = random_uuid.role[app_role.key].result
      value                = "Tollgate.${app_role.key}"
      display_name         = "Tollgate ${app_role.key}"
      description          = app_role.value
      allowed_member_types = ["User", "Application"]
    }
  }
}

resource "azuread_service_principal" "api" {
  client_id                    = azuread_application.api.client_id
  app_role_assignment_required = true # nobody gets a token without being given a role
  owners                       = [data.azuread_client_config.current.object_id]
}
