<div align="center">
  <img src="ui/public/logo.svg" alt="HHF Technology" width="180">
  <h1>Pangolin Backup &amp; Move</h1>
  <p><strong>Backup, restore and plan a move of a self-hosted Pangolin stack.</strong></p>
  <p><a href="#run-the-dev-preview">Run the dev preview</a> · <a href="docs/architecture.md">Architecture</a> · <a href="https://github.com/hhftechnology/pangolin-backup-update/releases">Releases</a> · <a href="https://forum.hhf.technology/">HHF community</a></p>
</div>

> **Development branch.** The operator dashboard can now activate encrypted VPS database backups, notification receivers and release tracking. It can also install a verified Pangolin release and perform a confirmed offline transfer with Cloudflare DNS cutover on supported stacks. These operations can stop services and change live traffic. Validate them on disposable hosts first.

Start with [Manage a Pangolin VPS from Settings](docs/managed-operations.md) for prerequisites, activation, failure handling and recovery. The environment options below describe initial deployment defaults and optional local capture tools.

## Screenshots from a running test deployment

These captures show the authenticated Go controller with its real SQLite state, not the simulated design preview. In the isolated test deployment, Pangolin 1.28.3 ran while its SQLite database was staged. The controller sealed that snapshot, and a separate process verified and restored the resulting archive. The Backups screen still says **Sealed, not restore-tested** because the controller did not perform or record that separate restore.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/dark/overview.webp">
  <img src="docs/screenshots/light/overview.webp" alt="Running Pangolin Backup and Move test controller">
</picture>

| Controller screen | Light | Dark |
| --- | --- | --- |
| Overview | [View](docs/screenshots/light/overview.webp) | [View](docs/screenshots/dark/overview.webp) |
| Hosts & DNS | [View](docs/screenshots/light/hosts.webp) | [View](docs/screenshots/dark/hosts.webp) |
| Backups | [View](docs/screenshots/light/backups.webp) | [View](docs/screenshots/dark/backups.webp) |
| Rehearsal | [View](docs/screenshots/light/rehearsal.webp) | [View](docs/screenshots/dark/rehearsal.webp) |
| Activity | [View](docs/screenshots/light/activity.webp) | [View](docs/screenshots/dark/activity.webp) |
| Settings | [View](docs/screenshots/light/settings.webp) | [View](docs/screenshots/dark/settings.webp) |
| Do’s & Don’ts | [View](docs/screenshots/light/guide.webp) | [View](docs/screenshots/dark/guide.webp) |

**Phone-width browser captures:** [Overview](docs/screenshots/mobile/overview.webp) · [Navigation](docs/screenshots/mobile/menu.webp) · [Backup review](docs/screenshots/mobile/backup-review.webp) · [Sealed backup](docs/screenshots/mobile/backups.webp) · [Rehearsal](docs/screenshots/mobile/rehearsal.webp). These are not a physical-phone recovery test.

See the [real isolated cold-recovery test](https://github.com/hhftechnology/pangolin-backup-update/actions/runs/50064575187) for Pangolin/Traefik, Gerbil/Newt reconnection and CrowdSec deny/allow evidence. The test does not enable production cutover, scheduled backups or automated upgrades in the UI.

## VPS and domain setup

Use [Hosts & DNS setup](docs/host-and-domain-setup.md) to enroll an SSH identity, map A/AAAA records across domains, and run independent provider and resolver checks. Saved inventory does not provision a VPS or change DNS.

## Docker Hub and releases

After the first successful publication, use `hhftechnology/pangolin-backup-update:dev` for development or a pinned stable version from [Releases](https://github.com/hhftechnology/pangolin-backup-update/releases) for Linux amd64 and arm64. The [release guide](docs/releases.md) covers automatic version bumps, changelogs, verification and rollback.

## Start with Compose

For a fresh install, save [compose.yml](compose.yml) in a private project directory. Use an image built from this revision or newer. Until the updated image is published, build it from this checkout with `docker build -t pabu:local .` and set `PABU_IMAGE=pabu:local` in your shell or Compose `.env` file.

```sh
docker compose up -d
docker compose exec controller /pangolin-backup operator-token
```

Run the second command in a private terminal. Sign in at **http://127.0.0.1:8088/** as `operator` with the displayed password. The controller creates the credential once in its private data volume. Keep the volume secure and backed up. Losing the credential on an existing installation requires restoring it. Keep existing installations on their original credential and volume.

In **Hosts & DNS**, save the source and receiving VPS with independently verified SSH fingerprints. Choose **Check prerequisites** on each host. **Overview** shows missing tools and commands for that host's distribution. Apply the relevant fixes on the named machine and check again. The controller sends its own checks over SSH, even when Python is missing. No Python files need to be downloaded or run by the operator.

Read [Managed operations](docs/managed-operations.md) before enabling backups, updates or migration. The starter file does not provide external recovery evidence, DNS credentials or site-specific routing checks.

## Run with a separately managed operator credential

Requires Docker with the Compose plugin. Run this from a checkout of the development branch:

```sh
umask 077
mkdir -p .secrets
chmod 700 .secrets
if [ ! -e .secrets/operator_token ]; then
  openssl rand -hex 32 > .secrets/operator_token
fi
sudo chgrp 65532 .secrets/operator_token
chmod 640 .secrets/operator_token
docker compose -f compose.example.yml up --build
```

To run a published image with the same token and volume, replace the last command with the following and choose the desired tag.

```sh
PABU_IMAGE=hhftechnology/pangolin-backup-update:dev docker compose -f compose.example.yml up --pull always --no-build -d
```

Open **http://127.0.0.1:8088/** and enter username `operator` and the value stored in `.secrets/operator_token`. The host directory is private to its owner. Docker mounts the credential file read-only for the non-root container. Grant the container’s trusted mapped group read access (65532 on ordinary Linux Docker); do not make the file world-readable. Do not move this secret into an environment variable, paste it into diagnostic output, or open the controller port on the Internet. If accessing it from elsewhere, use a private, authenticated TLS ingress or SSH tunnel.

| Environment | Default | What it sets |
| --- | --- | --- |
| `PABU_LISTEN` | `127.0.0.1:8080` | Standalone listening address. Compose explicitly binds inside its private bridge and publishes only to host loopback. |
| `PABU_ALLOW_PRIVATE_BIND` | off | Set to `1` only when a private bridge or trusted ingress isolates the listener, and set the exact public origin. This flag does not configure TLS. |
| `PABU_PROJECT` | `pangolin` | Override and lock the Compose project shown in Settings |
| `PABU_BACKUP_DIRECTORY` | `/data/backups` | Override and lock the backup path shown in Settings. Staged archive creation uses its separately configured vault. |
| `PABU_STATE_PATH` | `/data/controller.sqlite` | Local SQLite state in the private persistent volume |
| `PABU_PUBLIC_ORIGIN` | Loopback only unless configured | Exact trusted HTTPS origin (or loopback HTTP) for settings changes |
| `PABU_GENERATE_OPERATOR_TOKEN` | off | Standalone Compose sets `1` with `/data/operator_token` and the default state path. Only a new installation can generate a password. |
| `PABU_OPERATOR_TOKEN_FILE` | `/run/secrets/operator_token` | One line of 32–256 bytes, in a regular file readable only by the owner or trusted group |

Project and directory preferences and the last 500 activity events are stored in SQLite. The private state volume also holds encrypted worker settings, receiver records and operation results. Activity includes redacted manual and scheduled backup outcomes: sealed or not confirmed. A process interrupted before recording the result leaves a reserved attempt in Backups; it does not generate a completion notice. A save is rejected if another tab has changed the saved values; reload before reapplying your edits. Environment overrides lock the project and directory controls. Managed worker selections take precedence over deployment defaults. The app uses one SQLite driver, `modernc.org/sqlite`, so both target architectures build without CGO. The database does not contain the operator credential. Keep the Docker volume private.

See [runtime and recovery verification](docs/runtime-status.md) for what runs, what was tested, and which workflows remain disabled.

## Reach the preview from your phone

Use the [tailnet-only Tailscale Serve setup and phone recovery checklist](docs/phone-recovery.md). A separate management host keeps the controller reachable even when Pangolin is down. No public controller port is needed.

## Optional automatic Pangolin release checks

Use **Settings → Updates** to start or stop monitoring without restarting. The optional `PABU_AUTO_UPDATE_INSTALLED_VERSION` supplies an initial default. Release checks are independent of the explicitly confirmed VPS upgrade action. The controller reads only the public
official Pangolin GitHub release endpoint, at most once per 24 hours on
the same persistent state database, including after restart. Network failures and
rate limits preserve the last successful comparison as stale, if one exists for
this version. Refreshing Overview reads stored status; it does not contact GitHub.

## Optional scheduled backups

Scheduling is off by default and requires enrolled Pangolin SQLite capture or a
prepared recovery bundle. Use one controller per persistent state database and vault.

- Legacy daily UTC: set `PABU_BACKUP_DAILY_UTC=02:15`.
- Daily in a named zone: set `PABU_BACKUP_TIME=02:15` and
  `PABU_BACKUP_TIMEZONE=Asia/Kolkata`.
- Weekly: set those two variables and add `PABU_BACKUP_WEEKDAY=Sunday`
  (use a full English weekday name).
- Selected days: set those two variables and add
  `PABU_BACKUP_WEEKDAYS=Monday,Wednesday,Friday` instead of the single-day
  variable. Use distinct full English weekday names.

Restart the controller after configuring it. Do not combine the legacy variable
with the named-zone variables. The schedule uses the configured zone, independent
of the controller and browser time zones. A nonexistent local minute during a
clock change is skipped. A repeated minute uses its first occurrence only.

A controller starting within ten elapsed minutes of a slot can still run it.
Missed windows are not backfilled. Archive names are
`scheduled-pangolin-YYYYMMDD.age`, where the date is local to the configured
schedule. That date is reserved in SQLite before capture and never run again
after a reservation, including after a restart or an edit to a slot on the same
local date. “Sealed” means the encrypted file was written, not restore-tested.
Monitor vault space and keep the enrolled bundle staging files current.

To allow the authenticated operator to pause and resume an existing schedule
from **Backups**, set `PABU_BACKUP_ALLOW_OPERATOR_PAUSE=1` and restart the
controller. The pause survives a restart and still applies if the button is
disabled later. Re-enable the control to resume. It does not block manual
backups, interrupt a reserved backup, or backfill skipped slots.

To let the operator edit the time, IANA time zone and weekdays on an already
enrolled schedule, set `PABU_BACKUP_ALLOW_OPERATOR_SCHEDULE=1`. With no days
selected the backup runs daily. A saved override persists across restarts and
remains in effect if editing is disabled later. Saving only affects future
slots, does not resume a paused schedule, and does not replay a reserved date.
The original environment settings supply the schedule until the first edit.
Back up the controller SQLite state before updating; older versions cannot
open newer schema versions.

## Secure transfer tools (dev)

See the [staged archive, independent recovery, and read-only SSH preflight guide](docs/secure-transfer.md). The tools require an already-consistent snapshot and a separately enrolled helper. For a live move, use the separate [managed migration workflow](docs/managed-operations.md#live-migration).

## Do’s and don’ts

- Test a restore away from the active host before trusting a backup.
- Keep a copy of the recovery key separate from both hosts.
- Move at the source version, then consider upgrading separately.
- Check crowd protection and a real Newt reconnect before moving DNS.
- Never allow both hosts to accept writes for the same stack.
- Never switch back blindly if the new host accepted writes.

## Development checks

Use Node 24 with Corepack. The UI declares its exact pnpm version; use the committed pnpm lockfile and keep dependency lifecycle scripts disabled.

```sh
go vet ./...
go test -race -count=1 ./...
golangci-lint run
govulncheck ./...
cd ui
corepack pnpm install --frozen-lockfile --ignore-scripts
corepack pnpm audit --audit-level=high
corepack pnpm run build
CHROME_EXECUTABLE="$(command -v google-chrome)" corepack pnpm test
```

The controller container has no Docker socket, host network, or added capabilities. The architecture notes spell out the host-helper boundary before live operations are added.

## Upgrading from the old scripts

The shell tool is unchanged on the existing `main` branch. This development branch does not import its archives or rewrite its schedules. Do not remove a working legacy schedule until you have a separately verified recovery path.
