resource "googleworkspace_chrome_policy_file" "wallpaper" {
  file_path    = "${path.module}/wallpaper.png"
  policy_field = "chrome.users.Wallpaper.wallpaperImage"
}

resource "googleworkspace_chrome_policy" "wallpaper" {
  org_unit_id = googleworkspace_org_unit.engineering.org_unit_id

  policies {
    schema_name = "chrome.users.Wallpaper"
    schema_values = {
      wallpaperImage = jsonencode({ downloadUri = googleworkspace_chrome_policy_file.wallpaper.download_uri })
    }
  }
}
