# Changelog

Each successful main release publishes [its release notes](https://github.com/hhftechnology/pangolin-backup-update/releases) and a [cumulative changelog](https://github.com/hhftechnology/pangolin-backup-update/releases/latest/download/CHANGELOG.md). The download becomes available with the first automated release. The notes below are maintained by hand.

## Unreleased (`dev`)

### Security & Reliability
- Managed backups now accept a private, VPC or tailnet source VPS that matches its `PABU_SSH_ENROLLMENTS` entry exactly (address, port, SSH user and host fingerprint), the same rule managed updates already used. Every capture, manual or scheduled, checks the enrollment again, so a changed address, user, key or removed enrollment stops it. Unenrolled private, loopback, link-local and metadata addresses stay refused (PABU-LIVE-02).
- Fixed every managed VPS backup ending "Not confirmed" with `io: read/write on closed pipe`: the controller stopped reading the stack-files stream at the tar end marker and closed it while SSH still sent GNU tar's record padding. It now reads the stream to the end, accepts only bounded zero padding, requires the end marker, waits for SSH to finish, and still fails on truncated streams, trailing data or a late remote error (PABU-LIVE-01).
- Replaced the recommended `NOPASSWD:ALL` sudo rule with the `pabu-host` helper: sudo allows only `pabu-host root *`, and the helper runs the controller's own fixed scripts by name, only on Pangolin folders listed in a root-owned file. It refuses a Pangolin folder that is a link or that sits in or under a folder someone other than root can change, so the SSH user can't redirect root to other files. The prerequisite check detects the helper and shows its setup command; full sudo still works (PABU-03).
- Decoupled archive actions, retention planning, quarantine closeout, protection, export, and Quick Rescue lookup from the 30-row recent-history UI slice (`StageArchiveEntryByID`, `ScopedSealedArchives`, `seq`-ordered history).
- Switched encrypted archive export (`GET /api/v1/staged-archives/{id}/export`) to verified size-scaled streaming downloads (`openVerifiedVaultStream`), preventing 15s write-timeout cutoffs on large encrypted vaults.
- Fixed scheduled backup future-clock clamping, bounded retry backoff slots (`-r2`..`-r9`), startup stale reservation recovery, and `SQLITE_BUSY` retry/integrity hardening.
- Split retention snapshot computation into a two-phase unlocked disk hash sweep followed by a short write transaction (`CAS` relocation guard), preventing controller HTTP stalls during cold vault reads.
- Increased HTTP shutdown grace period (`30s`) with request drain tracking and `Workers.Wait()`, paired with Docker `HEALTHCHECK` and `stop_grace_period: 30s`.
- Added optimistic concurrency `revision` checks (`409 Conflict`) on host and domain mutations and expanded the redacted `audit_history` (29 actions) with cursor pagination.
- Added webhook HMAC-SHA256 signing (`X-PABU-Timestamp` + `X-PABU-Signature`), persistent `webhook_outbox` batch retry backoff, preset payloads (`standard`, `slack`, `discord`, `ntfy`, `healthchecks`), and `POST /api/v1/notification-test`.
- Added `pangolin-backup check-config`, `pangolin-backup doctor`, `GET /healthz`, `GET /api/v1/health`, `POST /api/v1/logout`, `PABU_READ_ONLY`, `PABU_TRUSTED_PROXIES`, `PABU_ALLOW_QUARANTINE_DELETE`, and multi-recipient hybrid `age` encryption (`1..3` recipients).

### UI & Verification
- Updates now says plainly that only Pangolin itself can be updated: the selective preview for Gerbil, Traefik, CrowdSec and other services shows a permanently disabled apply control, and a finished Pangolin update no longer claims sign-in and routes were checked (PABU-06).
- Replaced the browser's Basic sign-in box with the dashboard's own sign-in page, backed by revocable server sessions stored by hash in SQLite (schema v20), with idle and absolute expiry, ids keyed from the operator password so a new password ends every browser session, origin checks, a shared failed-attempt limit, and real sign-out. HTTP Basic still works for scripts (PABU-02).
- Sign out and an expired session now remove every private screen at once: in-flight requests are cancelled, late answers from the old session are discarded, tab storage is cleared, and other open tabs sign out too (PABU-01).
- Added `ErrorBoundary` with `lazyWithRetry`, `RecoveryReadiness` Overview card, `#updates` and `#incident` routes, CSP-safe `/theme-init.js`, and shared `api.ts`/`format.ts`/`ConfirmDialog`/`CopyButton` components.
- Added Vitest unit tests, ESLint (`eslint-plugin-jsx-a11y`, `eslint-plugin-react-hooks`), strict TypeScript compiler checks, and `@axe-core/puppeteer` accessibility checks.
- Wired all controller/UI smoke suites into `.github/workflows/ci.yml` alongside an orphan smoke script check.
