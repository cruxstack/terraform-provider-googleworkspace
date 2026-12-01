resource "googleworkspace_group_settings" "engineering" {
  email = googleworkspace_group.engineering.email

  # Only these settings are managed; every other setting keeps the value
  # Google has.
  who_can_join           = "INVITED_CAN_JOIN"
  who_can_view_group     = "ALL_MEMBERS_CAN_VIEW"
  who_can_post_message   = "ALL_MEMBERS_CAN_POST"
  allow_external_members = false
}
