# Pangolin Backup & Move vocabulary

- **Stack**: one existing Pangolin Compose project and its enrolled persistent data, dependencies, and configuration.
- **Source**: the host currently authoritative for the stack's writable data.
- **Destination**: the host that will receive the stack.
- **Controller**: the private operator interface and job coordinator, outside both migration hosts.
- **Snapshot**: a consistent, point-in-time copy of the enrolled data. It is not yet an off-host backup.
- **Backup**: an encrypted, verifiable snapshot with its manifest and enough metadata to restore the same stack version.
- **Rehearsal**: a restore to an isolated destination that does not become authoritative or accept production writes.
- **Cutover**: the approved transition of active service to the destination, including DNS if necessary.
- **Recovery**: returning service safely to one host after a failure. If the destination has accepted writes, recovery starts by reconciling data rather than switching DNS blindly.
