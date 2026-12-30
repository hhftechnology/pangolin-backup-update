# Phone-first rescue and migration

**Status:** the dev preview documents and configures private phone access. The full rescue, backup scheduling, deployment and cutover flows below are release acceptance criteria, not available operations yet.

## Reach the controller without Pangolin

Install the controller on a separate management host that can reach the enrolled VPSs without Pangolin, Gerbil or Newt. Prefer a separate failure domain. Keep the encrypted backup off the source VPS, with a separate recovery identity and credentials accessible during an outage. The controller must not depend on Pangolin for identity, proxying, DNS, or reaching the backup.

Use [Tailscale Serve](https://tailscale.com/docs/features/tailscale-serve) to proxy to the existing host-loopback port. Do not use Funnel. Restrict the controller's Serve port to the operator's approved devices or group with your tailnet policy, and keep the controller's single operator credential. Tailscale runs on the host; the application container does not need a Tailscale socket, host network or privileges.

1. Enroll the separate host and phone in your tailnet. Enable Tailscale HTTPS certificates. Choose a dedicated hostname and an unused Serve port.
2. Set the exact HTTPS origin when launching the preview:

   ```sh
   PABU_PUBLIC_ORIGIN=https://backup-controller.example.ts.net docker compose -f compose.example.yml up --build -d
   tailscale serve --bg --https=443 http://127.0.0.1:8088
   ```

   Substitute your host's real tailnet hostname. If Serve uses a nonstandard HTTPS port, include it in the origin. Leave Compose's published binding at `127.0.0.1`; don't attach a public reverse-proxy route.

   Serve is a TLS proxy in front of the controller, so the controller must also trust it, as in [HTTPS in front](../README.md#open-the-dashboard-from-another-computer). Print the preview's Compose network gateway, the address the controller sees Serve at:

   ```sh
   docker inspect --format '{{range .NetworkSettings.Networks}}{{.Gateway}}{{end}}' "$(docker compose -f compose.example.yml ps -q controller)"
   ```

   Then save both settings in `.env` beside `compose.example.yml`, using the address it printed, so every later Compose command keeps them, and start the preview again:

   ```sh
   PABU_PUBLIC_ORIGIN=https://backup-controller.example.ts.net
   PABU_TRUSTED_PROXIES=172.18.0.1
   ```

   ```sh
   docker compose -f compose.example.yml up --build -d
   ```

   Without `PABU_TRUSTED_PROXIES`, sign-in works but host checks, notification setup and managed updates are refused, and the controller logs a warning at startup.
3. On the phone, join the tailnet, open the exact HTTPS URL, and sign in as `operator`. Verify Settings can save. Repeat from outside the tailnet and verify it is not reachable. Check this path *before* an outage.

For a destination VPS not yet enrolled, the operator must first be able to initialize it from the provider's mobile console or an approved cloud-init image. The controller will not take a root password or silently accept a new SSH fingerprint. Initial enrollment and the trusted host-key check are explicit boundaries. After enrollment the phone should be sufficient to run the migration.

## Operator controls required for v1

| Control | Required behavior |
| --- | --- |
| Dry run | Read only: preview the source manifest, capacity, held ports, paths, compatible images, downtime and DNS changes. No writes, start/stop, upload, prune, or cutover. |
| Flexible scheduling | Manual, daily, weekly or cron-style schedules with an explicit timezone and next-run preview. Persist jobs, prevent overlap per stack, and report missed runs rather than launching an unbounded backlog. |
| Automated backups | Capture selected Compose/configuration and enrolled data consistently; encrypt off-host; verify completion, manifest and recovery prerequisites. No green badge for an incomplete archive. |
| Retention | Preview what will expire. Keep a protected known-good recovery point and the snapshot required by any running restore or upgrade. Never delete the last good backup. |
| Auto-prune | Separate opt-in for managed backups and superseded stack image refs. Never run host-wide prune or delete unrelated images, files or Docker volumes. |
| Automatic update detection | Show installed vs. stable upstream versions and release links. Treat unreachable upstream, rate limits and unknown versions as errors, not “up to date.” |
| Selective and safe updates | Select only compatible enrolled services. Verify a fresh recovery point before changes; test the new stack and retain the previous matching images, config and data. Automatic apply off by default. |
| Notifications | Redacted in-app history plus an optional external destination independent of Pangolin. Report failed/late jobs, stale backups, recovery blockers, new releases and completion. Send test notifications before relying on delivery. |
| Quick Rescue | Select an encrypted backup, verify identity, integrity, version, data and destination first, stage safely, then start and verify TLS/dashboard/routes/Newt/CrowdSec. Don't overwrite the only copy. |
| Phone migration | Preview, verify source and destination, enroll if needed, stage same-version restore, rehearse, freeze writes and capture the final snapshot, approve exact cutover, verify DNS/service, and display recovery actions. |

## Design and evidence checklist

Use pinned native Nathan Sanders YADS and Base UI throughout. The phone flow must use the native [MobileNav](https://nathan-sanders.github.io/yet-another-design-system/?path=/story/components-mobilenav--playground); desktop uses native SideNav. Use YADS layout tokens and form labels, Skeleton for first load, visible pending states without clearing old data, and reduced-motion-compatible transitions. Put the risky operation summary and explicit confirmation in native dialogs; never rely on hover. No second component system.

Release gate: a phone on the tailnet completes a rehearsal with the Pangolin lab stack stopped, restores from an off-host backup, and reaches the destination without a laptop. A browser test covers the narrow layout and lost/recovered connection; a real two-VM run covers off-host storage, CrowdSec decisions, Newt, explicit DNS approval and rollback. A disconnected phone or controller restart may reconnect to job progress but must never repeat a destructive, approval-gated operation automatically. Test retention, denied cutover, incomplete backup, failed notifications and settings persistence separately.
