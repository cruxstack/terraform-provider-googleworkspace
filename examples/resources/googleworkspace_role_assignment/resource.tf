resource "googleworkspace_role_assignment" "helpdesk_engineering" {
  role_id     = googleworkspace_role.helpdesk.id
  assigned_to = "alice@example.com"
  scope_type  = "ORG_UNIT"
  org_unit_id = googleworkspace_org_unit.engineering.org_unit_id
}
