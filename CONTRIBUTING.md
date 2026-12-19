# Contributing to Pangolin Backup & Move

## Development Requirements

- **Go**: Go `1.27+` (`go.mod` specifies toolchain).
- **Node & pnpm**: Node `>= 24` with `corepack pnpm` (version pinned in `ui/package.json`). Do **not** use `npm`, `npx`, `yarn`, or `bun`.
- **Linting**: `golangci-lint`, `go vet`, and `eslint` in `ui/`.
- **Browser Testing**: Chromium / Chrome available for `ui/e2e/` Puppeteer tests.

## Local Verification Checklist

Before opening a pull request:

1. **Go formatting, vet, lint, and tests**:
   ```bash
   gofmt -l cmd internal
   go vet ./...
   golangci-lint run
   go test -race -count=1 -shuffle=on -coverpkg=./... -coverprofile=coverage.out ./...
   bash .github/scripts/coverage-gate.sh coverage.out 90   # CI fails below 90% Go statement coverage
   ```
2. **UI dependency audit, lint, unit tests, typecheck/build, and e2e tests**:
   ```bash
   cd ui
   corepack pnpm install --frozen-lockfile --ignore-scripts
   corepack pnpm audit --audit-level=high
   corepack pnpm run lint
   corepack pnpm run test:unit
   corepack pnpm run build
   corepack pnpm test
   ```
3. **Repository rules**:
   - Keep `ui/pnpm-lock.yaml` as the sole JavaScript lockfile and install with `--ignore-scripts`.
   - Never persist raw secrets, `age` recovery identities, host IPs, or raw internal identifiers in audit subject fields or browser-exposed errors.
   - Ensure every `ui/e2e/*-smoke.mjs` script is wired into `.github/workflows/ci.yml`.
