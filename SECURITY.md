# Security Policy

## Reporting a vulnerability

Please report security vulnerabilities privately rather than opening a public
issue. Use GitHub's private vulnerability reporting on this repository
(Security → Report a vulnerability), or contact the maintainers directly.

We will acknowledge receipt, investigate, and coordinate a fix and disclosure
timeline with you.

## Handling of credentials

- `access_token` and `credentials` are marked sensitive. Provider
  configuration is never written to state.
- The provider logs only request metadata (method, host, path, query with token
  parameters removed, status and duration) at DEBUG level. It never logs
  headers or request and response bodies, and the `Authorization` header is
  added after logging.
- Tokens are sent only to Google: to the Workspace APIs, and to Google's
  `tokeninfo` endpoint (in a form body, not the URL) to explain authentication
  and scope errors and to check scopes at plan time.
- Errors about a credentials file name its type and the problem, never its
  contents.
- No resource takes a secret today. Any future secret input will be a
  write-only attribute, so it never reaches state.

## Releases

Release artifacts are built by GoReleaser in GitHub Actions and their checksums
are GPG-signed. Both the Terraform Registry and the OpenTofu Registry verify
the signature. Commits and tags are signed.
