# Application and release review

Reviewed the development tree based on f319398 with the local managed-operation, dashboard and delivery changes. The checks below describe local results. Publishing requires a successful run from a trusted branch.

## Findings and fixes

| Area | Finding | Change |
| --- | --- | --- |
| Controller and SSH operations | Lint failures prevented the development workflow from reaching later tests. | Made best-effort cleanup explicit, checked writes and fixed the reported Go style errors. |
| Migration UI | The container test expected retired text. A larger draft also timed out waiting for focus once. | Check the no-contact guarantee, focus the result after React commits the save and exercise exact records, wildcards and persistence. |
| Delivery | The old tag workflow could rebuild outside verification. It included a macOS helper that always exited with an unsupported-platform error. | Pass the tested image archives and Linux downloads to isolated publishing jobs. Require verification for both branches. |
| Image contents | The previous context included tests and unrelated files. The embedded upgrade script must remain available when filtering Go inputs. | Include required build inputs explicitly, retain the embedded script and enforce a size budget on the exported filesystem. |
| Supply chain | Only one runtime architecture was scanned. | Check source dependencies and configuration, both image archives and their platform digests. Generate per-platform software inventories and checksums. |

## Local evidence

- All 19 Go packages passed shuffled race tests, with about 62% statement coverage. The host command is tested as a subprocess, so in-process coverage reports zero there. The rescue boot package has limited unit coverage at about 34%.
- Go module verification, vet, lint and govulncheck passed. The UI passed its dependency audit, lint, nine unit tests and production build.
- Six live controller suites exercised backup creation, scheduling, retention, release notices, service observations and update selection. Chrome container tests covered authentication, settings, inventory and migration planning, including restart persistence. The TLS fixture verified both matching and mismatched route markers.
- The scratch filesystem exports measured 17,327,616 bytes on amd64 and 16,197,120 on arm64. Both use UID and GID 65532. Trivy found no high or critical issues in the source snapshot or either image. Only amd64 was exercised as a running container.
- Workflow lint, version tests, simulated registry tag selection and checksums for the eight packaged downloads passed. No live publication was attempted.

## Remaining verification

The local Kiri daemon uses a remote Docker connection. Sharing fixture paths allowed cold restore to reach the SQLite update rehearsal. The controller then required a conventional local Linux Docker socket. The workflow runs the full fixture on Linux and blocks publication on failure. Keep this safety check intact.

A real two-host cutover, third-party notification delivery, live upgrade and DNS propagation were outside this local fixture. Validate them on disposable infrastructure before relying on them in production. See [managed operations](managed-operations.md) for supported layouts and recovery behavior.
