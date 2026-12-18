# Security Policy

## Reporting a Vulnerability

Please do **not** open public GitHub issues for suspected security vulnerabilities, cryptographic weaknesses, authentication bypasses, or privilege-escalation paths.

Report security findings privately to the repository maintainers via GitHub Private Vulnerability Reporting on `hhftechnology/pangolin-backup-update` or by contacting the maintainer team directly. Include:

- Affected commit, branch, or release tag.
- Minimal reproduction steps or proof-of-concept configuration.
- Threat model assumptions (controller host, rescue mailbox, SSH credentials, or age identity exposure).

## Scope & Operational Boundaries

- **Recovery private keys (`age` identities)** belong offline and must never be stored on the controller host or uploaded to the browser.
- **Controller backups** are hybrid-encrypted at rest (`X25519 + ML-KEM-768` via `filippo.io/age`).
- **Controller admin tokens** (`PABU_ADMIN_TOKEN`) and webhook signing secrets (`PABU_NOTIFICATION_SECRET` / `PABU_NOTIFICATION_SECRET_FILE`) protect sensitive operations; use TLS / trusted reverse-proxy headers (`PABU_TRUSTED_PROXIES`) in production.
- **Quarantined archive deletion** is disabled by default and requires explicit operator opt-in (`PABU_ALLOW_QUARANTINE_DELETE=1`).
