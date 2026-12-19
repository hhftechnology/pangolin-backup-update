# Controller releases

Pushes to `dev` and `main` run the full verification workflow. Pull requests, manual runs and the weekly scan run verification only. Only the current branch tip can start publication. Concurrent pushes can therefore be combined into the next successful release.

| Channel | Docker Hub tags | GitHub |
| --- | --- | --- |
| dev | `dev`, `dev-<12-character SHA>`, `dev-sha-<full SHA>` | Verification artifact only |
| main | `latest`, `vX.Y.Z`, `X.Y.Z`, `X.Y`, `X`, `main-sha-<full SHA>` | Git tag, release notes, cumulative changelog and downloads |

The first stable version is `v1.0.0`. Subsequent merges increment the patch by default. Apply `release:minor` or `release:major` to a pull request before merging into main to override the default. Major takes precedence. A rerun of the tagged revision reuses its version. Each release lists commit subjects since the last reachable stable version and attaches a generated CHANGELOG.md. The workflow leaves the branch history intact.

## Configuration

The default repository is `hhftechnology/pangolin-backup-update`. To use a different Docker Hub namespace, set the Actions variable `DOCKER_IMAGE` to `namespace/repository`. Provide a matched pair of Actions secrets named `DOCKER_USERNAME` and `DOCKER_TOKEN` or `DOCKERHUB_USERNAME` and `DOCKERHUB_TOKEN`. The account needs push access. GitHub must allow the release job to create tags and releases with its built-in token. Restrict writes to both publishing branches to trusted maintainers.

## Verification and recovery

- CI verifies Go modules, formatting, vet, lint, race tests, coverage and govulncheck. It runs the frozen UI install, audit, lint, unit tests, build, Chrome accessibility and controller tests, restart checks, route verification and the isolated cold restore.
- Trivy checks source dependencies, secrets, Dockerfile configuration and each exported image. High and critical findings fail the job. The unpacked runtime must stay below 25 MiB per architecture. The Linux amd64 image runs the container tests. Arm64 is cross-built and scanned.
- Publication reloads the verified image archives, checks revision and version labels, pushes each platform and verifies the index against both registry digests before promoting the tags. Only the stable release job has repository write access.
- Stable downloads include both Linux controller and host binaries, the UI archive, CycloneDX inventories, CHANGELOG.md and SHA256SUMS.txt. Download all assets into one directory and run `sha256sum -c SHA256SUMS.txt` before installation. Restore executable permissions for command-line binaries.
- If a workflow fails, inspect the failing gate and rerun after fixing the cause. Registry and GitHub writes are separate. A release failure can leave published tags. Check both destinations before retrying. To roll back, preserve a copy of the data volume, confirm state compatibility, and use the prior verified version or digest with `PABU_IMAGE` and Compose's `--no-build`. Keep an independent recovery copy before upgrading.
