data "googleworkspace_group" "engineering" {
  email                  = "engineering@example.com"
  include_security_label = true
}
