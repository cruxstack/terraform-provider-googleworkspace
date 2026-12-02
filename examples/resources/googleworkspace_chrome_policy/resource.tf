resource "googleworkspace_chrome_policy" "engineering" {
  org_unit_id = googleworkspace_org_unit.engineering.org_unit_id

  policies {
    schema_name = "chrome.users.MaxConnectionsPerProxy"
    schema_values = {
      maxConnectionsPerProxy = jsonencode(34)
    }
  }

  policies {
    schema_name = "chrome.users.UrlBlocklist"
    schema_values = {
      urlBlocklist = jsonencode(["example.com"])
    }
  }
}

# An app policy: the app is an additional target key.
resource "googleworkspace_chrome_policy" "force_install" {
  org_unit_id = googleworkspace_org_unit.engineering.org_unit_id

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
