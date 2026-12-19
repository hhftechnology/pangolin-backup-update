# Manage a Pangolin VPS from Settings

This development build supports a specific Linux Docker Compose layout. Test a disposable pair before trusting it with production. Run the controller on a separate machine so stopping Pangolin cannot interrupt its own management connection. Keep a separate verified recovery copy.

## Before you start

- Use one controller per private state volume. Open it through the configured private HTTPS origin or the loopback address published by the example Compose deployment. Sign in as the operator. Read-only mode blocks changes.
- Use existing public VPS addresses and non-root SSH users. In **Hosts & DNS**, save each SSH address, port, role, user and SHA256 host fingerprint. Verify fingerprints independently through the VPS console. Leave the optional mounted credential reference empty. The mounted-key preflight is a separate read-only tool.
- Use dedicated unencrypted SSH key files. For backup, the login needs Python 3 with SQLite and read access to the live database and its WAL files. Upgrades require Docker access and write access to the stack. Moves require non-interactive sudo on both hosts. Provisioning machines, installing Docker and granting credentials are outside this workflow.
- Keep the controller state directory private. It contains the database, worker settings, receiver draft and active receiver, local encryption keys, operation results, and managed archive vault. Encryption protects copied records in isolation. A person with the full volume can recover the stored credentials. The controller keeps upgrade and migration keys and the Cloudflare token only in memory.

## Backups

1. Select **Settings → Backups & schedule**. Choose a source VPS and supply its SSH key.
2. Enter a public hybrid age recipient or download a newly generated recovery key. The controller generates and returns the identity once. Verify the download, store it offline and confirm you have it. Keep prior identities for earlier archives.
3. Optionally select a daily UTC time. Review and activate. The controller verifies the SSH identity, login and readable database before saving the source. Check the effective schedule for existing pause or cadence overrides.
4. In **Backups**, review and confirm the first capture. Check its result and download the encrypted archive while the enrollment is active. Verify recovery separately. Use the schedule controls to pause, resume or change cadence. Disable capture in Settings to stop manual and scheduled runs.

This source captures only `/opt/pangolin/config/db/db.sqlite` up to 64 MiB. It uses the online SQLite backup API on the host, validates the transferred snapshot and seals it in the controller volume. Compose files, certificates, other databases and application files need separate protection. Changing the source profile invalidates its saved SSH binding. Re-enroll after an edit. Existing environment-provided archive and scheduling options remain the initial defaults until explicitly superseded. Disabling stops capture and preserves files. It does not restore the previous environment configuration.

## Notifications

In **Settings → Notifications**, review an HTTPS receiver, its public pinned address and preset. Set the signing secret and confirm the encrypted draft. Activate its revision, then confirm a test and check the latest test response and recorded deliveries separately. An edited draft has no effect until activated. Changing destinations or disabling delivery clears pending deliveries for the old receiver. Disabling survives controller restarts.

## Updates

Use **Settings → Updates** to track an exact stable installed version or disable daily checks. In **Updates → Update a VPS**, choose the saved source, enter its current and target versions, choose a one-time SSH key, and type the confirmation. Allow downtime. The target must be the latest stable same-major release returned by the upstream check.

The host needs Python 3.11+, Compose v2, a healthy Pangolin service using the official image and the local SQLite deployment at `/opt/pangolin/docker-compose.yml`. Existing custom Compose overrides are unsupported. The updater pulls the target image, stops Pangolin and verifies a private local backup under `/opt/pangolin/.pabu/`. It writes the managed image override, starts the service and verifies the image, health and open SQLite file. It attempts image rollback after failure. Database migrations may still require recovery. Check routes, then follow **Track this installed version** to update monitoring. Other service changes remain previews.

## Live migration

1. Use a standard project named `pangolin` under `/opt/pangolin` with Pangolin, Gerbil and Traefik, stack-local bind mounts and no external data, named volumes or symlinks. Both machines require Docker Compose, GNU tools and free space. The destination must have an unused installation path and available ports.
2. In **Hosts & DNS**, save each exact Cloudflare DNS-only A record with its zone ID, including the dashboard. The records must point to the public IPv4 used for the source SSH connection. Select every source record. Mixed providers, proxied, wildcard, shared or IPv6 records are unsupported.
3. Select **VPS migration**, choose the hosts, enter the destination public IPv4 and save the draft. Review recovery evidence and verify independent backups. **Review saved migration** checks the revision. This alone cannot change traffic.
4. Under **Move the live stack**, choose the dashboard hostname, supply both SSH keys and a scoped Cloudflare DNS read/edit token, then confirm the destination within ten minutes. Keep the controller running and freeze other changes. Expect downtime.
5. The worker checks pins, layout, DNS and source health, stops the source, transfers an offline archive through the controller, compares the digest and extracted files, then starts the destination. It verifies trusted dashboard HTTPS and completed setup before changing and reading back each DNS record. The latest step and verified record count are saved.
6. After success, verify DNS propagation, application routes and Newt connectivity. Update host roles and domain mappings in **Hosts & DNS**. Re-enroll backups for the new source. Retain the old machine and the private copies in `/opt/.pabu-source` and `/opt/.pabu-stage` until recovery is independently verified.

Before destination startup, the worker attempts to restart the source if transfer fails. After startup begins, it leaves the source stopped to avoid two writers. Cloudflare updates are sequential. A partial result requires reconciling the reported records and host state before proceeding. After an interruption, check the last recorded outcome and both hosts. The controller never replays the operation on startup. A failed move can require manual recovery or cleanup of reserved staging directories.
