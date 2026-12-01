resource "googleworkspace_domain_alias" "example" {
  domain_alias_name  = "example.org"
  parent_domain_name = "example.com"

  lifecycle {
    prevent_destroy = true
  }
}
