resource "googleworkspace_chrome_policy_group_priority_ordering" "install" {
  policy_schema = "chrome.users.apps.InstallType"

  policy_target_key {
    target_resource             = ""
    additional_target_key_names = { app_id = "chrome:aaaabbbbccccddddeeeeffffgggghhhh" }
  }

  # Every group that sets the policy for the app, highest priority first.
  group_ids = [
    googleworkspace_group.chrome_pilot.id,
    googleworkspace_group.everyone.id,
  ]
}
