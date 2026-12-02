resource "googleworkspace_role" "helpdesk" {
  name        = "Help desk"
  description = "Reset passwords and read org units"

  privileges {
    service_id     = "00haapch16h1ysv"
    privilege_name = "ORGANIZATION_UNITS_RETRIEVE"
  }
}
