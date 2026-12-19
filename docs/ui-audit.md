# Pangolin UI inventory and YADS audit

Baseline `9324b10` uses YADS `f921bb1`. The [target revision](https://github.com/nathan-sanders/yet-another-design-system/tree/74b17d9383038693c3038d7bf46eb5f8e2938aba) changes the shell, navigation and tokens. Compare against that revision's source and stories. The online gallery tracks main.

## Inventory before changes

Chrome 156, local API fixtures, 1440 × 930 and 375 × 812, light and dark, reduced motion. The nine initial routes account for 36 captures. The existing suite separately exercises forms, mobile navigation and conflicts. Empty and unavailable states in fixtures cannot establish live restore readiness.

| Screen | Baseline observation | Change and verification |
| --- | --- | --- |
| Overview | Readiness and controller sections measure 960 px against 1158 px for setup. The whole phone view takes 3314 px of scrolling content. Setup chooses a task without reading backup status. | Use a single content edge. Put the most urgent safe action first. Keep backup, rehearsal, schedule, vault, worker and delivery evidence visible. Add recent history. |
| Hosts & DNS | Two deep links, `#hosts/vps` and `#hosts/domains`. Choice buttons and an inline removal prompt use separate interaction patterns. | Group setup and review fields. Check keyboard focus after a deep link, explicit observations, cancellation and confirmed removal. |
| Backups | Stage, history, recovery evidence, retention and schedule share a long page. Widths differ between stage and schedule. | Align sections. Separate archive status from verified recovery. Check disabled, stale, unconfirmed and read-only states. |
| DNS move plan | Hand-styled selects and checkboxes control the source, target and domains. | Use native YADS controls. Keep draft, preview, evidence and approval distinct. Preserve revision checks. |
| Updates | The entire release checker and service preview also mount on Overview. | Keep one Updates destination. Group installed version, automated checks, observations and preview. No apply action. |
| Incident triage | Readiness and evidence share a page. A failed ledger can resemble an empty one. | Preserve known evidence and distinguish unavailable data. Verify repeated archive IDs and direct recovery links. |
| Activity | 800 px column, custom select. Existing test can read a filter label before rows arrive. Different backup events share a success message. | Use YADS Select. Await the rows and render event-specific outcomes without exposing sensitive values. |
| Settings | 640 px column diverges from other pages. Draft must survive navigation and conflicts. | Align the panel and bound input widths. Check locks, retry, conflict reload and save. |
| Do’s & Don’ts | Long glossary below a two-column checklist. | Align advice and definitions, stack on phones and keep external links accessible. |

## Shared controls and checks

- Shell and navigation use AppShell, TopBar, SideNav, MobileNav and NavItem. Check the active page, collapse, browser history, keyboard focus, skip link and saved theme.
- Content uses Card, ClickableCard, Text, Heading, Icon, Badge, Link and Button. Prefer one primary action, token-based spacing and readable wrap for paths, IDs and long labels.
- Feedback uses Banner, Skeleton, Tooltip and confirmation dialogs. Preserve last known data, show stale or unknown status, never replay a write after a disconnect.
- Forms use Field and Input. Use YADS for selectors, groups, checkboxes and dialogs. Preserve local file validation and bounded reads.
- Baseline build passed. Chrome ran 16 tests, with 15 passing and one Activity race. Measure the inner scrolling region as well as the document. Test the nine routes at 320 px, check keyboard navigation and run axe. Use the pinned pnpm scripts in `ui/` for audit, lint, unit, build and Chrome tests.

## Initial layout pass

With the same local fixtures, the 375 px Overview content height fell from 3,314 to 1,506 px. At 1440 px the action, readiness and controller sections now share a 1,158 px width. The initial views showed no horizontal overflow in the main scroll region across all 36 updated captures. These are viewport captures, not full-page records of every interaction.

The release checker and dry run now live on Updates. Overview links there directly. Operations, Recovery and Workspace share one navigation definition across desktop and mobile. The Activity endpoint now uses the existing SQLite cursor and action filter. The old adapter's signature did not match the store.

The vendored manifest covers 84 files, including LICENSE. The only source patch is a TypeScript non-null assertion inside FileInput's existing nonempty branch. The manifest records its original digest. The browser suite also checks file integrity and screens for direct control and color overrides.

Frozen install with scripts disabled, dependency audit, TypeScript production build and lint succeeded. Nine unit tests and 19 browser and source checks passed with zero skipped. The narrow axe check covers all nine initial routes with reduced motion. The controller suite also passed, including a SQLite pagination regression test.

These checks do not establish full WCAG conformance. Live two-host recovery, external notifications and production DNS changes were outside this local verification.

## Operator workflows before backend integration

The first pass measured layout but left operators to infer where to configure features and how to verify results. The second pass uses controller features from dev at `a79c70a`. Start in Settings. Each module shows its own loading, unavailable or current state. Project & storage jumps to the controller form.

| Task | Setup | Manage and verify |
| --- | --- | --- |
| Controller | Open `#settings`. Edit unlocked Compose project and backup directory metadata. | Save and check confirmation. Reload a conflicting revision before editing again. Inspect the mounted vault and stage paths separately. |
| Backups | Open `#settings/backups`. Choose prepared files, SQLite or SQLite with a prepared stack. Enter separate paths and a stage ID. Review optional daily UTC scheduling for SQLite. | Copy the deployment settings, complete the host prerequisites and restart. Recheck the stage and source. Use `#backups` for schedule controls, capture, history and recovery evidence. A signed archive alone cannot prove a restore. |
| Notifications | Open `#settings/notifications`. Review a receiver, IP and preset. Where enabled, confirm storage of the encrypted draft. | Enroll on the host and refresh status. Confirm a test, distinguish its response from recorded event delivery and check recent attempts. Investigate unconfirmed results before retrying. |
| Updates | Open `#settings/updates`. Prepare the installed version. Configure the optional read-only inventory snapshot separately. | Recheck enrollment after restart. Compare releases and review a selective dry run at `#updates`. Change the tracked version after an external upgrade. |
| Hosts and DNS | Use `#hosts/vps` to review VPS roles, credential references and fingerprints. Map records at `#hosts/domains`. | Inspect explicit observations and correct mismatches before using the inventory for migration. |
| VPS migration | Open `#rehearsal`. Choose hosts and A records, save a revision and verify prerequisites. | Attach isolated recovery evidence and review the saved migration. Inspect blockers and traffic status. Recheck after changing the revision. No DNS cutover is available. |
| Incident response | Open `#incident`. Check readiness, vault and archive evidence. | Review offline rescue instructions, validate a recovery point and consult `#guide` before rehearsal. |
| Monitoring | Use `#overview` to identify the next action. | Filter `#activity` for recorded outcomes, check notification attempts and reopen the appropriate module. |

### Verification scope

The browser matrix covers 12 destinations in both themes at 375 and 1440 px. All 48 initial captures showed zero horizontal overflow in the main region. Overview content height on the phone is now 1,578 px including setup links. The 320 px regression checks the document and main region and runs axe on the initial states.

Use the Chrome suite to exercise nested path rejection, schedule and history navigation, release enrollment mismatch, receiver review and confirmation, and invalidation of migration results after a new draft. The controller, notices and state Go packages cover the supporting services. These tests use local fixtures. They do not activate a deployment, send external notifications, install software or move traffic.

Final workspace verification passed the dependency audit, production build, lint, nine unit tests and all 29 browser and source checks with zero skipped. The three Go packages passed.

## Managed backend

The [current UI workflows](managed-operations.md) supersede the host activation steps above. Controller-managed capture, delivery and version checks persist across restarts. Separate confirmation is required for each VPS update and live move. The setup walkthrough uses fixtures. Only local controller actions were exercised with real storage.
