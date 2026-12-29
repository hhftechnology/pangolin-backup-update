# Advanced configuration

The dashboard works with the defaults in `compose.yml`. This page lists the environment settings for people who want more control. Put them in a `.env` file next to `compose.yml`, or under `environment:` in `compose.yml`, then run `docker compose up -d` again.

## Controller settings

| Environment | Default | What it sets |
| --- | --- | --- |
| `PABU_LISTEN` | `127.0.0.1:8080` | Standalone listening address. Compose explicitly binds inside its private bridge and publishes only to host loopback. |
| `PABU_ALLOW_PRIVATE_BIND` | off | Set to `1` only when a private bridge or trusted ingress isolates the listener, and set the exact public origin. This flag does not configure TLS. |
| `PABU_PROJECT` | `pangolin` | Override and lock the Compose project shown in Settings |
| `PABU_BACKUP_DIRECTORY` | `/data/backups` | Override and lock the backup path shown in Settings. Staged archive creation uses its separately configured vault. |
| `PABU_STATE_PATH` | `/data/controller.sqlite` | Local SQLite state in the private persistent volume |
| `PABU_PUBLIC_ORIGIN` | Loopback only unless configured | Exact trusted HTTPS origin (or loopback HTTP) for sign-in and settings changes. Plain HTTP on a LAN or public address, or a port other than a plain number from 1 to 65535, is refused at startup; see [Open the dashboard from another computer](../README.md#open-the-dashboard-from-another-computer) |
| `PABU_CONTROLLER_RELEASE_CHECK` | on | Set to `off` to stop the dashboard from asking GitHub for newer releases of itself |
| `PABU_GENERATE_OPERATOR_TOKEN` | off | Standalone Compose sets `1` with `/data/operator_token` and the default state path. Only a new installation can generate a password. |
| `PABU_OPERATOR_TOKEN_FILE` | `/run/secrets/operator_token` | One line of 32–256 bytes, in a regular file readable only by the owner or trusted group |
| `PABU_TRUSTED_PROXIES` | none | Comma-separated addresses or ranges of the reverse proxies in front of the controller, such as `172.18.0.2` or `172.16.0.0/12`. Only a request whose direct peer is listed may set `X-Forwarded-For`, `-Proto` and `-Host`. At most 16 entries, each no wider than `/8` (IPv4) or `/32` (IPv6); `0.0.0.0/0`, `::/0` and other unbounded ranges are refused. With the standard `compose.yml` and a TLS proxy on the same machine, list the Compose network's gateway, which is the peer the controller sees; otherwise host checks, notification setup and managed updates refuse HTTPS requests from the proxy and every browser shares one sign-in limit. |

On/off switches such as `PABU_READ_ONLY`, `PABU_ALLOW_PRIVATE_BIND` and `PABU_BACKUP_CATCHUP` take only `1` (on), or `0` or nothing (off). Any other value, such as `true`, `yes` or ` 1`, stops the controller instead of being read as off, so a mistyped `PABU_READ_ONLY` can never start a writable controller. Run `pangolin-backup check-config` to test a configuration: it runs the controller's startup checks on the environment, the operator credential, the UI build directory and the backup and update settings saved in Settings, reports `Mode: read-only` or `Mode: writable`, and exits non-zero on any of these the controller would refuse. It uses a throwaway state store and changes nothing: it does not open or migrate the live state database (use `pangolin-backup doctor` for an offline check) or test that the listen address is free. On a new Compose installation with `PABU_GENERATE_OPERATOR_TOKEN=1` it accepts the missing credential that the first start will generate, without creating it.

Project and directory preferences and the last 500 activity events are stored in SQLite. The private state volume also holds encrypted worker settings, receiver records and operation results. Activity includes redacted manual and scheduled backup outcomes: sealed or not confirmed. A process interrupted before recording the result leaves a reserved attempt in Backups; it does not generate a completion notice. A save is rejected if another tab has changed the saved values; reload before reapplying your edits. Environment overrides lock the project and directory controls. Managed worker selections take precedence over deployment defaults. The app uses one SQLite driver, `modernc.org/sqlite`, so both target architectures build without CGO. The database does not contain the operator credential. Keep the Docker volume private.


## Signing in

The dashboard has its own sign-in page. Only that page, its scripts, styles and logo are served without signing in; they hold no controller data. Every API call needs a signed-in session or HTTP Basic credentials.

- **Browser sessions.** Signing in creates a random 256-bit session id. The browser keeps it in an `HttpOnly`, `SameSite=Strict` cookie, named `__Host-pabu_session` with `Secure` over HTTPS, or `pabu_session` on plain loopback HTTP. A controller whose origin has a non-default port adds that port to the name (`__Host-pabu_session_8443`), because browsers share cookies across ports: two controllers on one hostname then keep separate sessions, and signing in or out of one leaves the other alone. Separate hostnames still isolate controllers best, since the browser sends each controller the other's cookie too. The controller stores only an HMAC-SHA-256 of it, keyed from the operator password, so the state database cannot be used to sign in or to test password guesses. A session ends after 4 hours with no signed-in request (an open dashboard tab polls every few seconds, so it keeps the session alive), 24 hours after sign-in, when you choose **Sign out**, which deletes it on the controller, or when the operator password changes and the controller restarts. At most 32 sessions are kept; signing in once more drops the least recently used one. Sessions survive a controller restart.
- **Origin checks.** Sign-in, and every change made with a session cookie or Basic credentials, must carry exactly one `Origin` header equal to the configured `PABU_PUBLIC_ORIGIN`, or to the address the request was sent to when none is set, written exactly as browsers send it: lowercase, no default port, no trailing slash. `HTTPS://Host`, `https://host/` or `https://host:443` is refused, not rewritten. The one exception is the spelling of an IPv6 address, which names the same address in any case or length: `[2001:DB8::1]`, `[2001:db8:0:0:0:0:0:1]` and `[2001:db8::1]` all match, in the setting, the request address and the `Origin` header. A change made with a session cookie must also carry the dashboard's `X-Requested-With: pabu-ui` header. Requests from another site are refused with 403.
- **Wrong passwords.** Failed sign-ins and failed Basic credentials share a per-address limit (an IPv6 client counts by its /64; behind a listed proxy, the client is the nearest `X-Forwarded-For` entry that is not a listed proxy, read across every header line, and a chain that can't be read in full counts as the proxy itself) of about one attempt every 3 seconds after a burst of 10. A limited address gets 429 with `Retry-After` from the sign-in page, even with the right password. Correct Basic credentials are still accepted, so a script with the right password keeps working while someone else guesses from the same address.
- **Scripts and API clients.** HTTP Basic with the username `operator` keeps working, as in earlier versions. Reads need nothing else; a change also needs the exact `Origin` header described above (for example `curl -u operator -H 'Origin: https://backup.example.com' -X POST …`), so a browser that remembers the Basic password can't be used for cross-site changes. Requests without credentials get a Basic challenge, except requests from the dashboard itself, so the browser never shows its own sign-in box. The controller cannot revoke a Basic password; change the password file and restart to stop it working.

See [runtime and recovery verification](runtime-status.md) for what runs and what was tested.

## Optional automatic Pangolin release checks

Use **Settings → Updates** to start or stop monitoring without restarting. The optional `PABU_AUTO_UPDATE_INSTALLED_VERSION` supplies an initial default. Release checks are independent of the explicitly confirmed VPS upgrade action. The controller reads only the public
official Pangolin GitHub release endpoint, at most once per 24 hours on
the same persistent state database, including after restart. Network failures and
rate limits preserve the last successful comparison as stale, if one exists for
this version. Refreshing Overview reads stored status; it does not contact GitHub.

## Optional scheduled backups

Scheduling is off by default and requires enrolled Pangolin SQLite capture or a
prepared recovery bundle. Use one controller per persistent state database and vault.

- Legacy daily UTC: set `PABU_BACKUP_DAILY_UTC=02:15`.
- Daily in a named zone: set `PABU_BACKUP_TIME=02:15` and
  `PABU_BACKUP_TIMEZONE=Asia/Kolkata`.
- Weekly: set those two variables and add `PABU_BACKUP_WEEKDAY=Sunday`
  (use a full English weekday name).
- Selected days: set those two variables and add
  `PABU_BACKUP_WEEKDAYS=Monday,Wednesday,Friday` instead of the single-day
  variable. Use distinct full English weekday names.

Restart the controller after configuring it. Do not combine the legacy variable
with the named-zone variables. The schedule uses the configured zone, independent
of the controller and browser time zones. A nonexistent local minute during a
clock change is skipped. A repeated minute uses its first occurrence only.

A controller starting within ten elapsed minutes of a slot can still run it.
Missed windows are not backfilled. Archive names are
`scheduled-pangolin-YYYYMMDD.age`, where the date is local to the configured
schedule. That date is reserved in SQLite before capture and never run again
after a reservation, including after a restart or an edit to a slot on the same
local date. “Sealed” means the encrypted file was written, not restore-tested.
Monitor vault space and keep the enrolled bundle staging files current.

To allow the authenticated operator to pause and resume an existing schedule
from **Backups**, set `PABU_BACKUP_ALLOW_OPERATOR_PAUSE=1` and restart the
controller. The pause survives a restart and still applies if the button is
disabled later. Re-enable the control to resume. It does not block manual
backups, interrupt a reserved backup, or backfill skipped slots.

To let the operator edit the time, IANA time zone and weekdays on an already
enrolled schedule, set `PABU_BACKUP_ALLOW_OPERATOR_SCHEDULE=1`. With no days
selected the backup runs daily. A saved override persists across restarts and
remains in effect if editing is disabled later. Saving only affects future
slots, does not resume a paused schedule, and does not replay a reserved date.
The original environment settings supply the schedule until the first edit.
Back up the controller SQLite state before updating; older versions cannot
open newer schema versions.

