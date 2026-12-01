# A Workspace admin's own short-lived access token, minted outside Terraform.
# Leave access_token out to read GOOGLE_OAUTH_ACCESS_TOKEN instead.
provider "googleworkspace" {
  access_token = var.admin_access_token
}

variable "admin_access_token" {
  type      = string
  sensitive = true
}
