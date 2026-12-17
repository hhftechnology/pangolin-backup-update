<div align="center">
  <h1>Pangolin Backup &amp; Move</h1>
  <p><strong>Backup, restore and plan a move of a self-hosted Pangolin stack.</strong></p>
  <p><a href="#run-the-dev-preview">Run the dev preview</a> · <a href="docs/architecture.md">Architecture</a> · <a href="https://github.com/hhftechnology/pangolin-backup-update/releases">Releases</a> · <a href="https://forum.hhf.technology/">HHF community</a></p>
</div>

> **Development branch.** This is a clean rewrite in progress, not a replacement you can deploy for production recovery yet. This preview runs the authenticated Overview, Settings, Activity, and safety guide. The backup format, DNS plan, release lookup, and migration gate are separately tested Go packages. Real VPS deployment, backup scheduling, provider writes, CrowdSec migration, and automated upgrade are not enabled.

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

## Run the dev preview

Requires Docker with the Compose plugin. Run this from a checkout of the development branch:

```sh
umask 077
mkdir -p .secrets
chmod 700 .secrets
if [ ! -e .secrets/operator_token ]; then
  openssl rand -hex 32 > .secrets/operator_token
fi
chmod 444 .secrets/operator_token
docker compose -f compose.example.yml up --build
```

Open **http://127.0.0.1:8088/** and enter username `operator` and the value stored in `.secrets/operator_token`. The host directory is private to its owner. Docker mounts the credential file read-only for the non-root container. Do not move this secret into an environment variable, paste it into diagnostic output, or open the controller port on the Internet. If accessing it from elsewhere, use a private, authenticated TLS ingress or SSH tunnel.

| Environment | Default | What it sets |
| --- | --- | --- |
| `PABU_LISTEN` | `:8080` | Address inside the container; Compose publishes it to host loopback only |
| `PABU_PROJECT` | `pangolin` | Override and lock the Compose project shown in Settings |
| `PABU_BACKUP_DIRECTORY` | `/data/backups` | Override and lock the backup destination shown in Settings; this release does not create backups |
| `PABU_STATE_PATH` | `/data/controller.sqlite` | Local SQLite state in the private persistent volume |
| `PABU_PUBLIC_ORIGIN` | Loopback only unless configured | Exact trusted HTTPS origin (or loopback HTTP) for settings changes |
| `PABU_OPERATOR_TOKEN_FILE` | `/run/secrets/operator_token` | A readable file containing a strong operator credential |

Settings saved through the UI and the last 500 settings activity events are stored in SQLite. An environment variable overrides the saved setting and locks its control. The app uses one SQLite driver, `modernc.org/sqlite`, so both target architectures build without CGO. The database does not contain the operator credential. Keep the Docker volume private.

## Reach the preview from your phone

Use the [tailnet-only Tailscale Serve setup and phone recovery checklist](docs/phone-recovery.md). A separate management host keeps the controller reachable even when Pangolin is down. No public controller port is needed.

## Secure transfer tools (dev)

See the [encrypted archive and read-only SSH preflight guide](docs/secure-transfer.md). The tools require an already-consistent snapshot and a separately enrolled helper. They do not yet stop services, migrate a live VPS, or write DNS.

## Do’s and don’ts

- Test a restore away from the active host before trusting a backup.
- Keep a copy of the recovery key separate from both hosts.
- Move at the source version, then consider upgrading separately.
- Check crowd protection and a real Newt reconnect before moving DNS.
- Never allow both hosts to accept writes for the same stack.
- Never switch back blindly if the new host accepted writes.

## Development checks

```sh
go vet ./...
go test -race -count=1 ./...
golangci-lint run
govulncheck ./...
cd ui
npm ci
npm run build
CHROME_EXECUTABLE="$(command -v google-chrome)" npm test
```

The controller container has no Docker socket, host network, or added capabilities. The architecture notes spell out the host-helper boundary before live operations are added.

## Upgrading from the old scripts

The shell tool is unchanged on the existing `main` branch. This development branch does not import its archives or rewrite its schedules. Do not remove a working legacy schedule until you have a separately verified recovery path.
