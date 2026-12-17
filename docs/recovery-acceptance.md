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

The authenticated **Rehearsal** page saves a single controller-side draft with an explicit revision, source/destination, and selected source A/AAAA record IDs. Saving only writes the controller SQLite database. Another operator tab cannot overwrite a newer revision without reloading. Selected host changes and related DNS inventory changes mark the saved snapshot stale. The address suggested from the destination profile is only a candidate; it is not a verified ingress address. No route, DNS record, or backup is changed. The SQLite schema moves from v2 to v3; keep a controller state backup if an old controller binary may be needed for rollback.
