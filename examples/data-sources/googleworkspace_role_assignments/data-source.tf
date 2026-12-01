data "googleworkspace_roles" "all" {}

locals {
  super_admin_role_id = one([for r in data.googleworkspace_roles.all.roles : r.id if r.is_super_admin_role])
}

data "googleworkspace_role_assignments" "super_admins" {
  role_id = local.super_admin_role_id
}
