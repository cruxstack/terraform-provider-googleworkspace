resource "googleworkspace_group" "engineering" {
  email       = "engineering@example.com"
  name        = "Engineering"
  description = "Everyone in engineering"
  aliases     = ["eng@example.com"]
}

# A security group. The label is permanent and needs the
# cloud-identity.groups scope.
resource "googleworkspace_group" "vpn_users" {
  email          = "access.vpn@example.com"
  name           = "VPN users"
  security_group = true
}
