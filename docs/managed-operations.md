# Manage a Pangolin VPS from Settings

This development build supports a specific Linux Docker Compose layout. Test a disposable pair before trusting it with production. Run the controller on a separate machine so stopping Pangolin cannot interrupt its own management connection. Keep a separate verified recovery copy.

## Before you start

- Use one controller per private state volume. Open it through the configured private HTTPS origin or the loopback address published by the example Compose deployment. Sign in as the operator. Read-only mode blocks changes.
- Use existing public VPS addresses and non-root SSH users. In **Hosts & DNS**, save each SSH address, port, role, user and SHA256 host fingerprint. Verify fingerprints independently through the VPS console. Leave the optional mounted credential reference empty. The mounted-key preflight is a separate read-only tool.
- Use dedicated unencrypted SSH key files. You never copy or run scripts on the VPS yourself: the controller sends fixed, read-only checks and the operation scripts over SSH.
- **Prerequisites are checked for you.** In **Hosts & DNS**, choose **Check prerequisites** on a VPS. The controller signs in, reads what is installed (Python 3.8+ with SQLite, Docker Engine, Docker Compose v2, GNU tar, `ss`, passwordless sudo, free disk space, the Pangolin stack and database) and shows, per feature, what is missing with a command to install it for that distribution (Debian and Ubuntu, Fedora/RHEL/Rocky/Alma, Alpine, Arch, openSUSE). Backups, upgrades and migration run the same check first and stop before changing anything when something is missing. Overview shows missing items and installation commands for each checked host. Reports expire after 24 hours. The controller checks the backup source every 12 hours and again before each capture. It checks both VPSs again after migration confirmation.
- Run package commands on the named VPS. Docker CE commands assume the official package repository is configured. Follow the instructions for [Debian](https://docs.docker.com/engine/install/debian/) or [Ubuntu](https://docs.docker.com/engine/install/ubuntu/) and check for conflicting packages first. A VPS administrator should review sudo access separately. The app does not install packages or edit sudoers.
- Backups need read access to the live database, directly or through passwordless sudo. Upgrades need Docker and write access to the stack, directly or through passwordless sudo, and a non-root user. Moves need a non-root user with passwordless sudo on both hosts.
- Keep the controller state directory private. It contains the database, worker settings, receiver draft and active receiver, local encryption keys, operation results, and managed archive vault. Encryption protects copied records in isolation. A person with the full volume can recover the stored credentials. The controller keeps upgrade and migration keys and the Cloudflare token only in memory.

## Backups

1. Select **Settings → Backups & schedule**. Choose a source VPS and supply its SSH key.
2. Enter a public hybrid age recipient or download a newly generated recovery key. The controller generates and returns the identity once. Verify the download, store it offline and confirm you have it. Keep prior identities for earlier archives.
3. If you generated a key, choose the downloaded file again so the controller can confirm it unlocks the recipient; backups stay disabled until it does. Optionally select a daily time and time zone (your browser's zone by default). Review and activate. The controller checks the host's prerequisites, the SSH identity and the readable database before saving the source. Check the effective schedule for existing pause or cadence overrides.
4. In **Backups**, review and confirm the first capture. Check its result and download the encrypted archive while the enrollment is active. Verify recovery separately. Use the schedule controls to pause, resume or change cadence. Disable capture in Settings to stop manual and scheduled runs.

The environment's safety settings still apply to SSH backups: `PABU_BACKUP_FRESHNESS_HOURS` (26 hours when unset and a daily time is set), `PABU_BACKUP_MAX_RETRIES`, `PABU_BACKUP_CATCHUP`, `PABU_ARCHIVE_SECONDARY_DIRECTORY`, `PABU_ARCHIVE_KEEP_RECENT`, `PABU_MAX_ARCHIVE_MB` and `PABU_CAPTURE_TIMEOUT` (5 minutes when unset). Automatic quarantine needs the recovery verifier, which SSH database backups do not have.

This source captures only `/opt/pangolin/config/db/db.sqlite` up to 64 MiB. It uses the online SQLite backup API on the host, validates the transferred snapshot and seals it in the controller volume. Compose files, certificates, other databases and application files need separate protection. Changing the source profile invalidates its saved SSH binding. Re-enroll after an edit. Existing environment-provided archive and scheduling options remain the initial defaults until explicitly superseded. Disabling stops capture and preserves files. It does not restore the previous environment configuration.

## Notifications

In **Settings → Notifications**, review an HTTPS receiver, its public pinned address and preset. Set the signing secret and confirm the encrypted draft. Activate its revision, then confirm a test and check the latest test response and recorded deliveries separately. An edited draft has no effect until activated. Changing destinations or disabling delivery clears pending deliveries for the old receiver. Disabling survives controller restarts.

## Updates

Use **Settings → Updates** to track an exact stable installed version or disable daily checks. In **Updates → Update a VPS**, choose the saved source, enter its current and target versions, choose a one-time SSH key, and type the confirmation. Allow downtime. The target must be the latest stable same-major release returned by the upstream check.

The host needs Python 3.8+, Compose v2, a healthy Pangolin service using the official image and the local SQLite deployment at `docker-compose.yml` in the VPS's Pangolin folder (`/opt/pangolin` unless you set another on **Hosts & DNS**). Existing custom Compose overrides are unsupported. Before Pangolin stops, the updater checks the host's prerequisites, the Python version, that `config/` holds no symbolic links and that the disk has room for the snapshot. It then pulls the target image, stops Pangolin and verifies a private local backup under `.pabu/` in that folder, keeping the three newest snapshots. It writes the managed image override, starts the service and verifies the image, health and open SQLite file. On success, check routes and follow **Track this installed version** to update monitoring.

Before candidate startup, a preparation failure restarts the previous image. Once startup is attempted, the updater assumes the database changed even if health checks fail. It stops the candidate, moves its config to `.pabu/<job>/failed/`, puts back the verified pre-update config, Compose file, `.env` and override with their original owners and modes, checks every file against the snapshot manifest and starts the previous image. Outcome 22 (`rolled_back`) means the previous version is running again on its pre-update data. If any part of that rollback fails, the updater stops Pangolin, disables its container restart policy and reports outcome 24 (`recovery_required`); follow the steps below. Outcome 23 or an unknown result requires immediate inspection because shutdown or recovery could not be confirmed.

1. Keep traffic closed. Confirm all Pangolin writers are stopped and prevent external automation from starting them. Preserve the failed config tree, including SQLite sidecars, and the override separately.
2. Check the exact job directory shown in the UI. Verify the pre-update snapshot against `manifest.json` and an independent recovery copy. Reconcile any writes accepted after the snapshot before restoring.
3. Under supervision restore the complete config tree into an empty directory, together with the original Compose file, optional environment file and original override. Remove the candidate override if the snapshot had none. Avoid mixing database files from different attempts.
4. Confirm the original image and start only the restored deployment. Verify the original login, data and resource routes before reopening traffic.

## Live migration

Use disposable hosts until both profiles pass the [acceptance matrix](recovery-acceptance.md). Provision a controller with the signed recovery verifier, enrolled vault and stage-bound receipt for this stack. A managed SQLite-only capture cannot supply this proof. The controller rechecks the latest signature, profile, age (under two hours), scope, stage identity and encrypted archive bytes. The review binds that proof, inventory, revision, project and the operator's route configuration.

Set `PABU_MOVE_CHECKS` on the controller to a private JSON object using this shape. Replace the placeholders with independently established lowercase SHA-256 values.

```json
{
  "dashboard": "dashboard.example.org",
  "routes": [
    {"hostname": "app.example.org", "path": "/ready", "sha256": "<response digest>", "newtPeerSHA256": "<peer digest>"}
  ]
}
```

Include one to eight unique read-only HTTPS markers, covering every selected name except the dashboard. Enroll at least one Newt-backed marker. Hash the exact response bytes and the corresponding Gerbil WireGuard peer's base64 public key text without a newline. The controller checks trusted port 443 directly on each host and requires enrolled peers on `wg0` to have handshakes within 180 seconds. Arrange for Newt to reach the destination before public DNS changes. Unlisted paths are outside the proof.

For the CrowdSec receipt, also set the top-level `crowdSecDenySHA256` to the digest of the expected nonempty HTTP 403 body shared by all markers. The Compose service must be named `crowdsec`. Prearrange the source public IPv4 as a denied test client for these routes, with the controller allowed. The source must be able to bind that address and reach the destination directly over trusted HTTPS. The worker creates no bans. For the explicit no-CrowdSec receipt omit the denial digest and service. Both hosts need Python 3 and Gerbil needs `wg`.

1. Use a standard project named `pangolin` under `/opt/pangolin` with Pangolin, Gerbil and Traefik, stack-local bind mounts and no external data, named volumes or symlinks. Both machines require Docker Compose, GNU tools and free space. The destination must have an unused installation path and available ports.
2. In **Hosts & DNS**, save each exact Cloudflare DNS-only A record with its zone ID, including the dashboard. The records must point to the public IPv4 used for the source SSH connection. Select every source record. Mixed providers, proxied, wildcard, shared or IPv6 records are unsupported.
3. Select **VPS migration**, choose the hosts, enter the destination public IPv4 and save the draft. Attach the current recovery receipt and verify independent backups. Select **Review saved migration**.
4. Under **Move the live stack**, check the enrolled dashboard, select both SSH keys and choose **Check destination access**. This read-only step checks pinned SSH and non-interactive sudo. It requires a writable, root-owned `/opt` without group or world write access. Both `/opt/pangolin` and `/opt/.pabu-stage` must be absent, including dangling symlinks.
5. Confirm the proposed `/opt/pangolin` folder, destination SSH user, owner, group, UID, GID and octal mode. The folder inherits the source directory's permissions. Owner and group names must resolve to the same numeric IDs on both hosts. Owner access must include read, write and traverse. World write and special mode bits are unsupported. The controller does not create users, change group memberships or remap IDs. Review service accounts for nested bind mounts separately.
6. Supply the scoped Cloudflare DNS read/edit token and type the destination confirmation. The ten-minute review must remain current through DNS writes. Keep the controller running, prevent source restarts and freeze other changes. Expect downtime.
7. The worker rechecks prerequisites and access before stopping the source. It verifies the offline archive and restored directory metadata before starting the destination. Before each DNS write it checks dashboard health and setup, markers, peers, applicable denial, recovery evidence, source shutdown and provider state. It reads back each change. The latest step and verified record count are saved.
8. After success, verify DNS propagation, application routes and Newt connectivity. Update host roles and domain mappings in **Hosts & DNS**. Re-enroll backups for the new source. Retain the old machine and the private copies in `/opt/.pabu-source` and `/opt/.pabu-stage` until recovery is independently verified.

Before destination startup, the worker attempts to restart the source if transfer fails. After startup begins, it never restarts the source automatically. If shutdown becomes uncertain, stop writes on both hosts and reconcile data before reopening one writer. Cloudflare updates are sequential. Reconcile every record after a partial result, including the last attempted write if its reply was lost. After an interruption, check the last recorded outcome and both hosts. The controller never replays the operation on startup. A failed move can require manual recovery or cleanup of reserved staging directories.
