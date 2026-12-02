# <org unit ID>/<schema>[,<schema>...]
terraform import googleworkspace_chrome_policy.engineering 03ph8a2z1abcdef/chrome.users.MaxConnectionsPerProxy,chrome.users.UrlBlocklist

# with additional target keys: <org unit ID>/<key>=<value>[+...]/<schemas>
terraform import googleworkspace_chrome_policy.force_install 03ph8a2z1abcdef/app_id=chrome:aaaabbbbccccddddeeeeffffgggghhhh/chrome.users.apps.InstallType
