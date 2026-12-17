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
