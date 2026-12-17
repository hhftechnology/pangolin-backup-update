# Pangolin Backup & Move

The controller is Go 1.27 with a static React/TypeScript/Vite 8 UI using Nathan Sanders' pinned YADS/Base UI components. It is deployed outside the two migration hosts. The first supported target is the same-hostname move of an enrolled SQLite Pangolin Compose stack, with local SQLite CrowdSec if present.

## Host boundary

The controller must never mount a Docker socket, run with host capabilities, or accept ambient root SSH. Keep one dedicated identity and a pinned SSH host key per enrolled host. A host administrator installs the helper out of band. The helper owns the allowlisted Compose specification and never evaluates controller-supplied shell or Compose. A stock destination can be deployed after enrollment: install or validate supported prerequisites, render from a pinned local template, restore at source versions, start the isolated stack, then check readiness. Custom volumes, external databases or LAPI, unknown secret references, or an occupied destination must stop planning, not cause a best-effort restore.

## Migration invariants

1. Inspect the enrolled project and target ports/capacity without changes.
2. Snapshot application and CrowdSec state consistently. Never archive a live SQLite file as if it were a consistent snapshot.
3. Encrypt before transfer, verify the archive, and rehearse against a separate stack. Recovery material belongs outside the controller database.
4. Verify TLS, a real Newt reconnect, application identity and routes, DB state, and CrowdSec LAPI/bouncer behavior. State which gates were not applicable.
5. Bind any cutover approval to the exact plan and archive with a bounded lifetime; make it single-use in the persisted job transaction. Re-check live preconditions.
6. Freeze source writes for final capture. Do not allow the source and destination to accept writes in parallel.
7. Rewrite only explicitly enrolled DNS records. Preserve TTL and proxy mode; validate authoritative provider, exact pre-change state, provider readback, public resolution, and origin reachability. Keep rollback values. A failure after potentially accepting writes requires data reconciliation.
8. Leave source data untouched after a successful cutover. Upgrades are independent and run only after a fresh verified backup.

## Release contract

Keep this public repository. Work on dev, use PR to review changes to main. Build and test the exact commit before promotion. The first intentional stable version is v1.0.0; only a verified main commit may receive stable/latest tags. Dev artifacts must not use a stable tag. Bind the immutable Git tag, OCI digest and release notes to the tested commit, and refuse a remote-tag conflict. No stable or dev image should publish from this incomplete foundation.

## Current scope

The development branch is a rewrite in progress. It does not yet migrate a live stack, write DNS, or perform an upgrade. Do not use a development image to replace the legacy scripts on a live host.
