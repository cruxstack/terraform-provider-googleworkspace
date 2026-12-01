data "googleworkspace_roles" "all" {}

output "custom_roles" {
  value = [for r in data.googleworkspace_roles.all.roles : r.name if !r.is_system_role]
}
