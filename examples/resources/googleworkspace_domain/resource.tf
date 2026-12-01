resource "googleworkspace_domain" "example" {
  domain_name = "example.net"

  lifecycle {
    prevent_destroy = true
  }
}
