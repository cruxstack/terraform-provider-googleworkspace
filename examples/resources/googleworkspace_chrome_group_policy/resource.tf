resource "googleworkspace_chrome_group_policy" "pilot" {
  group_id = googleworkspace_group.chrome_pilot.email

  additional_target_keys {
    target_key   = "app_id"
    target_value = "chrome:aaaabbbbccccddddeeeeffffgggghhhh"
  }

  policies {
    schema_name = "chrome.users.apps.InstallType"
    schema_values = {
      appInstallType = jsonencode("FORCED")
    }
  }
}
