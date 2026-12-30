#!/usr/bin/env bash
# Fast, unprivileged argument contract smoke test.
set -euo pipefail
root=$(cd "$(dirname "$0")/.." && pwd)
script="$root/setup_backup_update_manager.sh"
bash -n "$script"
bash "$script" --help | grep -F 'Usage:' >/dev/null
for input in --version --source-ip --unknown-option; do
  if bash "$script" "$input" >/dev/null 2>&1; then
    echo "Unexpected success for $input" >&2
    exit 1
  fi
done
echo 'PASS: installer help and invalid argument refusals'
