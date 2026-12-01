data "googleworkspace_org_units" "all" {
  type = "all"
}

output "org_unit_paths" {
  value = data.googleworkspace_org_units.all.org_units[*].org_unit_path
}
