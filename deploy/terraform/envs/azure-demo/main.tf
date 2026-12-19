terraform {
  required_version = ">= 1.9"
}

provider "azurerm" {
  features {}
  # Set ARM_SUBSCRIPTION_ID before plan or apply.
}

provider "azuread" {}

variable "registry" {
  description = "Where the images are, for example ghcr.io/your-name."
  type        = string
  default     = "ghcr.io/example"
}

module "tollgate" {
  source = "../../modules/azure"
  images = {
    policy_api   = "${var.registry}/policy-api:latest"
    compiler     = "${var.registry}/compiler:latest"
    canary_judge = "${var.registry}/canary-judge:latest"
    relay        = "${var.registry}/relay:latest"
  }
}

output "api_url" {
  value = module.tollgate.api_url
}
