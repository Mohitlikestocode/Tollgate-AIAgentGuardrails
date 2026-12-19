variable "name" {
  description = "Short name used for every resource."
  type        = string
  default     = "tollgate"
}

variable "location" {
  type    = string
  default = "centralindia"
}

variable "images" {
  description = "Container images, built from this repo and pushed to a registry Azure can read."
  type = object({
    policy_api   = string
    compiler     = string
    canary_judge = string
    relay        = string
  })
}
