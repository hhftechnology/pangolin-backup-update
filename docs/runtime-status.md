# Runtime and recovery verification

A passing test, a command you can run, and a complete deployed workflow are different. Do not use this preview for a real migration yet.

| Component | Runtime path | Verification and limits |
| --- | --- | --- |
| Dashboard, settings and activity | Authenticated controller | Chromium and a real Go/SQLite controller. Verified exact Origin, rejected stale saves, and retained settings after restart. |
| VPS and domain inventory | Authenticated controller | Real controller and persistent SQLite. SSH client, resolver and provider adapters have separate tests; this is not evidence that the configured real host or provider can be reached. |
| Rehearsal | Authenticated draft only | Existing A record and explicit destination IPv4, same hostname and URL; optional read-only lookup. Browser fixture verifies no automatic lookup, unchanged AAAA warnings and persistence. Draft cannot write DNS or move traffic. |
| Staged encrypted archive | Opt-in controller and operator CLI | Real controller sealed an isolated staged fixture, rejected duplicate attempts, and retained status after restart. A separate CLI process verified and restored the bytes. No live-stack capture, scheduling, or unattended restore. |
| Consistent SQLite snapshot | Linux operator CLI | Separate running SQLite WAL writer stayed intact; snapshot recovered committed data and excluded uncommitted changes. This does not capture the whole Pangolin stack. |
| Same-hostname TLS and data marker | Operator CLI | Real Traefik 3.8.2 was stopped and recreated on a new loopback port from an encrypted fixture. Verified unchanged hostname, trusted certificate, and exact restored marker. Untrusted TLS, wrong names and an occupied restore directory were rejected. The upstream app in this fixture was not Pangolin. |
| Standalone Pangolin cold restore | Dev integration test with real Pangolin 1.28.3 and Traefik 3.8.2 | A fresh process authenticated the pre-backup admin over the unchanged fixture hostname and trusted HTTPS after encrypted SQLite, config and TLS recovery. [Exact dev CI](https://github.com/hhftechnology/pangolin-backup-update/actions/runs/50049981053) ran on internal Docker networks with no published ports. The test did not start Gerbil, Newt or CrowdSec. |
| Pangolin, Gerbil and Newt cold reconnect | Verified in the isolated dev fixture | [Exact dev CI](https://github.com/hhftechnology/pangolin-backup-update/actions/runs/50058050465) restored the Gerbil key and existing Newt site on a fresh private network, then verified the unchanged trusted HTTPS hostname and original route. No Newt re-enrollment took place. |
| CrowdSec Local API recovery | Verified in the isolated dev fixture | [Exact dev CI](https://github.com/hhftechnology/pangolin-backup-update/actions/runs/50063352874) recovered SQLite and accepted the original bouncer key, rejected a wrong key, and returned the pre-backup decision plus a new one. |
| CrowdSec HTTP enforcement after recovery | Not yet verified | The LAPI result alone is not enforcement. Verify an allowed request, a denied request and a fresh bouncer decision on the recovered route. |
| Phone recovery | Controller UI at phone width verified | Real Chromium interaction and persistence were tested. Recovery from an independent physical phone while the Pangolin gateway is down has not been tested. |
| Cutover and rollback | Not enabled | The cutover-policy evaluator and provider-change planner have tests but are not a runtime permission to change DNS. No deployed URL or domain migration, record creation/deletion, or AAAA edits are in scope. |
| Updates | Read-only operator CLI | Run `pangolin-backup check-upstream --installed X.Y.Z` with the exact installed Pangolin tag. It compares against Pangolin's official stable release on GitHub. It does not detect the installed version, check upgrade compatibility, or install anything. |

The supported production entry points are the controller binary and the restricted Linux SSH preflight helper. Run the checks in CI and [the isolated recovery matrix](recovery-acceptance.md); a passing controller image is not evidence that the multi-service recovery is ready.
