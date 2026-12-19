#!/usr/bin/env bash
set -euo pipefail
umask 077

binary=${1:?usage: bash tests/run-ui-smoke-suites.sh /absolute/path/to/pangolin-backup}
test -x "$binary"
repo_root=$(pwd)
export CHROME_EXECUTABLE="${CHROME_EXECUTABLE:-$(command -v google-chrome || command -v chromium || true)}"
test -n "$CHROME_EXECUTABLE"

pick_port() {
  python3 -c 'import socket; s = socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1]); s.close()'
}

wait_ready() {
  local origin="$1" token="$2" pid="$3"
  for _ in $(seq 1 50); do
    if ! kill -0 "$pid" 2>/dev/null; then
      return 1
    fi
    code=$(curl -s -o /dev/null -w '%{http_code}' -u "operator:$token" "$origin/api/v1/overview" || true)
    if [ "$code" = "200" ]; then
      return 0
    fi
    sleep 0.2
  done
  return 1
}

run_with_controller() {
  local name="$1"
  shift
  local fixture
  fixture=$(mktemp -d /tmp/pabu-smoke.XXXXXXXX)
  chmod 700 "$fixture"
  local token_file="$fixture/operator_token"
  openssl rand -hex 32 > "$token_file"
  chmod 600 "$token_file"
  local token
  token=$(cat "$token_file")
  local port
  port=$(pick_port)
  local origin="http://127.0.0.1:$port"

  local pid=""
  cleanup_case() {
    if [ -n "$pid" ]; then
      kill "$pid" 2>/dev/null || true
      wait "$pid" 2>/dev/null || true
    fi
    rm -rf -- "$fixture"
  }

  local rec_file="$fixture/age.pub"
  local id_file="$fixture/age.key"
  go run "$repo_root/tests/age-fixture.go" gen-age "$rec_file" "$id_file"
  local recipient
  recipient=$(cat "$rec_file")

  echo "=== Running UI smoke suite: $name ==="
  set +e
  (
    set -euo pipefail
    export PABU_LISTEN="127.0.0.1:$port"
    export PABU_PUBLIC_ORIGIN="$origin"
    export PABU_OPERATOR_TOKEN_FILE="$token_file"
    export PABU_UI_DIRECTORY="$repo_root/ui/dist"
    export PABU_STATE_PATH="$fixture/controller.sqlite"
    export PABU_TEST_ORIGIN="$origin"
    export PABU_TEST_OPERATOR_FILE="$token_file"
    case "$name" in
      selective-update-picker-smoke.mjs)
        export PABU_TEST_PICKER_FIXTURE="$fixture/picker.json"
        ;;
      service-release-observations-smoke.mjs)
        export PABU_TEST_OBSERVATION_FIXTURE="$fixture/obs.json"
        export PABU_UPDATE_SNAPSHOT="$fixture/obs.json"
        ;;
      schedule-cadence-smoke.mjs)
        mkdir -p -m 700 "$fixture/stage" "$fixture/vault" "$fixture/src/config/db" "$fixture/bundle"
        go run "$repo_root/tests/age-fixture.go" make-sqlite "$fixture/src/config/db/db.sqlite"
        export PABU_ARCHIVE_STAGE_ID="cadence-stage-01"
        export PABU_ARCHIVE_STAGE_DIRECTORY="$fixture/stage"
        export PABU_ARCHIVE_VAULT_DIRECTORY="$fixture/vault"
        export PABU_ARCHIVE_SQLITE_SOURCE_DIRECTORY="$fixture/src"
        export PABU_ARCHIVE_PUBLIC_RECIPIENT="$recipient"
        export PABU_BACKUP_TIME="06:42"
        export PABU_BACKUP_TIMEZONE="UTC"
        export PABU_BACKUP_WEEKDAY="Monday"
        export PABU_BACKUP_ALLOW_OPERATOR_SCHEDULE=1
        ;;
      stage-archive-smoke.mjs)
        mkdir -m 700 "$fixture/stage" "$fixture/vault"
        printf 'staged fixture\n' > "$fixture/stage/data.txt"
        chmod 600 "$fixture/stage/data.txt"
        export PABU_ARCHIVE_STAGE_ID="stage-smoke-01"
        export PABU_ARCHIVE_STAGE_DIRECTORY="$fixture/stage"
        export PABU_ARCHIVE_VAULT_DIRECTORY="$fixture/vault"
        export PABU_ARCHIVE_PUBLIC_RECIPIENT="$recipient"
        export PABU_TEST_PREFLIGHT_VAULT="$fixture/vault"
        ;;
      release-notice-smoke.mjs)
        export PABU_AUTO_UPDATE_INSTALLED_VERSION="1.0.0"
        ;;
      automatic-retention-smoke.mjs)
        mkdir -p -m 700 "$fixture/stage" "$fixture/vault" "$fixture/src/config/db" "$fixture/bundle/config"
        go run "$repo_root/tests/age-fixture.go" make-sqlite "$fixture/src/config/db/db.sqlite"
        printf 'services:\n  pangolin:\n    image: fosrl/pangolin:1.28.3\n' > "$fixture/bundle/compose.yaml"
        printf 'app:\n  dashboard_url: https://example.test\n' > "$fixture/bundle/config/config.yml"
        chmod 600 "$fixture/bundle/compose.yaml" "$fixture/bundle/config/config.yml"
        go run "$repo_root/tests/age-fixture.go" seed-retention \
          --state "$fixture/controller.sqlite" \
          --vault "$fixture/vault" \
          --sqlite-source "$fixture/src" \
          --stack-stage "$fixture/bundle" \
          --scope-id "auto-retention-smoke" \
          --recipient "$recipient" \
          --verifier-pub-out "$fixture/verifier.pub"
        export PABU_ARCHIVE_STAGE_ID="auto-manual-01"
        export PABU_ARCHIVE_STAGE_DIRECTORY="$fixture/stage"
        export PABU_ARCHIVE_VAULT_DIRECTORY="$fixture/vault"
        export PABU_ARCHIVE_SQLITE_SOURCE_DIRECTORY="$fixture/src"
        export PABU_ARCHIVE_STACK_STAGE_DIRECTORY="$fixture/bundle"
        export PABU_ARCHIVE_PUBLIC_RECIPIENT="$recipient"
        export PABU_ARCHIVE_RETENTION_SCOPE="auto-retention-smoke"
        export PABU_ARCHIVE_KEEP_RECENT="1"
        export PABU_ARCHIVE_RECOVERY_VERIFIER="$(cat "$fixture/verifier.pub")"
        export PABU_ARCHIVE_RETENTION_QUARANTINE=1
        export PABU_ARCHIVE_AUTO_QUARANTINE=1
        export PABU_BACKUP_DAILY_UTC="$(date -u +%H:%M)"
        ;;
    esac

    "$binary" > "$fixture/controller.log" 2>&1 &
    pid=$!
    wait_ready "$origin" "$token" "$pid"
    (cd "$repo_root/ui" && corepack pnpm exec node "e2e/$name")
    kill "$pid" 2>/dev/null || true
    wait "$pid" 2>/dev/null || true
  )
  local rc=$?
  set -e
  if [ "$rc" -ne 0 ]; then
    echo "FAIL: $name exited $rc" >&2
    cat "$fixture/controller.log" >&2 || true
  fi
  cleanup_case
  return "$rc"
}

for suite in \
  selective-update-picker-smoke.mjs \
  service-release-observations-smoke.mjs \
  schedule-cadence-smoke.mjs \
  stage-archive-smoke.mjs \
  release-notice-smoke.mjs \
  automatic-retention-smoke.mjs; do
  run_with_controller "$suite"
done
echo "ALL 6 UI CONTROLLER SMOKE SUITES PASSED"
