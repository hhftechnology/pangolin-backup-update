# Backup, restore, and VPS move acceptance

A captured archive, a ready staged destination, and an approved cutover are different states. None implies the next. The UI should show the last completed check, the blocking reason, and the next safe action. Never substitute editable checklist ticks or a healthy container for verification.

## Dashboard placement

Use the Google AI Studio demo as a placement reference, not a second component system. In YADS, put the next safe action just below the heading as the only visually primary action, with secondary links alongside. Follow with a full-width setup panel, a compact header action, and two columns of setup items with trailing row actions; stack at phone widths. Any summary tiles beneath must report persisted evidence with an unavailable or never-checked state. Keep detailed issues actionable and the audit link in the activity panel header.

## Isolated rehearsal matrix

| Case | Evidence required | Expected failure behavior |
| --- | --- | --- |
| New destination | Pinned source and destination SSH identities; distinct machines; expected project and storage paths; enough capacity | Unknown or occupied destination blocks without touching its state |
| Backup and transfer | Selected component and volume manifest; integrity verification; approved encryption; fresh destination created without overwriting fixtures | Wrong recovery key, incomplete data, or failed integrity leaves the destination isolated |
| Cold recreation | Recreate the staged Compose project; restore an application data marker; direct destination request with the intended hostname and SNI returns a trusted certificate; live Newt-backed route returns the expected response | Missing/wrong certificate, first-run setup, or a healthy-looking dashboard with a broken Newt route blocks readiness |
| CrowdSec protection | Credential accepted; poll fresh; test decision denies its fixture request; unlisted fixture is allowed | Missing/stale protection blocks readiness. Explain when fail-closed enforcement can also deny otherwise allowed traffic |
| Domain authority | Snapshot all approved names and address families; prove expected current authority and records; distinguish proxied, manual, and unsupported mappings | Missing, conflicting or stale evidence blocks cutover; do not change DNS to heal the preflight |
| Cutover and rollback | Separate approval of exact plan revision; prove one writer; verify routes and restored state after cutover; rollback tested against fixture only | Stale approval or authority drift blocks before writes; failed verification enters an explicit recovery state |
| Phone access | Repeat the workflow over the approved private controller origin at phone width; verify focus, readable controls, status updates and restart persistence | No public controller exposure, secret in UI, or fake success while disconnected |

Run destructive or networking scenarios only on an isolated, authorized fixture. Report which rows used actual services and which ones used test doubles.

## Current implementation boundary

The authenticated **Rehearsal** page saves a single controller-side draft with an explicit revision, source/destination, and selected source A record IDs with any sibling AAAA records flagged. Saving only writes the controller SQLite database. Another operator tab cannot overwrite a newer revision without reloading. Selected host changes and related DNS inventory changes mark the saved snapshot stale. The separately supplied public destination IPv4 is only a candidate until confirmed directly against the staged service. No route, DNS record, or backup is changed. Keep a controller-state backup before upgrading; older binaries may not support the current controller schema.

## DNS scope for this release

- The migration draft only proposes replacing the IPv4 target of a selected, existing **A** record. It cannot create, delete, rename, or change its type. The default Pangolin URLs and all hostnames stay as-is. Domain migration is a future feature, not a switch in this release.
- Supply the destination’s public service IPv4 separately from its SSH address. AAAA records are never edited. If one exists at a selected owner, it is flagged: IPv6 clients can continue to reach the old host.
- Checking the current public A response is optional and read-only. A recursive answer is not evidence of authoritative delegation, successful cutover, or origin reachability. For a proxied Cloudflare record, do not infer the origin IP from public DNS.
- Porkbun and other non-Cloudflare providers remain check-only. The separate [managed migration](managed-operations.md#live-migration) can patch the target of an existing Cloudflare DNS-only A record after explicit confirmation. It requires a current signed rehearsal, verified vault bytes, exact route markers, Newt connectivity and applicable CrowdSec checks. A saved draft or isolated receipt alone never changes traffic. Public migration acceptance still requires both profiles on disposable hosts.

## Check the unchanged hostname against the staged IPv4

The local `verify-staged-https` command compares one known, read-only marker with the bytes expected from the restored data. Record the digest independently **before** the restore; never generate the expected digest from the response being tested. Use the same hostname as the selected existing A record and supply only the isolated destination IP and port.

```sh
pangolin-backup verify-staged-https \
  --hostname pangolin.fixture.test \
  --address 192.0.2.10:443 \
  --path /rehearsal-marker \
  --sha256 "$EXPECTED_MARKER_SHA256" \
  --ca-file ./fixture-ca.pem
```

The specified address is dialed directly while keeping the HTTP Host and TLS server name unchanged. A CA file is optional and replaces system roots for that check; use an independently trusted fixture CA. The command refuses redirects, mismatched certificates, and missing, unexpected or oversized markers. It does not consult or edit DNS, supply credentials, or enable cutover. A matching marker alone is not proof of Pangolin login, Newt routing, CrowdSec enforcement or readiness.

## Selective update and rollback fixture

The dev cold-restore check also rehearses the pinned Pangolin SQLite
1.28.2 → 1.28.3 change on an internal Docker network. The fixture saves and
verifies an encrypted pre-upgrade archive, checks the reviewed image proposal
against live container identities, then recreates only Pangolin on a restored
copy. It checks the original HTTPS login and that the pre-upgrade plan no
longer matches. The fixture changes the candidate's password, then restores a
fresh copy of the pre-upgrade archive and verifies the original login with the
pinned 1.28.2 image. Traefik's container ID must remain the same throughout.

This is an acceptance test, not an update or rollback action exposed by the
controller. It does not execute archived Compose, certify other version pairs,
change DNS, or touch a user's deployment.

## Prepare a private HTTPS rehearsal

For the pinned Pangolin 1.28.3 SQLite and Traefik 3.8.2 profile, use the
unchanged HTTPS origin, its base domain, the independently recorded DER leaf
certificate and ciphertext SHA-256 fingerprints, and a private file containing
the original Pangolin server secret. The encrypted bundle must include
`config/tls/server.pem` (leaf followed by intermediates if needed) and
`config/tls/server.key`. Use the independently trusted CA if the certificate
is not publicly trusted. Do not replace the original server secret: [Pangolin
uses it to encrypt sensitive stored data](https://docs.pangolin.net/self-host/advanced/config-file).

```sh
pangolin-backup prepare-https-rescue --source-version 1.28.3 \
  --archive ./pre-upgrade.age --identity-file ./recovery.identity \
  --server-secret-file ./pangolin-server-secret --expected-sha256 "$BACKUP_SHA256" \
  --origin https://pangolin.example.test --base-domain example.test \
  --leaf-sha256 "$ORIGINAL_LEAF_SHA256" --ca-file ./fixture-ca.pem \
  --destination "$PRIVATE_PARENT/https-rehearsal"
```

Keep the newly generated project private. It contains plaintext recovery
state and keys. It uses an internal Docker network with no published ports or
Docker socket, and an internal TLS listener on port 8443; the original origin
is preserved in application settings. When the origin uses another port,
including the default 443, the isolated edge also listens on that port inside
the internal network only, so clients that dial the origin themselves reach
it unchanged. For a port below 1024 the edge gets the
`net.ipv4.ip_unprivileged_port_start` sysctl for its own network namespace;
it gets no added capability and publishes no host port. The generated project does not reuse
archived Compose, arbitrary runtime settings or scripts. The command itself
only prepares files. Use the project only on a disposable Linux host for
rehearsal, once the two pinned images are loaded. This profile does not launch
Gerbil unless explicitly selected below, and does not launch Newt, CrowdSec, or external integrations. It is not a production
restore or cutover approval.

On a disposable, non-root Linux amd64 Docker and Compose host, use
`rehearse-https-rescue` with the same flags, replacing `--destination`
with `--isolated-local-docker --account-sha256 "$ACCOUNT_ID_SHA256"`.
Record that account ID digest independently before recovery. This command
regenerates and temporarily boots the profile itself, checks pinned HTTPS
health and setup, verifies that the account ID is present before and after
boot, and tears down the generated project. It does not attempt a login,
bring up companions by default, or leave a deployment running. A successful
report is not a cutover approval.


To add the pinned Gerbil 1.6.1 companion to `rehearse-https-rescue`, supply both
`--relay-hostname "$ORIGINAL_RELAY_HOSTNAME"` and
`--relay-public-key "$ORIGINAL_WIREGUARD_PUBLIC_KEY"`. This profile requires
a separate unchanged relay hostname and the default WireGuard port 51820.
The archive needs a root-level `gerbil.key`; the tool derives its public
identity and compares it to the independently recorded key before it stages
anything. The launcher transfers the key into Gerbil’s private in-memory filesystem, not a host mount. Gerbil gets only
`NET_ADMIN` within the isolated network namespace, not a public UDP listener.
The boot command checks the live relay's matching WireGuard identity and
listener in addition to HTTPS readiness. It still does not start or reconnect
a Newt peer, prove tunnel routing, or restore CrowdSec.

The optional `--newt-fixture-file` adds a narrow, offline tunnel proof to
`rehearse-https-rescue`. Use a private mode-0600 JSON file with the existing
isolated site's `id` and `secret`; it never registers a new site or contacts
a real origin. This fixture needs the unchanged HTTPS origin, on the default
port 443, an explicit port such as `:443`, or any other port, the
independently trusted CA, and the verified relay above. Do not change the
origin to `:8443` for the rehearsal; Newt must see the same origin as in
production. The archived
configuration must already contain a raw TCP route from port 18081 to Newt's
private target 172.30.238.4:18080. The fixed private subnet
172.30.238.0/28 must be free on the disposable Docker engine.

The launcher starts a synthetic HTTP origin on that private address,
creates a fresh marker, and confirms it is not directly reachable from
Pangolin before staging the Newt credential in container memory. The
rehearsal passes only if the archived route relays the exact marker and fails
again after Newt stops. It does not connect to the real backend, verify other
routes, or restore CrowdSec.

Add `--crowdsec-fixture-file` to verify the pinned CrowdSec 1.8.3 local
API from a clean SQLite archive. The private JSON takes `bouncerKey`
(the existing credential), `deniedIp` (the known archived IPv4 ban), and
`unlistedIp`. The launcher verifies SQLite integrity, uses only stock
image configuration, disables acquisition and the online API, and copies
the checked database into private container memory. It checks that the
original key returns the archived ban, that the comparison address is
unlisted, and that an invalid key is rejected. It does not import archived
CrowdSec YAML, start a Traefik bouncer, or verify HTTP enforcement.

Add `--crowdsec-bouncer-source` to verify enforcement as well as the local
decision API. Provide the offline source tarball for the existing pinned
[Traefik bouncer commit](https://github.com/maxlerebourg/crowdsec-bouncer-traefik-plugin/tree/b0431e2e530cadd629583288909b462c8a6e9669).
The command checks its exact SHA-256
`159b617a2a7d79d1325a20b2a91b73583c5ed1ba7cc437ea1a92f8d213532fd6`
and rejects other packages or unsafe entries. It never fetches plugin code
or uses any plugin from the recovery archive.

This optional fixture also requires the Newt marker profile. The client
subnet `172.29.237.0/28` must be free: use the archived ban for
`172.29.237.4` and the known unlisted comparison address `172.29.237.5`. The generated
fixture also uses an independent unlisted control at `172.29.237.6`.
A temporary TLS guard must return HTTP 403 to the banned client while
the unlisted client receives the exact Newt marker. Both requests use the
original hostname and checked certificate. The launcher then adds and removes a
short-lived ban for the comparison client in the disposable database and
checks the control still passes. It pauses only the isolated decision API and
checks the guard denies the control after the stream becomes stale. On resume
the control must pass again while the archived ban is still enforced. This
does not test live credential rotation or change the encrypted archive.
This is an isolated enforcement
test, not a restore of custom rules, a production deployment or cutover
approval.

For an offline signed rehearsal receipt, use both `--receipt-challenge-file`
and `--receipt-signing-key-file` with the full isolated profile above. The
verifier key is a private, mode-0600 PKCS#8 PEM Ed25519 key. The challenge JSON
contains `nonce`, `scope`, and `archiveSha256` as lowercase 64-character hex,
and `issuedAt` and `expiresAt` as Unix seconds, with a maximum 20-minute
window. The command checks the exact archive fingerprint and signs only after
all checks and cleanup succeed within the window. This proves the supported
isolated profile, not production health or a successful user login.

To enable the controller API, set `PABU_ARCHIVE_RECOVERY_VERIFIER` to the
trusted verifier's raw 32-byte Ed25519 public key as 64 lowercase hexadecimal
characters. Use an independently generated verifier key; keep its private
key only on the isolated rehearsal workstation. The controller also needs a
scoped stack backup and durable state. It is disabled by default.

1. From the authenticated controller origin, POST `{"ciphertextSHA256":"…"}`
   to `/api/v1/staged-archives/{id}/recovery-challenge` for the selected
   sealed backup. Save that JSON as the challenge file. Only one outstanding
   challenge is allowed per controller for its current enrollment and
   verifier. The challenge expires after 15 minutes. Requesting it again for
   the same backup returns the exact active challenge (HTTP 200) without
   extending expiry. A new challenge returns HTTP 201.
2. Run the full isolated rehearsal using that challenge. Submit only the
   resulting JSON `receipt` object to
   `POST /api/v1/staged-archives/{id}/recovery-receipt` from the authenticated
   controller origin. The controller verifies the signature and vault copy,
   then consumes the exact challenge and records the latest accepted receipt
   in the same transaction. Re-submission is rejected.

In Backups, expand **Recovery evidence** on a sealed backup in the enrolled
scope to download its challenge and submit the signed JSON report. The file
picker also accepts the receipt object on its own. Backup history shows the
latest accepted date for the exact backup and current verifier enrollment. The date is historical, not
a current storage check or authorization for cutover, update, or deletion.

### Compare the exact source and staged route roster

Create a private mode-0600 JSON file with one to eight **explicit** known
read-only markers. Use the expected digest from a separate trusted record,
not from the destination response. Roster entries are exact hostname/path
pairs under the named scope, not DNS wildcards.

```json
{"routes":[{"hostname":"app.development.example.com","path":"/migration-marker","sha256":"REPLACE_WITH_64_LOWERCASE_HEX_DIGITS"}]}
```

```sh
pangolin-backup verify-route-parity --source 192.0.2.10:443 \
  --destination 192.0.2.11:443 --scope-domain development.example.com \
  --roster ./approved-markers.json
```

For an isolated lab only, optionally supply a trusted CA PEM with
`--ca-file`. The command dials only those two literal endpoints using the
unchanged HTTPS hostname and verifies each body independently. It does not
discover routes, send credentials, follow redirects, or edit DNS. It prints
a private JSON report and returns a nonzero exit if a listed marker does
not pass. A successful roster still does not prove you've listed the
entire wildcard, that dashboard login works, or that a cutover is safe.

### Signed evidence for a deployment without CrowdSec

The default receipt enrollment still requires the full CrowdSec lifecycle,
including enforcement and fail-closed behavior. For a deployment that does
not use CrowdSec, an administrator can explicitly set
`PABU_ARCHIVE_RECOVERY_PROFILE=pabu-isolated-https-gerbil-newt-no-crowdsec-v1`
with the existing scoped recovery verifier. Treat that as a different
enrollment: seal a new backup under a new stage ID rather than reusing
old backup history as evidence.

Run the same isolated HTTPS rescue using the enrolled challenge and the
original Gerbil, Newt and account evidence. Omit both CrowdSec flags for
this profile. The runner rejects known CrowdSec archive state instead of
quietly dropping it from the proof. Only the matching controller
enrollment accepts the signed result. The no-CrowdSec result does not
prove enforcement, browser login, public routing, or cutover readiness.

On the controller's **Rehearsal** page, save the draft and use
**Review route parity** to open the CLI JSON report. It stays in the
browser and is cleared when the saved selection changes. The review
compares both IPv4 endpoints, HTTPS port 443, timestamp and scope to the
selected A records. It lists exact names without a sample and always
marks wildcard coverage as unproven. This is a review of operator-supplied
data, not signed recovery evidence, and nothing is sent or changed.

An existing leading-wildcard **A** owner such as
`*.development.example.com` can be recorded alongside exact A owners.
For an enrolled Cloudflare zone the read-only [provider record list](https://developers.cloudflare.com/api/dns/records/methods/list/)
is filtered by that literal owner and record type. Non-Cloudflare wildcard
owners stay manual. Public DNS observations still require concrete
hostnames. An observation of the wildcard record is not a test of each
hostname, and the draft does not create, update or delete any DNS record.
