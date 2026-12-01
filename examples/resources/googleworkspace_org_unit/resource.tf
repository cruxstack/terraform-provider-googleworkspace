resource "googleworkspace_org_unit" "engineering" {
  name                 = "engineering"
  parent_org_unit_path = "/"
  description          = "Engineering staff"
}

resource "googleworkspace_org_unit" "backend" {
  name                 = "backend"
  parent_org_unit_path = googleworkspace_org_unit.engineering.org_unit_path
}
