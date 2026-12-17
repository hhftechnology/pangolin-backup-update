<div align="center">
  <img src="ui/public/logo.svg" alt="HHF Technology" width="180">
  <h1>Pangolin Backup &amp; Move</h1>
  <p><strong>Backup, restore and plan a move of a self-hosted Pangolin stack.</strong></p>
  <p><a href="#run-the-dev-preview">Run the dev preview</a> · <a href="docs/architecture.md">Architecture</a> · <a href="https://github.com/hhftechnology/pangolin-backup-update/releases">Releases</a> · <a href="https://forum.hhf.technology/">HHF community</a></p>
</div>

> **Development branch.** This is a clean rewrite in progress, not a replacement you can deploy for production recovery yet. This preview runs the authenticated YADS dashboard, VPS and DNS inventory, rehearsal planning, Settings, Activity, and safety guide. Optional staged archive creation seals an operator-prepared copy into a private vault. Live snapshot capture, backup scheduling, provider writes, CrowdSec migration, and automated upgrade are not enabled.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/dark/overview.webp">
  <img src="docs/screenshots/light/overview.webp" alt="Dev preview of Pangolin Backup and Move showing controller version, Compose project and backup directory">
</picture>

<details>
  <summary>Settings, activity, safety guide, and mobile navigation</summary>

  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/dark/settings.webp">
    <img src="docs/screenshots/light/settings.webp" alt="Controller settings with Compose project locked by the environment">
  </picture>

  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/dark/activity.webp">
    <img src="docs/screenshots/light/activity.webp" alt="Controller activity showing a settings update and no secret values">
  </picture>

  <img src="docs/screenshots/light/guide.webp" alt="Do’s and don’ts for rehearsing safe Pangolin backups and migration">
  <img src="docs/screenshots/mobile/menu.webp" alt="Native YADS mobile menu" width="380">

</details>

## VPS and domain setup

Use [Hosts & DNS setup](docs/host-and-domain-setup.md) to enroll an SSH identity, map A/AAAA records across domains, and run independent provider and resolver checks. Saved inventory does not provision a VPS or change DNS.

## Kiri design preview: all screens

These 29 screenshots show the isolated, fake-data Kiri preview. The preview simulates actions; it cannot manage a live Pangolin stack, SSH host, DNS record, or notification channel. The application and container above remain the real controller.

| Screen | Light | Dark |
| --- | --- | --- |
| Overview | [![Overview in light mode](docs/screenshots/demo/light/overview.webp)](docs/screenshots/demo/light/overview.webp) | [![Overview in dark mode](docs/screenshots/demo/dark/overview.webp)](docs/screenshots/demo/dark/overview.webp) |
| Backups | [![Backups in light mode](docs/screenshots/demo/light/backups.webp)](docs/screenshots/demo/light/backups.webp) | [![Backups in dark mode](docs/screenshots/demo/dark/backups.webp)](docs/screenshots/demo/dark/backups.webp) |
| Jobs | [![Jobs in light mode](docs/screenshots/demo/light/jobs.webp)](docs/screenshots/demo/light/jobs.webp) | [![Jobs in dark mode](docs/screenshots/demo/dark/jobs.webp)](docs/screenshots/demo/dark/jobs.webp) |
| Hosts & DNS | [![Hosts & DNS in light mode](docs/screenshots/demo/light/hosts.webp)](docs/screenshots/demo/light/hosts.webp) | [![Hosts & DNS in dark mode](docs/screenshots/demo/dark/hosts.webp)](docs/screenshots/demo/dark/hosts.webp) |
| Move | [![Move in light mode](docs/screenshots/demo/light/move.webp)](docs/screenshots/demo/light/move.webp) | [![Move in dark mode](docs/screenshots/demo/dark/move.webp)](docs/screenshots/demo/dark/move.webp) |
| Updates | [![Updates in light mode](docs/screenshots/demo/light/updates.webp)](docs/screenshots/demo/light/updates.webp) | [![Updates in dark mode](docs/screenshots/demo/dark/updates.webp)](docs/screenshots/demo/dark/updates.webp) |
| Notifications | [![Notifications in light mode](docs/screenshots/demo/light/notifications.webp)](docs/screenshots/demo/light/notifications.webp) | [![Notifications in dark mode](docs/screenshots/demo/dark/notifications.webp)](docs/screenshots/demo/dark/notifications.webp) |
| Activity | [![Activity in light mode](docs/screenshots/demo/light/activity.webp)](docs/screenshots/demo/light/activity.webp) | [![Activity in dark mode](docs/screenshots/demo/dark/activity.webp)](docs/screenshots/demo/dark/activity.webp) |
| Settings | [![Settings in light mode](docs/screenshots/demo/light/settings.webp)](docs/screenshots/demo/light/settings.webp) | [![Settings in dark mode](docs/screenshots/demo/dark/settings.webp)](docs/screenshots/demo/dark/settings.webp) |
| Do’s & Don’ts | [![Do’s & Don’ts in light mode](docs/screenshots/demo/light/guide.webp)](docs/screenshots/demo/light/guide.webp) | [![Do’s & Don’ts in dark mode](docs/screenshots/demo/dark/guide.webp)](docs/screenshots/demo/dark/guide.webp) |

### Simulated workflows and mobile

**New backup verified and restore rehearsed in demo**

[![New backup verified and restore rehearsed in demo](docs/screenshots/demo/flow/01-backup-rehearsed.webp)](docs/screenshots/demo/flow/01-backup-rehearsed.webp)

**Synthetic destination preflight checks passed**

[![Synthetic destination preflight checks passed](docs/screenshots/demo/flow/02-host-preflight.webp)](docs/screenshots/demo/flow/02-host-preflight.webp)

**Porkbun fake DNS delta and explicit confirmation**

[![Porkbun fake DNS delta and explicit confirmation](docs/screenshots/demo/flow/03-confirm-cutover.webp)](docs/screenshots/demo/flow/03-confirm-cutover.webp)

**Simulated cutover only; no DNS changed**

[![Simulated cutover only; no DNS changed](docs/screenshots/demo/flow/04-cutover-complete.webp)](docs/screenshots/demo/flow/04-cutover-complete.webp)

**Selective update recorded after verified backup**

[![Selective update recorded after verified backup](docs/screenshots/demo/flow/05-safe-update.webp)](docs/screenshots/demo/flow/05-safe-update.webp)

**Demo audit trail for backup, preflight, cutover, upgrade**

[![Demo audit trail for backup, preflight, cutover, upgrade](docs/screenshots/demo/flow/06-activity-after-actions.webp)](docs/screenshots/demo/flow/06-activity-after-actions.webp)

**Mobile baseline with native navigation pill**

[![Mobile baseline with native navigation pill](docs/screenshots/demo/mobile/01-overview.webp)](docs/screenshots/demo/mobile/01-overview.webp)

**Native bottom-sheet menu**

[![Native bottom-sheet menu](docs/screenshots/demo/mobile/02-open-navigation.webp)](docs/screenshots/demo/mobile/02-open-navigation.webp)

**Mobile navigation to the simulated migration workflow**

[![Mobile navigation to the simulated migration workflow](docs/screenshots/demo/mobile/03-move.webp)](docs/screenshots/demo/mobile/03-move.webp)

## Run the dev preview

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

Open **http://127.0.0.1:8088/** and enter username `operator` and the value stored in `.secrets/operator_token`. The host directory is private to its owner. Docker mounts the credential file read-only for the non-root container. Grant the container’s trusted mapped group read access (65532 on ordinary Linux Docker); do not make the file world-readable. Do not move this secret into an environment variable, paste it into diagnostic output, or open the controller port on the Internet. If accessing it from elsewhere, use a private, authenticated TLS ingress or SSH tunnel.

| Environment | Default | What it sets |
| --- | --- | --- |
| `PABU_LISTEN` | `127.0.0.1:8080` | Standalone listening address. Compose explicitly binds inside its private bridge and publishes only to host loopback. |
| `PABU_ALLOW_PRIVATE_BIND` | off | Set to `1` only when a private bridge or trusted ingress isolates the listener, and set the exact public origin. This flag does not configure TLS. |
| `PABU_PROJECT` | `pangolin` | Override and lock the Compose project shown in Settings |
| `PABU_BACKUP_DIRECTORY` | `/data/backups` | Override and lock the backup path shown in Settings. Staged archive creation uses its separately configured vault. |
| `PABU_STATE_PATH` | `/data/controller.sqlite` | Local SQLite state in the private persistent volume |
| `PABU_PUBLIC_ORIGIN` | Loopback only unless configured | Exact trusted HTTPS origin (or loopback HTTP) for settings changes |
| `PABU_OPERATOR_TOKEN_FILE` | `/run/secrets/operator_token` | One line of 32–256 bytes, in a regular file readable only by the owner or trusted group |

Settings saved through the UI and the last 500 settings activity events are stored in SQLite. A save is rejected if another tab has changed the saved values; reload before reapplying your edits. An environment variable overrides the saved setting and locks its control. The app uses one SQLite driver, `modernc.org/sqlite`, so both target architectures build without CGO. The database does not contain the operator credential. Keep the Docker volume private.

See [runtime and recovery verification](docs/runtime-status.md) for what runs, what was tested, and which workflows remain disabled.

## Reach the preview from your phone

Use the [tailnet-only Tailscale Serve setup and phone recovery checklist](docs/phone-recovery.md). A separate management host keeps the controller reachable even when Pangolin is down. No public controller port is needed.

## Secure transfer tools (dev)

See the [staged archive, independent recovery, and read-only SSH preflight guide](docs/secure-transfer.md). The tools require an already-consistent snapshot and a separately enrolled helper. They do not yet stop services, migrate a live VPS, or write DNS.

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
