# Secure transfer tools (dev)

These commands are for already-consistent operator-staged inputs and a **read-only** SSH rehearsal. They do not take live database snapshots, copy a running server, change ports, or run Docker remotely.

## Create and check an encrypted archive

Generate an age hybrid recovery identity (ML-KEM-768 + X25519) on the operator workstation using the v1.4+ age CLI: `age-keygen -o recovery.agekey`. Keep that private file (mode 0600) separate from the VPS and the controller. Export only the public recipient with `age-keygen -y recovery.agekey > recipient.txt`.

```sh
mkdir -m 700 private-vault
pangolin-backup archive create --staged ./consistent-stage \
  --recipient-file ./recipient.txt --output ./private-vault/pangolin.age
pangolin-backup archive verify --archive ./private-vault/pangolin.age \
  --identity-file ./recovery.agekey
pangolin-backup archive restore --archive ./private-vault/pangolin.age \
  --identity-file ./recovery.agekey --destination ./new-rehearsal
```

Use a private destination on a filesystem that supports atomic, no-overwrite hard-link publication, such as a local Linux filesystem. The encrypted file is staged, synced, and published only after successful writing and encryption finalization. The archive includes SHA-256 file checksums. The age stream provides encryption and integrity relative to the key; a public recipient alone does not prove which operator created a backup. Never restore an unexpected artifact. Do not archive live database files or share the recovery identity. Restore only to an absent directory under a trusted parent on Linux. If the filesystem does not support atomic non-replacing directory publication, restore stops without replacing anything. The controller does not retain the recovery key.

## Read-only host preflight

Build the Linux helper `pabu-host` from `./cmd/pabu-host`. A host administrator must enroll it out of band, using a dedicated unprivileged SSH account and a root-owned `/etc/pabu-host.json` that account cannot edit. Example for a **lab only**:

```json
{"project":"pangolin-lab","directory":"/srv/pangolin-lab","ports":[{"protocol":"tcp","port":443},{"protocol":"udp","port":51820}]}
```

The administrator must configure the individual authorized key with OpenSSH `restrict` and a forced command pointing at the helper. Do not give this account sudo, Docker group access, or an unrestricted key. Verify its SSH host-key fingerprint from a trusted console before saving it. The client will not trust the first key it sees, use an SSH agent, or silently accept key changes.

```sh
pangolin-backup host-preflight --address 192.0.2.10:22 --user pabu-preflight \
  --host-key 'SHA256:REPLACE_WITH_VERIFIED_FINGERPRINT' \
  --key-file ./private/host-key --project pangolin-lab
```

This reports free bytes and whether the helper sees TCP listeners or bound UDP sockets on the declared ports in its Linux network namespace. An empty result does not reserve a port or prove a bind will succeed. It neither scans other hosts nor proves network reachability. A later real Newt and HTTPS rehearsal is required before DNS cutover. Never change firewall or DNS settings based solely on this report.

## Controller: archive an approved staged copy

The opt-in **Backups** screen can seal one operator-staged copy (up to 64 MiB across at most 1,000 entries). It is not a live backup job, a scheduler, or a restore route. On the private controller, configure all four values and an explicit `PABU_PUBLIC_ORIGIN`:

- `PABU_ARCHIVE_STAGE_ID`: a unique, non-sensitive identifier such as `lab-check-01`. Changing the configured stage or recipient requires a new ID.
- `PABU_ARCHIVE_STAGE_DIRECTORY`: absolute path to a private directory of immutable, already-consistent copies. Mount it read-only in a container. Do not point this at a running database or the live application directory.
- `PABU_ARCHIVE_VAULT_DIRECTORY`: absolute path to a separate private writable directory; mount durable off-host storage if required. Do not nest it within the stage or vice versa. Both directory paths must be symlink-free with owner-only access. Keep parent paths controlled by the operator.
- `PABU_ARCHIVE_PUBLIC_RECIPIENT`: 1 to 3 comma-separated public hybrid age recipient lines. Never set a recovery identity on the controller.

Additional controller controls:
- `pangolin-backup check-config` runs the controller's startup checks on the environment, the operator credential, the UI build directory and the backup and update settings saved in Settings, and exits non-zero on any of these the controller would refuse. It changes nothing and does not open the live state database or test the listen address.
- `pangolin-backup doctor` checks existing state SQLite offline without creating or migrating it, verifies configured paths, and checks whether an optional rescue worker heartbeat matches the enrolled profile. Stop the controller for a reliable SQLite inspection; sidecar files cause a hold.
- `PABU_READ_ONLY=1` disables mutating UI/API actions while allowing read-only inspection and encrypted exports. Any value other than `1`, `0` or unset stops the controller.
- `PABU_ALLOW_QUARANTINE_DELETE=1` opts in to operator-triggered deletion of quarantined copies after closeout.

Review the stage and select **Create encrypted archive**. It attempts to produce `<stage-id>.age` without overwriting anything. Concurrent or repeated requests for the same stage cannot start another attempt. The ledger records the reservation before file publication and completion only after publication and sync. An interrupted or unconfirmed result is not safe to retry blindly: inspect the vault separately. Keep the same SQLite state on restart. The schema is v9; preserve an earlier controller-state backup if you may need to run an earlier binary.

Backup history shows the last 30 attempts, even if the current stage is disabled. It records outcomes from the controller database, not the current contents of the vault. **Protect backup** pins a sealed entry with its recorded ciphertext fingerprint. Removing protection only changes controller metadata; this version has no automatic cleanup or deletion action. **Check stored copy** reads the sealed file in the currently configured vault and compares its encrypted bytes with the recorded fingerprint. A match does not decrypt or prove recovery. Checking neither changes the file nor marks the backup safe to delete. For newly sealed archives, compare the recorded SHA-256 with the encrypted file on the recovery host using `sha256sum`. For recovery, supply the trusted digest as `--expected-sha256` to `archive verify` or `archive restore`. The CLI checks the exact encrypted stream as it authenticates and reads it; a mismatch leaves the final restore directory absent. The flag is optional only for older archives without a recorded digest. Keep the digest and the recovery identity independently trusted. A matching ciphertext digest is not proof of recovery. Copy the artifact through the approved private channel, then verify it and restore it to an empty, isolated destination with the recovery identity as documented above. Check expected contents before relying on it.

## Local capture for Pangolin’s SQLite Compose layout

Confirm the deployment uses **SQLite**, not the PostgreSQL image or connection configuration. Pangolin documents [both database backends](https://docs.pangolin.net/self-host/advanced/postgresql) and places the SQLite database at [`config/db/db.sqlite`](https://docs.pangolin.net/self-host/manual/docker-compose). A leftover SQLite file is not evidence of which backend is active.

On a Linux operator machine with a trusted source tree and a separate private staging parent, run:

```sh
pangolin-backup stage-pangolin-sqlite \
  --compose-dir /path/to/confirmed-sqlite-install \
  --new-stage /path/to/private-stages/pangolin-db-stage
```

The command uses the [SQLite Online Backup API](https://www.sqlite.org/backup.html) over a read-only connection, not a filesystem copy. It reads a fixed database path, uses a short bounded read, and writes a standalone private database under the new stage. It limits the snapshot to 64 MiB, rejects existing destinations, verifies the result with SQLite `quick_check` and syncs it before publication. If the source uses WAL, the regular WAL and SHM files must already exist; use a read-only source mount and do not use SQLite’s immutable option with a running writer. If prerequisites fail, leave the source alone and use an approved stopped-stack export or a separately verified method.

This stage contains **only the database**. It does not capture Compose manifests, server secrets, Gerbil keys, certificates, Traefik or CrowdSec state, or PostgreSQL; it does not prove those pieces are from the same point in time. Treat the output as sensitive plaintext until it is sealed with your public recovery recipient. Verify and restore the resulting archive to an isolated new path. A restored SQLite file alone is not readiness to cut over or roll back a stack.

### Controller: capture the running Pangolin database

On Linux, also set `PABU_ARCHIVE_SQLITE_SOURCE_DIRECTORY` to the canonical root of a confirmed **SQLite** Pangolin Compose installation, mounted read-only in the controller. The stage setting becomes a private writable scratch directory. The source, scratch and vault must be independent; expose only the data needed for capture and do not mount a Docker socket. The non-root controller needs read access to the database and existing SQLite sidecars. Use a fresh stage ID per capture, as in prepared-stage mode.

The Backups screen explicitly scopes the operation to the database. Review and select **Capture and encrypt database**. The controller captures a consistent SQLite snapshot, encrypts it into the configured vault and removes its temporary plaintext work directory. Use a private encrypted scratch volume: if the process is killed mid-capture, the reservation is not repeated and a temporary directory may need operator cleanup after inspecting the vault. The location and recovery identity are not exposed to the browser.

Database-only capture can be [scheduled daily or weekly](configuration.md#optional-scheduled-backups) on an enrolled controller. It does not discover or capture a full Compose stack. A separate operator must still verify and restore the result with the off-host recovery identity.

### Controller: add prepared Compose and recovery files

With database capture configured, set `PABU_ARCHIVE_STACK_STAGE_DIRECTORY` to a separate owner-only directory mounted read-only. It must contain exactly one standard root Compose filename and `config/config.yml`. Include only immutable, reviewed copies from that deployment, such as the matching Traefik configuration, Gerbil key, certificates, and an **already consistent, offline** CrowdSec database and configuration if used. Remove logs and unrelated data before staging. Never include Pangolin's `config/db` directory or any SQLite WAL, SHM or rollback journal; capture creates the Pangolin database itself. The same total archive limits apply.

Use **Review recovery bundle** and **Capture and encrypt bundle**. The new archive contains the staged files plus the online-consistent Pangolin database, with a checksum manifest. 

#### CrowdSec's stock links and the archive format

A backup holds plain files and folders, plus the links CrowdSec's stock image makes in a Pangolin installer's layout, and nothing else. CrowdSec's config folder is `config/crowdsec` (mounted at `/etc/crowdsec`) and its data folder is `config/crowdsec/db` (mounted at `/var/lib/crowdsec/data`). Exactly two kinds of link are kept:

- **Hub links:** a link inside `config/crowdsec` whose target, absolute under `/etc/crowdsec/` or relative, names a plain file or folder in `config/crowdsec` of the same backup, with no link on the way. The target is read one part at a time, as the kernel reads it: every folder it passes through, including one it then leaves with `..`, must be a plain folder, and it never climbs out of `config/crowdsec`. `cscli` enables hub parsers, scenarios and collections this way.
- **Data links:** a link directly in `config/crowdsec/db` whose target is `/staging/var/lib/crowdsec/data/` followed by its own name, never `crowdsec.db` or its sidecars. The image's start script makes these for the data files it ships, and they resolve only inside the CrowdSec container.

Targets are at most 100 bytes of printable UTF-8. Any other link, a device, pipe or socket, a dangling hub link, a link through another link, or a file below a link stops the backup, and a crafted archive holding one is refused on verify, restore and rescue. Links are restored as links and never followed. `archive check-stack` accepts these two kinds and reports any other link as unsafe.

A backup that holds links uses manifest version 2, and every link appears in the manifest with its target. A backup without links keeps manifest version 1, byte for byte the format earlier versions wrote, so every existing archive verifies and restores as before. Versions before this change refuse a version 2 archive ("links and special files are not supported"), so restore a CrowdSec backup with this version or later. The pre-update snapshot of a managed update does not copy `config/crowdsec` at all, and a rollback leaves it, links included, exactly as it is (see [Updates](managed-operations.md#updates)). This captures neither custom/external storage nor other running services and cannot establish that manually staged files match the active stack. Keep the archive off-host and verify it with the separate recovery identity. The controller will not deploy or start the restored stack.

### Prepare an offline Pangolin rescue

On the Linux recovery host, create a private parent directory and supply a trusted fingerprint from backup history or an independently retained record:

```bash
pangolin-backup archive prepare-rescue \
  --archive /private/vault/instance.age \
  --identity-file /private/keys/recovery.agekey \
  --expected-sha256 "$EXPECTED_DIGEST" \
  --destination /private/recovery/new-instance
```

The final directory must not exist. This checks the archive identity, exact manifest, minimum Compose and Pangolin configuration files, and integrity of a standalone Pangolin SQLite database. Missing inputs, corrupt data or an occupied destination fail without publishing a new recovery directory. Generic or database-only archives can still use `archive restore` but do not qualify as prepared rescue bundles. Review restored Compose, service versions, credential mounts and paths independently; the command does not evaluate Compose, prove cross-service consistency, start any services, or change DNS.

### Check a staged Pangolin service after starting it

Run `pangolin-backup probe-staged-pangolin --hostname pangolin.example.test --address 192.0.2.10:8443` from the staging network. Use `--ca-file` only for a trusted private lab CA. This checks trusted HTTPS and whether the service reports healthy and setup complete. It dials the supplied IPv4 directly, keeping the hostname and SNI, and cannot prove login, routes, restored data identity or cutover readiness.

### Prove standalone boot separately

Only on a disposable local Linux amd64 Docker engine, as a non-root operator, can you use `boot-rescue` with `--isolated-local-docker`, `--source-version 1.28.3`, `--archive`, `--identity-file`, `--expected-sha256`, and `--account-sha256`. The account fingerprint is SHA-256 of the exact Pangolin account ID bytes (no newline) recorded independently before the backup, not its email, password, or a value read from the archive. Load the documented pinned on-host image from the normal trusted distribution path before testing; this command never pulls an image. It uses the local Docker socket only in this separate CLI and does not inherit remote Docker contexts.

The command checks a bundle up to 64 MiB, boots a disposable copy of its database using a generated standalone config, and checks health, completed setup and account presence. No network or host ports are opened. It never boots archived Compose, Traefik, Gerbil, Newt or CrowdSec, and does not prove login, tunnels, the original configuration or production readiness. It removes only its own temporary container and data. If interrupted forcibly, check for an owned `pabu-boot-…` container before disposing of the lab.

### Review retention without deleting backups

For an enrolled SQLite source and private vault, set `PABU_ARCHIVE_RETENTION_SCOPE` to a unique administrator-assigned identifier for that source/vault pairing. Use a new ID when the source or vault is replaced, even if it reuses the same paths. Only reservations made after enrollment can be bound to that scope; old records are never reassigned. Set `PABU_ARCHIVE_KEEP_RECENT` to 1–30 (default 7 when enabled).

Backups shows the policy on the last 30 ledger entries. Protected backups, old unscoped entries, unconfirmed attempts and the newest sealed backups stay held. Older in-scope archives also stay held until recovery can be proven. Neither a sealed archive, a matching encrypted copy, nor standalone SQLite boot alone authorizes deletion. This preview never scans, purges or modifies vault files.


When a recovery verifier is enrolled, **Backups → Retention review** checks
the same private vault on demand. It looks at up to 30 recorded attempts,
keeps the configured count of newest sealed backups, and never considers
unconfirmed, protected or differently enrolled copies. It reviews at most
one older copy. A kept recovery point must have a verified rehearsal within the past seven
days that is newer than the candidate. It is protected in addition to the
newest retained set if needed. Every retained file plus the candidate must
still match its stored fingerprint. A timeout,
missing file or mismatch holds the plan. Review does not move or delete
anything. The review fingerprint identifies the exact set at that time; it
is not authorization or long-lived proof of a stored copy.


To opt in to reversible moves on Linux, set
`PABU_ARCHIVE_RETENTION_QUARANTINE=1` alongside the enrolled recovery verifier.
Review the candidate, then confirm **Move to quarantine**. The controller
rebuilds the exact plan while archive state writes are locked, verifies the
vault files again, and moves only the confirmed older file into the vault’s
private `.pabu-retention-quarantine` directory without overwriting anything.
Choose **Return to vault** to restore its original path. The bytes are never
deleted, and quarantine does not free disk space. If both paths appear or a
move reports uncertainty, stop and inspect the two locations rather than
retrying. To automatically review and quarantine at most one eligible file after a
successfully sealed scheduled capture, also set
`PABU_ARCHIVE_AUTO_QUARANTINE=1` with an enabled backup schedule. The
controller preserves the latest verified recovery point even if it has aged
out of the recent set. If evidence is missing or stale, a file changed, a
newer reservation took over, or the capture did not seal, nothing moves.
The same slot is never replayed after a restart. Return and then protect a file
if you want to keep it out of subsequent reviews. Permanent deletion is not
implemented, and automatic quarantine does not free disk space.

### Optional verified browser download

On an enrolled Linux SQLite controller, set
`PABU_ARCHIVE_ALLOW_ENCRYPTED_EXPORT=1` and configure an explicit
`PABU_ARCHIVE_RETENTION_SCOPE`. Keep this off on publicly exposed
controllers; use it only over private HTTPS or trusted localhost. In
**Backups**, choose **Download encrypted copy** on a sealed archive in
the current enrollment. The controller supplies only the encrypted
`.age` file, not stage contents or the recovery identity. Changed, missing,
quarantined, and other-enrollment files are refused. The controller and
browser verify the encrypted bytes against the recorded SHA-256 before
starting a browser download; this is not a restore test.

Download one file at a time. Each copy can use up to 72 MiB of temporary
server memory plus browser memory. Keep the receipt or trusted digest
and the independently stored age recovery identity off the controller.
Test recovery in an empty, isolated destination before relying on the copy.

### Review a quarantined copy

Backups offers **Review quarantined copy** for a file moved by the
retention workflow. The controller checks the exact encrypted bytes in
quarantine and uses its recorded move time, not file modification time.
A copy moved before the ledger was introduced, or moved without a
confirmed record, is held rather than assigned an age. The 24-hour
waiting period is a minimum, not an instruction to remove anything.

An older review also checks protection, ongoing recovery challenges,
the latest trusted recovery rehearsal for a newer keeper, and the current
encrypted files that must be kept. A failed check leaves the archive
held. Review is read-only, no deletion action is available, and
**Return to vault** still works without overwriting another file.

### Second copy after a scheduled backup

When the schedule and archive retention scope are configured, an administrator
can mount a separate private vault for encrypted copies at a different location.
Provision the mount independently, with a directory mode of 0700 and an
operator-controlled parent. The filesystem must support hard-link creation and
file and directory sync. For actual off-host protection, the mount must be
backed by another machine or service; a second path on the same disk is not
off-host protection.

Generate a distinct, random 64-character lowercase hexadecimal marker. On the
mounted filesystem, create a regular 0600 file named `.pabu-replica-id` with the
marker followed by one newline. Reserve this directory for this controller. Do
not put the marker on an underlying unmounted directory, where it would defeat
the mount check. Set both `PABU_ARCHIVE_SECONDARY_DIRECTORY` (the mounted path
inside the controller) and `PABU_ARCHIVE_SECONDARY_MARKER` (the exact marker).
No destination is accepted through the browser.

After sealing a scheduled backup, the controller copies only encrypted bytes,
verifies their recorded SHA-256, and publishes without replacing an existing
file. An unavailable store or interrupted copy does not downgrade the primary
backup or replay the schedule. Backups shows the recorded result, not live
mount health or a restore test. Verify the secondary copy independently with
the recovery identity. If automatic quarantine is also enabled, it waits for
the new secondary copy to be confirmed. Secondary vault files are never pruned
by the controller. Manually inspect a failed or interrupted copy before cleaning
up any leftover encrypted temporary file.
