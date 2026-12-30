#!/usr/bin/env bash
# Generated build and test output never belongs in the repository.
set -euo pipefail
found=$(git ls-files -- \
  ':(glob)**/*.pyc' ':(glob)**/__pycache__/**' ':(glob)**/*.tsbuildinfo' \
  ':(glob)**/node_modules/**' 'ui/dist/**' 'ui/coverage/**' 'coverage.out' \
  ':(glob)**/*.test' ':(glob)**/.DS_Store')
if [[ -n $found ]]; then
  printf 'Generated files are tracked; remove them and ignore them:\n%s\n' "$found"
  exit 1
fi
