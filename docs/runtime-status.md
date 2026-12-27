# Runtime and recovery verification

A passing test, a command you can run, and a complete deployed workflow are different. Do not use this preview for a real migration yet.

| Component | Runtime path | Verification and limits |
| --- | --- | --- |
| Dashboard, settings and activity | Authenticated controller | Chromium and a real Go/SQLite controller. Verified exact Origin, rejected stale saves, and retained settings after restart. |
| VPS and domain inventory | Authenticated controller | Real controller and persistent SQLite. SSH client, resolver and provider adapters have separate tests; this is not evidence that the configured real host or provider can be reached. |
| Rehearsal | Authenticated draft only | Existing A record and explicit destination IPv4, same hostname and URL; optional read-only lookup. Browser fixture verifies no automatic lookup, unchanged AAAA warnings and persistence. Draft cannot write DNS or move traffic. |
| Staged encrypted archive | Opt-in controller and operator CLI | Real controller sealed an isolated staged fixture, rejected duplicate attempts, and retained status after restart. A separate CLI process verified and restored the bytes. Optional Linux mode captures only the running Pangolin SQLite database from a configured read-only mount. Optional bundle mode also includes administrator-prepared Compose and recovery files, not live capture of other services. The optional daily or selected-weekdays scheduler runs only enrolled SQLite or prepared-bundle capture; interrupted attempts are never replayed. No automatic deployment, retention or unattended full-stack recovery. |
| Consistent SQLite snapshot | Linux operator CLI | Separate running SQLite WAL writer stayed intact; snapshot recovered committed data and excluded uncommitted changes. This does not capture the whole Pangolin stack. |
| Same-hostname TLS and data marker | Operator CLI | Real Traefik 3.8.2 was stopped and recreated on a new loopback port from an encrypted fixture. Verified unchanged hostname, trusted certificate, and exact restored marker. Untrusted TLS, wrong names and an occupied restore directory were rejected. The upstream app in this fixture was not Pangolin. |
| Standalone Pangolin cold restore | Dev integration test with real Pangolin 1.28.3 and Traefik 3.8.2 | A fresh process authenticated the pre-backup admin over the unchanged fixture hostname and trusted HTTPS after encrypted SQLite, config and TLS recovery. [Exact dev CI](https://github.com/hhftechnology/pangolin-backup-update/actions/runs/50049981053) ran on internal Docker networks with no published ports. The test did not start Gerbil, Newt or CrowdSec. |
| Isolated Pangolin boot proof | Linux amd64 operator CLI, pinned Pangolin 1.28.3 image | [Exact dev CI](https://github.com/hhftechnology/pangolin-backup-update/actions/runs/50085369492) started the verified database in a no-network disposable container and checked healthy, setup complete and the preexisting fixture account. It did not execute restored Compose or prove production launch. |
| Pangolin, Gerbil and Newt cold reconnect | Verified in the isolated dev fixture | [Exact dev CI](https://github.com/hhftechnology/pangolin-backup-update/actions/runs/50058050465) restored the Gerbil key and existing Newt site on a fresh private network, then verified the unchanged trusted HTTPS hostname and original route. No Newt re-enrollment took place. |
| CrowdSec Local API recovery | Verified in the isolated dev fixture | [Exact dev CI](https://github.com/hhftechnology/pangolin-backup-update/actions/runs/50063352874) recovered SQLite and accepted the original bouncer key, rejected a wrong key, and returned the pre-backup decision plus a new one. |
| CrowdSec HTTP enforcement after recovery | Verified in the isolated dev fixture | [Exact dev CI](https://github.com/hhftechnology/pangolin-backup-update/actions/runs/50064575187) exercised the pinned Traefik bouncer on a trusted HTTPS route through restored Gerbil and Newt. The archived deny was enforced, an unlisted client reached the origin, and a fresh decision changed the result without blocking another unlisted client. |
| Phone recovery | Controller UI at phone width verified | Real Chromium interaction and persistence were tested. Recovery from an independent physical phone while the Pangolin gateway is down has not been tested. |
| Cutover and recovery | [Managed move](managed-operations.md#live-migration) with separate confirmation | The worker can stop the source and edit existing Cloudflare DNS-only A targets after a current recovery review and destination checks. A partial change needs manual reconciliation. Public two-host acceptance is outstanding. |
| Managed Pangolin update | [Managed operations](managed-operations.md) | A failed candidate start triggers a supervised recovery hold. Confirm shutdown before restoring the previous data and image. The isolated rollback fixture below uses a different path. |
| Updates | Read-only Overview card, `#updates`, and operator CLI | Enter the installed Pangolin version or run `pangolin-backup check-upstream --installed X.Y.Z`. Both compare with Pangolin's official stable release on GitHub. The UI distinguishes fresh, stale, unknown and failed results. An opt-in controller worker can compare the administrator-enrolled version once per 24 hours and retain its result across restart. It does not detect installed versions, check compatibility, or install anything. |
| Controller health & audit | `/healthz`, `GET /api/v1/health`, and `#activity` | `/healthz` reports liveness (`503` during shutdown drain); `/api/v1/health` feeds the Overview **Recovery readiness** card (recent sealed and signed rehearsal records only when the primary vault file is present, schedule staleness, private vault reachability, a profile-matched rescue worker heartbeat, and webhook retry queue. The readiness view does not rehash files or prove vault writability); Activity records redacted entries with action filtering and cursor pagination, and external webhooks support HMAC-SHA256 signing and outbox retry backoff. |

The supported production entry points are the controller binary and the restricted Linux SSH preflight helper. Run the checks in CI and [the isolated recovery matrix](recovery-acceptance.md); a passing controller image is not evidence that the multi-service recovery is ready.


## Exact local container image inventory

On Linux, create a private JSON manifest containing only the exact container
names you want to inspect (one through twelve). Hexadecimal ID-like strings,
prefixes, wildcards, and duplicate names are not enrollment options.

```json
{"containers":["pangolin","pangolin-gerbil","pangolin-traefik"]}
```

```sh
chmod 600 inventory.json
pangolin-backup service-inventory --local-docker --manifest inventory.json
```

This operator CLI uses only the local `/var/run/docker.sock` and the system
Docker CLI, ignoring Docker contexts and remote environment settings. Use it
only from an already trusted operator host. Do not mount a Docker socket into
the controller to run this command. No container is started, stopped, modified,
or scanned outside the enrollment. The command never pulls or queries a
registry. It returns each exact container's observed state, its configured
image reference if recognized, and the full local container and image IDs. Tags may be mutable; an image ID is not proof of a running binary's
version nor a registry digest. Stopped containers remain labeled as such.
Failed, missing, or mismatched observations are reported as unavailable.
Output excludes raw Docker output, environment, and unrelated containers.

### Preview selected image changes without applying them

Save private `service-inventory` output and supply a separate private JSON file with an explicit `targets` array. Each target has `container`, `expectedImageId` (the reviewed immutable local image ID), and `targetImage` (stable tag **and** manifest digest from an approved repository):

```sh
pangolin-backup plan-update --inventory observed-services.json --targets update-targets.json
```

In the authenticated Overview, open **Pangolin releases**, choose the same two JSON files under **Selective update dry run**, then click **Preview changes**. The controller compares the selected data in memory after that click; it does not save the files or provide an apply action.

The command does not touch Docker or contact a registry. It holds stopped, missing, unknown or changed source observations and cross-repository substitutions. It prints only selected services. A proposal is not approval and does not prove that a new version works with the source or its companions. Before any applied update, re-observe the live image IDs, verify exact version compatibility, and rehearse recovery and rollback from a verified backup of the same stack. This version cannot apply a plan.

A complete dry run with at least one proposed change reports a versioned
`planSha256` fingerprint in CLI/API output and under **Plan fingerprint** in Overview. It identifies the selected
container instances, their current image references and IDs, and the pinned
targets. Reordering the selection does not change it. Recreating a container
under the same name does change it. Older inventories without full container
IDs can still be previewed but cannot produce a fingerprint. A fingerprint is
not an approval, an authenticated inventory, or a recovery proof.

From the same trusted Linux operator host, compare the reviewed fingerprint
with a fresh Docker observation before proceeding:

```sh
pangolin-backup recheck-update --local-docker --manifest inventory.json \
  --targets update-targets.json --reviewed-sha256 "$REVIEWED_PLAN_SHA256"
```

A mismatch returns an error with no successful preview. It requires a new
review after container recreation, source-image drift, or a changed target.
A match applies only to the instant of observation. It does not lock Docker
state, verify recovery, grant approval, or start an update.

Add `--require-local-targets` to also require each changed image to be present
on the local Docker engine at the reviewed official registry digest. The check
reports the local image ID without pulling anything and rechecks the exact
source container after reading image metadata. An absent target or source
drift fails. This check does not test platform compatibility, reserve images,
or authorize live application.

### Check for a missed scheduled backup

Backups can show that no attempt was recorded for the most recent closed
slot under a cadence saved in the app. The controller does not infer missed
slots before the last cadence change or resume, or from an environment-only
schedule with no recorded start. A slot can still start during its grace
window. Nothing backfills a missed slot, and no external notice is sent.

### Dry-run offline Quick Rescue

Under Backups, open **Plan offline Quick Rescue** on an enrolled, sealed recovery
bundle. The command is tied to that bundle’s filename and fingerprint. The optional
JSON check stays in the browser; a match is not signed recovery evidence. The
controller never receives your recovery identity.

On your trusted Linux recovery machine, use the selected bundle's encrypted-file
SHA-256 from Backups and your offline recovery identity:

```sh
pangolin-backup archive prepare-rescue --dry-run --archive ./backup.age \
  --expected-sha256 "$BACKUP_SHA256" --identity-file ./recovery.identity \
  --destination /private/rescue/restored
```

The command verifies the exact encrypted bundle, the required Compose and config file entries,
and Pangolin
SQLite integrity. It checks that the destination is absent under a private parent
without creating anything in that parent. It returns the encrypted fingerprint and
verified file count and bytes, not file names or contents. An occupied or invalid
destination, wrong key or digest, or invalid bundle fails without a success report.

The check uses private plaintext scratch under `TMPDIR` (or the system default)
and removes it on ordinary exit. Use an encrypted or memory-backed scratch location
and inspect it if the process is forcibly interrupted. The result does not reserve
the destination, test free space there, or prove that services will start. A separate
run without `--dry-run` rechecks and prepares the destination; it does not start services.
Use `--json` for that separate run to emit a local preparation report after
success. Backups can compare it with the same encrypted fingerprint without
uploading it. A dry-run report cannot be used as a preparation report, and
neither unsigned report changes recovery evidence or approves cutover.

### Rehearse a Pangolin SQLite update on an isolated Docker host

The one supported pair is the pinned community SQLite 1.28.2 → 1.28.3
images used by the recovery tests. Make both exact images available locally,
and use a disposable Linux amd64 Docker host as a non-root operator.
Use the independently recorded ciphertext SHA-256 and the SHA-256 of an
existing account ID, not values derived from a candidate after it boots.

Enroll only the exact running source container in a private manifest
(`{"containers":["pangolin"]}`, mode 0600). In a trusted private parent directory,
choose a new review directory for each rehearsal:

```sh
review_args=(rehearse-sqlite-update --isolated-local-docker
  --source-version 1.28.2 --target-version 1.28.3
  --manifest ./inventory.json --review-dir ./sqlite-review-001
  --archive ./pre-upgrade.age
  --expected-sha256 "$BACKUP_SHA256" --account-sha256 "$ACCOUNT_ID_SHA256")
pangolin-backup "${review_args[@]}" --preview
# After reviewing the container ID, both pinned images, the archive and the account:
pangolin-backup "${review_args[@]}" --approve "$REVIEW_SHA256" --identity-file ./recovery.identity
```

Preview reads local Docker metadata and checks the encrypted backup fingerprint;
it does not start containers or read the decryption key. The fingerprint expires
after 15 minutes and cannot be reused. Execution rechecks the source container,
local images and backup, then consumes approval before booting copies. A failed
execution requires a new review directory. Keep the journal private and intact;
a rehearsal approval is not a live-update approval.

The command boots the source, then the candidate against the same working copy of the
verified SQLite backup. Rollback boots the original image against untouched pre-update bytes
without candidate sidecars. Each temporary container uses generated config
and no network. It checks application readiness and the existing account
before and after boot, then removes the isolated container. It does not run
archived Compose, install or roll back the live stack, prove HTTPS login or
companion services, or grant permission to change the live stack.

After an admitted run, the private `result.json` records the review
fingerprint, timestamps, outcome, and individual boot attempts and results. The CLI emits
the same record but still exits nonzero on failure. A failed candidate with
`rollbackBoot: true` proves only the isolated rollback check. A consumed
approval with no readable result (for example, after interruption) is an
unknown outcome, not success. Inspect the disposable runner before starting
a new review; the previous approval cannot be replayed.

When automatic Pangolin release checks are enrolled, Activity records a
redacted notice when a newer stable release is first found or the checker
becomes unavailable. Unchanged checks do not create a new notice every day.
Open Overview for the comparison, which is based on the administrator’s
enrolled version. These notices do not install or approve an update.

### Discover versions across enrolled local services

On the Docker host, run `pangolin-backup discover-updates --local-docker
--manifest services.json` with the same private exact-container manifest
used by `service-inventory`. This automatically reads configured image tags
and local image IDs for enrolled Pangolin, Gerbil, Newt, Traefik, and
CrowdSec containers, then consults their fixed official release endpoints.
Custom repositories, moving tags, stopped containers and unavailable
upstreams are shown as such rather than guessed. Each official endpoint is
queried at most once per run. The configured tag is not proof of the binary’s
running version or compatibility. This command never pulls or applies an
image, and does not mount the Docker socket into the controller.


### Optional outbound Activity webhook

External delivery is off by default. To authorize future backup and release
notices to an approved receiver, set `PABU_NOTIFICATION_HTTPS_URL` (an exact
HTTPS hostname/path on port 443) or `PABU_NOTIFICATION_HTTPS_URL_FILE`.
Use a pinned public IPv4 or IPv6 address with `PABU_NOTIFICATION_PINNED_IP`
(preferred), or explicitly enable `PABU_NOTIFICATION_ALLOW_DNS=1` to validate
resolved addresses at delivery time. Reserve this path for this controller;
the receiver must have a certificate for the configured hostname.

Notification delivery requires direct HTTPS. If a receiver is configured,
setting `PABU_EGRESS_PROXY` stops controller startup instead of silently
routing outside the receiver rules. Ambient HTTP(S) proxy variables are not
used for webhook delivery. Credentials in URLs, query strings, redirects, and
private destination addresses are not supported. Optional receiver and signing
secret files must be regular, non-symlink files with mode 0600 or 0400, held in
a directory the operator controls. No historical notices or test messages are
sent at enrollment.

Delivery is best effort, at most one durably reserved attempt per notice, up to
one per minute. An interrupted or uncertain attempt is deliberately not
retried; check the controller log and Activity history. A backlog can age out
of bounded Activity history. A new receiver or re-enrollment after disable
starts at the then-current Activity tail. Use one controller per state database.

#### What a notice says

Every notice carries the event code (`action`) and its time (`at`). Nothing
is copied from the audit subject except allowlisted codes: a failed backup's
reason (such as `size_limit`), and for `pangolin_upgrade_finished` and
`migration_finished` the final state as an outcome (such as `rolled_back` or
`check-writers`) with a result of `succeeded`, `failed`, `rolled_back` or
`unknown`, so "finished" is never read as success. Where each field sits
depends on the preset, so build a receiver for the preset it is sent:

| Field | standard | slack / discord | ntfy | healthchecks |
| --- | --- | --- | --- | --- |
| Event code and time | `action`, `at` | `event.action`, `event.at` | `action`, `at` | `action` (also `status`), `at` |
| Fixed title | `details.title` | `details.title` | in `message` (`title` is always `Pangolin Backup`) | not sent |
| Next step | `details.nextStep` | `details.nextStep` | in `message`, unless there is nothing to do | not sent |
| Failed backup's reason | `subject` | `event.subject` | `reason` | `reason` |
| Result and outcome | `details.result`, `details.outcome` | `details.result`, `details.outcome` | `result`, `outcome` | `result`, `outcome` |
| One-line summary | not sent | `text` (Slack) or `content` (Discord) | `message` | not sent |

Fields that do not apply to an event are left out. The exact payload of every
preset and event is kept in
`internal/notices/testdata/notifications.golden.json`.

#### Notification setup drafts

The private controller Settings can save a draft for a direct HTTPS receiver
with its pinned public IP and a write-only signing secret. Saving a draft
does not enable delivery or send a test. An existing environment-managed
receiver remains locked. The browser only gets the draft revision, preset,
address family and presence of a signing secret; editing requires entering
the receiver URL, IP and signing secret again.

On Linux, the controller saves the draft using authenticated encryption in
its local mode-0700 state directory. The mode-0600 key is created on first save.
The key and encrypted draft are separate files alongside, not inside,
SQLite. A missing or wrong key prevents reading or replacing the saved
draft; preserve both files for recovery and protect access to the entire
directory. Encryption does not protect against a reader who can also read
the key. Use local durable storage with working file locks. This draft flow
does not yet provide activation or removal.

### Show enrolled services in Overview

Enable host observations separately from the manual and Pangolin-only
release check. On the Docker host, create a dedicated private directory
(mode 0700) and enroll only the exact container names you want checked.
Run the collector from one scheduled host job, for example hourly:

```sh
pangolin-backup discover-updates --local-docker --manifest /path/to/inventory.json \
  --snapshot-output /path/to/release-observations/services.json
```

The collector atomically replaces a mode-0600 observation file. If the
controller is containerized, mount only the snapshot directory read-only,
not the Docker socket and not the individual file. Run the collector and
controller as the same numeric owner so the controller can read it. Set
`PABU_UPDATE_SNAPSHOT` to the absolute filename as seen by the controller.
This is optional and off by default. Use a trusted dedicated directory
with no unrelated files; do not expose it as a download.

Overview shows explicitly when there has been no observation, the file is
unavailable, or the previous observation is at least two hours old. It
doesn't show expired comparisons. Configured tags can differ from the
version the program is actually running. The feed cannot apply updates.

For an interactive selective dry run, choose the local inventory report in
Overview and click **Select services instead**. Choose only the services to
review and enter the exact target tag and SHA-256 digest from each observed
repository. Held services cannot be selected. The browser sends only the
selected observations and targets when you click **Preview changes**.
The existing two-file workflow still works. Neither mode validates
cross-service compatibility or authorizes an update; recheck live identity
and verify recovery separately.

Before creating an archive in Backups, use the **Review** button. The
controller reads only the enrolled source, stage metadata, archive attempt,
and target filename. A live SQLite review reads its header and checks the
sidecar paths without creating a SQLite connection or snapshot. For staged
files the counts and bytes are measured from metadata; they exclude the live
database copy and encryption overhead. The review does not prove free space,
write access, consistency, or recovery. A blocked review does not reserve an
attempt. Use a separate encrypted-copy check and an isolated restore
rehearsal to verify a created backup.

### See external notification delivery status

Activity shows the latest outcome for the currently enrolled external
receiver: off, no attempted deliveries, unconfirmed, or acknowledged.
When the underlying event remains in Activity, the UI shows its type and
recorded time. That is the event time, not the send or receipt time.
Acknowledgment means the configured HTTPS receiver replied successfully;
it does not prove downstream delivery. An unconfirmed attempt is not
automatically replayed. Viewing this status never contacts the receiver,
and no destination address, token, or configuration is shown.

Add `--verify-image-pins` to an explicit host-side `discover-updates` run
to compare a stable `tag@sha256:…` against local Docker metadata for the
enrolled container's immutable image ID. Use the same or newer controller
when publishing these extra fields in a snapshot. A matched pin identifies
an exact digest observed locally for the same official repository. A
plain tag, unavailable metadata, or a changed container is not a matched
pin. The collector makes no image pulls, does not run a command inside
the service, and does not certify the running binary or approve updates.

### Stage an approved recovery copy on an enrolled Linux workstation

`stage-enrolled-rescue` is an operator command, not a managed-host deployment.
Give the workstation three existing, separate 0700 directories for ciphertext,
new restore copies and job journals. Keep the 0600 recovery identity and the
0600 enrollment on that workstation, off the controller. For example:

```json
{
  "destinationId": "rescue-workstation",
  "profile": "without-crowdsec",
  "vault": "/private/recovery/vault",
  "restoreRoot": "/private/recovery/copies",
  "journalRoot": "/private/recovery/jobs",
  "identityFile": "/private/recovery/recovery.identity"
}
```

The profile records intent (`with-crowdsec` or `without-crowdsec`). Staging
validates the bundle and Pangolin SQLite; it does not verify CrowdSec,
execute archived Compose, start services or touch DNS.

```sh
pangolin-backup stage-enrolled-rescue --enrollment ./enrollment.json \
  --job recovery-001 --backup my-backup --sha256 "$BACKUP_SHA256" --preview
pangolin-backup stage-enrolled-rescue --enrollment ./enrollment.json \
  --job recovery-001 --backup my-backup --sha256 "$BACKUP_SHA256" --approve "$REVIEW_SHA256"
pangolin-backup stage-enrolled-rescue --enrollment ./enrollment.json \
  --job recovery-001 --backup my-backup --sha256 "$BACKUP_SHA256" --status --approve "$REVIEW_SHA256"
```

`my-backup.age` must already be in the enrolled vault and inaccessible to
other users. The preview reads only ciphertext (up to 512 MiB) and checks
that the job and destination do not exist; it does not read the recovery key
or reserve anything. Approval binds the exact job, copy, destination and
local enrollment, but is not a remote authentication credential. Run it only
from the trusted workstation. Changes to the reviewed inputs require a new
review. Preparation caps plaintext at 128 MiB and 1,000 manifest entries.
On success, the job-named directory under the restore root contains the
verified standalone SQLite bundle. The separate private journal records
the completed result; a missing or unconfirmed result is not evidence of
success. An admitted job ID is never replayed. Leave its journal intact
and inspect the destination after interruption before reviewing a new job.

### Connect Backups to the local staging worker

On the Linux recovery workstation, create a dedicated, empty 0700 mailbox
directory, separate from the vault, restore root and journal. Run one worker:

```sh
pangolin-backup serve-enrolled-rescue --enrollment ./enrollment.json \
  --mailbox /private/recovery/mailbox
```

Set `PABU_ARCHIVE_RESCUE_MAILBOX` to that directory as seen by the controller.
It is off by default and requires a scoped Pangolin recovery bundle. Share
only this private mailbox with the worker's numeric UID. Do not share its
identity, enrollment file, restore root or job journal with the controller.
Access to the mailbox is authority to request restricted staging. It is
not a general-purpose upload directory. The worker exposes no network
listener and rejects requests older than its current process. It checks
that its intended profile matches the current controller enrollment.

For a sealed backup in the current vault, open **Stage a recovery copy** in
Backups. Review the worker destination, then explicitly approve. The
worker checks the encrypted fingerprint and writes only a new private copy.
Reloading the same tab preserves the job reference for **Check staging
status**; the private result survives a worker restart. After losing a
response, check that job rather than resubmitting approval. This stages
files only, not a running service, signed evidence or DNS cutover. The
worker removes expired temporary mailbox tickets after 15 minutes; that
does not modify the vault, restored files or job journal.

### Recheck an approved staged copy before service rehearsal

On the trusted recovery workstation, run:

```sh
pangolin-backup verify-enrolled-rescue --enrollment ./enrollment.json \
  --job recovery-001 --backup my-backup --sha256 "$BACKUP_SHA256" --review "$REVIEW_SHA256"
```

This read-only check requires the exact job's prepared journal entry. It
verifies the encrypted bundle again and compares the prepared tree: paths,
private file modes, sizes and checksums. Missing, added or changed files
hold the job. It reports only job and fingerprint metadata; it verifies no
running service.

For a separate service rehearsal on a disposable Linux amd64 Docker host,
add `--stage-enrollment ./enrollment.json --stage-job recovery-001
--stage-backup my-backup --stage-review "$REVIEW_SHA256"` to the usual
`rehearse-https-rescue --isolated-local-docker` invocation, including the
original relay and isolated Newt inputs. This rejects a changed prepared
tree before contacting Docker, requires the planned CrowdSec profile,
and boots an independent verified extraction, not the mutable stage or
the archived Compose file. The run reports the matched job and isolated
service checks. Without a job-specific challenge and the enrolled
verification key, it is unsigned and cannot be submitted as recovery
evidence. Do not mount Docker into the controller or the staging worker.

To record signed service checks for an exact job in Backups, enable the
verification key as described in [recovery acceptance](recovery-acceptance.md).
After the worker confirms preparation, expand **Verify isolated services
for this job** and download the short-lived challenge. Supply it and the
separate workstation signer with `--receipt-challenge-file` and
`--receipt-signing-key-file` on the same staged-job rehearsal command.
The job-specific signature binds the existing backup, profile, job and
review fingerprint. Upload only the signed report for that job. A generic
receipt remains valid for the generic backup workflow, but it cannot
satisfy a job-specific challenge. Neither an isolated receipt nor a staged
copy confirms live-deployment health or permits DNS cutover.


### Rehearsal host preflight

The saved Rehearsal draft can request paired read-only SSH observations from the
enrolled source and destination. The request selects only a draft revision, not
addresses or commands. Both pinned identities must be reached, the Compose
project must still match, and a stale draft or change during the checks prevents
a paired result. No partial report is returned after a failure. The browser
expires observations after five minutes. Free space and occupied ports are
observations only: listener ownership, restored application and route parity,
DNS readiness, and cutover authorization still require separate checks.

A draft can also retain one explicitly selected signed, isolated recovery
reference per revision. The controller checks the exact staging job, review,
receipt and encrypted copy in the current vault before binding it. A new
revision does not inherit that reference. This is historical evidence, not
a retention hold, source identity, VPS verification or authorization.


### Review the migration gate

`GET /api/v1/rehearsal-draft/migration-gate/{revision}` runs an authenticated,
read-only review of the saved revision. The review fingerprint binds the exact
current inventory, Compose project, and any isolated receipt rechecked against
the primary encrypted copy. A changed revision is rejected, and missing,
changed, stale, or quarantined backup evidence does not qualify. Only one vault
operation at a time can be checked; no files are changed. This review is not
a destination service verification, authoritative DNS check, or a cutover
approval. It never applies changes to a destination or to DNS.
