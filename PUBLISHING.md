# Publishing to the Terraform and OpenTofu registries

This provider publishes the same GPG-signed GitHub Release artifacts to both the
Terraform Registry (`registry.terraform.io`) and the OpenTofu Registry
(`registry.opentofu.org`). The release pipeline (GoReleaser via
`.github/workflows/release.yml`) produces everything both registries require:

- `terraform-provider-googleworkspace_{VERSION}_{OS}_{ARCH}.zip` for each
  platform
- `terraform-provider-googleworkspace_{VERSION}_SHA256SUMS`
- `terraform-provider-googleworkspace_{VERSION}_SHA256SUMS.sig` (GPG, binary)
- `terraform-provider-googleworkspace_{VERSION}_manifest.json` (protocol 6.0)

## One-time setup

### 1. Repository

- The GitHub repository must be **public** and named
  `terraform-provider-googleworkspace`.

### 2. Signing key

Use the `cruxstack` namespace's existing signing key, which is already
registered with both registries, or generate a new one.

1. To generate a key (RSA, **not** ECC):
   ```sh
   gpg --full-generate-key
   ```
2. Add the ASCII-armoured **private** key as the `GPG_PRIVATE_KEY` repository
   (or organization) secret, and its passphrase as `PASSPHRASE`:
   ```sh
   gpg --armor --export-secret-keys "<KEY_ID>"
   ```
3. Export the **public** key, for the registries:
   ```sh
   gpg --armor --export "<KEY_ID>" > googleworkspace-signing-key.asc
   ```

### 3. Terraform Registry

1. Sign in to https://registry.terraform.io with a GitHub account that can
   administer the `cruxstack` organization.
2. User Settings → Signing Keys: make sure the signing key's public half is
   listed for the `cruxstack` namespace.
3. Publish → Provider → select `cruxstack/terraform-provider-googleworkspace`.
   This installs a release webhook; tagged releases are then ingested
   automatically.

### 4. OpenTofu Registry

1. After the first release, open the "Submit new Provider" issue form in
   https://github.com/opentofu/registry (issue forms only; pull requests and
   API-created issues are closed) with `cruxstack/terraform-provider-googleworkspace`.
2. The `cruxstack` namespace has a namespace-wide key in the registry
   (`keys/c/cruxstack/`). If releases are signed with that key, nothing else is
   needed. With a new key, also submit it through "Submit new Provider Signing
   Key"; the submitter's membership in the organization must be public.
3. The registry polls for new versions every 15 minutes.

## Cutting a release

```sh
# 1. Move CHANGELOG [Unreleased] entries under a new version heading.
# 2. Ensure no branch shares the tag name.
git tag -s v0.1.0 -m v0.1.0
git push origin v0.1.0
```

The `release` workflow runs GoReleaser, signs the checksums, and publishes the
GitHub Release.

## Verifying

```sh
curl -s https://registry.terraform.io/v1/providers/cruxstack/googleworkspace/versions | jq .
curl -s https://registry.opentofu.org/v1/providers/cruxstack/googleworkspace/versions | jq .
```

`tofu init` should report the provider as signed.
