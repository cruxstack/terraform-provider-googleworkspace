data "googleworkspace_org_unit" "root" {
  org_unit_path = "/"
}

data "googleworkspace_org_unit" "engineering" {
  org_unit_path = "/engineering"
}
