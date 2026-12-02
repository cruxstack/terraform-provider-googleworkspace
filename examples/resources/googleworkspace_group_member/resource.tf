resource "googleworkspace_group_member" "alice" {
  group_id = googleworkspace_group.engineering.id
  email    = "alice@example.com"
  role     = "MANAGER"
}
