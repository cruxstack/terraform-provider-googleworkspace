resource "googleworkspace_group_members" "engineering" {
  group_id = googleworkspace_group.engineering.id

  members {
    email = "alice@example.com"
    role  = "OWNER"
  }

  members {
    email = "bob@example.com"
  }
}
