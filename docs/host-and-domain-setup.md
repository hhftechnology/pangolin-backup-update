# Set up hosts and domains

Use the real controller's **Hosts & DNS** page. The Kiri fake-data preview
does not enroll hosts. Do not paste a private key or DNS API token into it.

## 1. Establish the controller and SSH trust

1. Run the controller separately from the Pangolin host it may need to rescue.
   Use its existing operator authentication and exact public origin configuration.
   For phone access, use a private Tailscale Serve route, not Funnel.
2. On the VPS, configure an enrolled, dedicated non-root identity for the
   controller's fixed read-only helper. Use a new key for this purpose, not your
   own administrative key.
   Enrolling an existing VPS is not reinstalling it. For a changed or rejected
   fingerprint, check the provider console rather than reinstalling SSH keys.
3. Obtain the VPS host-key fingerprint through the provider console or another
   independently trusted channel. Do not use the output of an unverified
   connection as proof of the host identity.
4. Mount the controller's dedicated private key as a read-only secret file.
   Bind the secret's opaque name in the controller configuration to the exact
   VPS endpoint, user and fingerprint. The browser only receives the reference;
   the key is not submitted in a form.
5. In **Hosts & DNS → Add VPS**, enter the name, role, IP, port, SSH user and
   pinned fingerprint. Select the configured credential reference, or leave it
   unset while drafting a public IP host. Private, VPC and tailnet SSH addresses require an exact enrollment first; once it matches, the host works for prerequisite checks, managed updates and managed backups, and each backup checks the enrollment again before it connects. Review and save. Saving does not connect to the VPS.
6. Run **Run SSH preflight** explicitly after the fixed helper is installed. A
   successful preflight proves the SSH identity and the helper's read-only
   observations. It does not prove the destination can accept public traffic,
   does not install Pangolin, and does not attempt a migration.

## 2. Map each address you expect to manage

1. In **Hosts & DNS → Add domain**, enter one exact fully qualified domain name,
   choose A or AAAA, enter the intended public address, and link it to an existing host. Repeat for each domain and address family. The SSH management address can be different. The inventory can
   contain multiple independent zones and providers.
2. Select the actual DNS host, not necessarily the domain registrar:
   - **Cloudflare:** identify the zone by its zone ID; do not paste an API token.
   - **Porkbun:** select this only if Porkbun hosts the zone.
   - **Manual / other:** keep the record under your DNS provider's management.
3. Review and save the mapping. This does not create a zone, a record, or an
   ACME challenge. DNS provider credentials do not belong in the inventory.
4. **Check provider record** (Cloudflare or Porkbun) reads the exact saved A or
   AAAA record through an operator-enrolled, read-only provider credential.
   With no enrollment, this option reports that the provider is not configured.
   It never changes DNS.
5. **Check DNS** compares the controller resolver's answers in the saved record's
   IP family against the separately entered public address. A single matching answer is one observation, not proof of
   delegation, TLS, external reachability, or cutover. Other or multiple answers
   require review. A Cloudflare-proxied record usually answers with an edge IP;
   use **Check provider record** to compare the provider's stored origin address.

A DNS cutover needs a separate reviewed record change, provider authority check,
current-record readback, rollback values, and approval. The inventory screen
does not do any of those writes.

## 3. Remove and rotate deliberately

- A host that is still linked to a domain cannot be removed. Relink or remove
  those mappings first. Removing from inventory does not remove a live host or
  DNS record.
- Handle a changed SSH host key as a new trust decision. Confirm it through a
  trusted console and update the enrollment intentionally before reconnecting.
- Rotate private keys in the secret mount and enrollment configuration, never
  by sending key material through the browser. Re-check after rotation.


## Configure mounted references

The normal Compose configuration needs no SSH or DNS secrets to save public
host and domain drafts. To enable live read-only checks, mount only the dedicated
secret files as readable by the controller's non-root UID. Own and write-protect
the mount directory outside the controller. Mount credential files directly, not as
symlinks, and use separate secret directories for the operator, SSH, and DNS
credentials. Map the names in the environment:

| Setting | Example shape |
| --- | --- |
| `PABU_SSH_SECRET_DIR` | `/run/secrets` (default) |
| `PABU_SSH_ENROLLMENTS` | `{"new_vps":{"address":"10.24.0.20:22","sshUser":"pabu","hostKeyFingerprint":"SHA256:<independently verified value>","serviceIPv4":"203.0.113.20"}}` |
| `PABU_DNS_SECRET_DIR` | `/run/secrets` (default) |
| `PABU_DNS_READ_ENROLLMENTS` | `[{"provider":"cloudflare","zone":"example.net","zoneId":"0123456789abcdef0123456789abcdef","tokenRef":"cf_read"},{"provider":"porkbun","zone":"example.org","apiKeyRef":"pb_key","secretKeyRef":"pb_secret"}]` |

`serviceIPv4` is optional. Set it when the enrolled SSH address is private (VPC or
tailnet) and the host serves Pangolin on a public IPv4: native moves use that
address for HTTPS checks and DNS, and SSH stays on the private address. Each
`serviceIPv4` must be a public IPv4, different in every entry, and different from the entry's own SSH address: when SSH already uses the public address, leave `serviceIPv4` out. A controller
older than the release that added `serviceIPv4` refuses to start while any entry
has it, so before rolling the controller back, keep a copy of the enrollments
and remove `serviceIPv4` from each entry without changing anything else.

Use the real host-key fingerprint from the VPS console and real zone IDs, not the
illustrative values. Mount `new_vps`, `cf_read`, `pb_key`, and `pb_secret` only
when those references are actually used. The setting names take **references**,
not credentials. Use Cloudflare DNS Read on that zone and [Porkbun's DNS read
scope](https://porkbun.com/llms/dns), not a DNS edit token. Provider readback
does not prove authoritative delegation. No provider write option exists here.

The inventory upgrades controller SQLite schema v1 to v2. Before upgrading an existing controller, take an offline copy of its state if you need a downgrade path. A v1 controller does not read the v2 database. This is separate from Pangolin or CrowdSec backup data.

## Acceptance cases before any migration cutover

The inventory checks above do not replace these independent acceptance gates:

| Case | Required evidence and behavior |
| --- | --- |
| Existing VPS or changed host key | Never reinstall to fix a mismatch. Stop preflight, recheck the fingerprint from a trusted console, and enroll deliberately with the restricted helper. |
| Registrar and DNS host differ | Use independently confirmed authoritative delegation, not the registrar name or a matching cached answer. Require a complete provider record snapshot before comparing changes. |
| IPv4-only destination with stale AAAA | Surface both address families. An untouched AAAA pointing to the source blocks the plan until explicitly resolved; never remove it silently. |
| Cloudflare proxy on the same name | Compare provider data and public answers separately. Check all A/AAAA records for the name and acknowledge proxy behavior before approval. |
| HTTPS works but Newt does not reconnect | Keep the migration blocked. Verify a real Newt reconnect and a representative route over the destination, not just a successful HTTPS response. |
| CrowdSec data restored but bouncer stale or rejected | Keep the destination isolated until the bouncer authenticates, has a fresh decision pull, and live traffic confirms both deny and allow behavior. |

Only the VPS enrollment and read-only domain inventory are available here. The
cutover cases are release gates for the full workflow, not claims that this
controller can run or verify a complete migration today.
