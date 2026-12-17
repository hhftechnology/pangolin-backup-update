# Repository instructions

- The UI uses pnpm only. Do not run npm, npx, Yarn, or Bun in this repository.
- Run UI package commands from `ui/` using `corepack pnpm`. The exact pnpm version is pinned in `ui/package.json`.
- Commit only `ui/pnpm-lock.yaml` as the JavaScript dependency lockfile. Install with `corepack pnpm install --frozen-lockfile --ignore-scripts` and keep dependency install scripts disabled.
- Before submitting UI changes, run `corepack pnpm audit --audit-level=high`, `corepack pnpm run build`, and `corepack pnpm test` with Chrome available.
