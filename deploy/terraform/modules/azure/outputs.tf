output "api_url" {
  value = "https://${azurerm_container_app.api.ingress[0].fqdn}"
}

output "relay_url" {
  value = "https://${azurerm_container_app.relay.ingress[0].fqdn}"
}

output "api_application_id" {
  value = azuread_application.api.client_id
}

output "database_host" {
  value = local.db_host
}

output "app_db_password" {
  value     = random_password.secret["app_db"].result
  sensitive = true
}

output "relay_db_password" {
  value     = random_password.secret["relay_db"].result
  sensitive = true
}
