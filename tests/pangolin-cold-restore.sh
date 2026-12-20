#!/usr/bin/env bash
# Run from the repository root on a disposable Linux Docker runner as an
# unprivileged host user. No host ports, host network,
# Docker socket mounts, real domains, or external credentials.
set -euo pipefail
umask 077

pangolin='docker.io/fosrl/pangolin:1.28.3@sha256:4c584321065bf8b3be177a30592f91e28e088c50ea5b2e3649438c463a13edc3'
# Official Docker Hub multi-platform index for the SQLite community image.
pangolin_previous='docker.io/fosrl/pangolin:1.28.2@sha256:3f6f057c912f0527c5082e415749e633b3e32f0135233acaa4ab703d6885610f'
traefik='docker.io/library/traefik:3.8.2@sha256:941d9c397e4e3a22376d0c7d188c441375f42ff6314330a67ab9ea5a21c32968'
gerbil='docker.io/fosrl/gerbil:1.6.1@sha256:03f61662b13d711e2c5f54238deaafe898a718d72dcec38cf0041ad4b932d9d2'
newt='docker.io/fosrl/newt:1.22.2@sha256:811c1b8c383f344b60e9a264bcc4b087496de9b4a56637e7fc78e3b43c587f34'
crowdsec='docker.io/crowdsecurity/crowdsec:v1.8.3@sha256:37c8e8120838a18e1e27e1cd175764018143121972f3934ae801129fcc3c3c42'
bouncer_commit=b0431e2e530cadd629583288909b462c8a6e9669 # v1.8.2
bouncer_sha=159b617a2a7d79d1325a20b2a91b73583c5ed1ba7cc437ea1a92f8d213532fd6
bouncer_module=github.com/maxlerebourg/crowdsec-bouncer-traefik-plugin
docker info --format '{{.OSType}}' | grep -qx linux
test "$(id -u)" != 0
binary=${1:?usage: bash tests/pangolin-cold-restore.sh /absolute/path/to/pangolin-backup}
test "${binary:0:1}" = / && test -x "$binary"
lab=$(mktemp -d /tmp/pabu-cold.XXXXXXXX)
name=${lab##*/}
https_name="pabu-https-$(openssl rand -hex 8)"
uid_gid="$(id -u):$(id -g)"
host=pangolin.fixture.test
origin=https://$host:8443
relay=relay.fixture.test
source=$lab/source
staged=$lab/staged
restored=$lab/restored
phase=prepare
cleanup() {
  rc=$?
  trap - EXIT
  if (( rc != 0 )); then
    printf 'Cold restore did not pass; phase: %s\n' "$phase" >&2
    docker inspect --format '{{.Name}} {{.State.Status}} exit={{.State.ExitCode}}' \
      "$name-app" "$name-edge" "$name-gerbil" "$name-newt" "$name-origin" "$name-tunnel-edge" "$name-crowdsec" "$name-guard" 2>/dev/null || true
    # Never emit raw logs: the first clean boot can print a setup token.
    for service in "$name-app" "$name-edge" "$name-gerbil" "$name-newt" "$name-tunnel-edge" "$name-crowdsec" "$name-guard"; do
      markers=$(docker logs --tail 100 "$service" 2>&1 | grep -Eo \
        'EACCES|EPERM|ENOENT|EADDRINUSE|ECONNREFUSED|SQLITE_[A-Z_]+|MODULE_NOT_FOUND|Cannot find module|Invalid configuration file|[Pp]ermission denied|Read-only file system|[Uu]nknown field|Failed to (read|parse|save) private key|Failed to ensure WireGuard interface|Failed to assign IP address|Failed to start|Failed to fetch|command not found|Operation not permitted|Operation not supported|invalid CIDR|/app/([a-zA-Z0-9_.-]+/){0,5}[a-zA-Z0-9_.-]+' | sort -u || true)
      printf '%s startup markers: %s\n' "$service" "${markers:-none}" >&2
    done
  fi
  if [[ -f $lab/https-project/compose.json ]]; then
    docker compose -p "$https_name" -f "$lab/https-project/compose.json" down --timeout 6 >/dev/null 2>&1 || true
  fi
  docker rm -f "$name-guard" "$name-deny" "$name-allow" >/dev/null 2>&1 || true
  docker rm -f "$name-tunnel-edge" "$name-newt" "$name-origin" "$name-gerbil" "$name-edge" "$name-app" "$name-crowdsec" >/dev/null 2>&1 || true
  docker network rm "$name-origin" "$name-before" "$name-after" "$name-final" "$name-clients" >/dev/null 2>&1 || true
  docker volume rm "$name-cs-source-etc" "$name-cs-source-data" "$name-cs-final-etc" "$name-cs-final-data" >/dev/null 2>&1 || true
  rm -rf -- "$lab"
  exit "$rc"
}
trap cleanup EXIT
trap 'exit 130' INT TERM

# Docker Hub sometimes answers a pinned manifest with a 5xx. Retry the pull a
# few times so a registry hiccup does not read as a failed cold restore.
pull_image() {
  local attempt
  for attempt in 1 2 3 4 5; do
    if docker pull --quiet "$1" >/dev/null; then
      return 0
    fi
    printf 'Pull of %s failed (attempt %d of 5); retrying.\n' "${1%%@*}" "$attempt" >&2
    sleep $((attempt * 5))
  done
  printf 'Pull of %s failed after 5 attempts.\n' "${1%%@*}" >&2
  return 1
}

docker pull --quiet "$pangolin" >/dev/null
docker pull --quiet "$traefik" >/dev/null
mkdir -p "$source/config/db" "$source/config/tls"

# Trust only this fresh fixture CA, kept outside the backup.
openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj '/CN=PABU fixture CA' \
  -keyout "$lab/ca.key" -out "$lab/ca.pem" >/dev/null 2>&1
openssl req -new -newkey rsa:2048 -nodes -subj "/CN=$host" \
  -keyout "$source/config/tls/server.key" -out "$lab/server.csr" >/dev/null 2>&1
printf 'subjectAltName=DNS:%s\nextendedKeyUsage=serverAuth\n' "$host" > "$lab/server.ext"
openssl x509 -req -in "$lab/server.csr" -CA "$lab/ca.pem" -CAkey "$lab/ca.key" \
  -days 1 -extfile "$lab/server.ext" -out "$source/config/tls/server.pem" >/dev/null 2>&1

openssl rand -hex 32 > "$lab/server-secret"
cat > "$source/config/config.yml" <<YAML
# Pangolin 1.28.3 validates this endpoint even with no Gerbil service.
gerbil:
  base_endpoint: "$relay"
app:
  dashboard_url: "$origin"
  telemetry:
    anonymous_usage: false
domains:
  fixture:
    base_domain: "fixture.test"
server:
  secret: "$(cat "$lab/server-secret")"
  cors:
    origins: ["$origin"]
    credentials: true
flags:
  require_email_verification: false
  allow_raw_resources: true
YAML
cat > "$source/config/edge.yml" <<YAML
http:
  routers:
    pangolin-api:
      rule: "Host(\`$host\`) && PathPrefix(\`/api/v1\`)"
      entryPoints: ["secure"]
      service: pangolin-api
      tls: {}
  services:
    pangolin-api:
      loadBalancer:
        servers:
          - url: "http://pangolin:3000"
tls:
  certificates:
    - certFile: "/fixture/tls/server.pem"
      keyFile: "/fixture/tls/server.key"
YAML

request() {
  docker exec -i "$name-app" curl -qfsS --max-time 6 --noproxy '*' \
    --cacert /fixture-ca.pem -H "Origin: $origin" "$@"
}
wait_for_api() {
  for ((attempt=0; attempt<40; attempt++)); do
    if request "$origin/api/v1/" 2>/dev/null | jq -e '.message == "Healthy"' >/dev/null; then
      return 0
    fi
    if [[ $(docker inspect --format '{{.State.Running}}' "$name-app") != true ]]; then return 1; fi
    sleep 1
  done
  return 1
}
start_app() {
  local directory=$1 network=$2 image=$3
  docker run -d --pull=never --name "$name-app" --network "$network" --network-alias pangolin \
    --user "$uid_gid" --cap-drop ALL --security-opt no-new-privileges \
    --mount "type=bind,src=$directory/config,dst=/app/config" \
    --mount "type=bind,src=$lab/ca.pem,dst=/fixture-ca.pem,readonly" \
    -e HOME=/tmp -e NEXT_TELEMETRY_DISABLED=1 "$image" >/dev/null
}
start_stack() {
  local directory=$1 network=$2 image=${3:-$pangolin}
  docker network create --internal "$network" >/dev/null
  start_app "$directory" "$network" "$image"
  docker run -d --pull=never --name "$name-edge" --network "$network" --network-alias "$host" \
    --user "$uid_gid" --cap-drop ALL --security-opt no-new-privileges \
    --mount "type=bind,src=$directory/config,dst=/fixture,readonly" \
    "$traefik" --entrypoints.secure.address=:8443 --providers.file.filename=/fixture/edge.yml >/dev/null
  wait_for_api
}
setup_complete() {
  request "$origin/api/v1/auth/initial-setup-complete" | jq -e --argjson expected "$1" \
    '.success and .data.complete == $expected' >/dev/null
}
login() {
  jq -n --rawfile password "${1:-$lab/password}" --arg email "$admin" '{email:$email,password:$password}' |
    request -D /tmp/fixture-login-headers -c /tmp/fixture-session -H 'Content-Type: application/json' \
      -H 'X-CSRF-Token: x-csrf-protection' --data-binary @- "$origin/api/v1/auth/login" |
    jq -e '.success and .data == null' >/dev/null
  docker exec "$name-app" grep -qi '^set-cookie:' /tmp/fixture-login-headers
}
account_digest() {
  python3 - "$1" "$admin" <<'PYTHON'
import hashlib, pathlib, sqlite3, sys
uri = pathlib.Path(sys.argv[1]).as_uri() + "?mode=ro"
with sqlite3.connect(uri, uri=True) as db:
    rows = db.execute('SELECT id FROM "user" WHERE email = ?', (sys.argv[2],)).fetchall()
if len(rows) != 1 or not rows[0][0]:
    raise SystemExit("could not independently record the fixture account identity")
print(hashlib.sha256(rows[0][0].encode()).hexdigest())
PYTHON
}
snapshot_fixture() {
  local directory=$1 stage=$2 image=${3:-$pangolin}
  "$binary" stage-pangolin-sqlite --compose-dir "$directory" --new-stage "$stage"
  printf 'services:\n  pangolin:\n    image: %s\n' "$image" > "$stage/compose.yaml"
  cp "$directory/config/config.yml" "$directory/config/edge.yml" "$stage/config/"
  cp -r "$directory/config/tls" "$stage/config/tls"
}
start_gerbil() {
  local network=$1 restored_key=${2:-} attempt require_key=0
  [[ -z $restored_key ]] || require_key=1
  docker run -d --pull=never --name "$name-gerbil" --network "$network" --network-alias gerbil --network-alias "$relay" \
    --cap-drop ALL --cap-add NET_ADMIN --security-opt no-new-privileges --entrypoint /bin/sh \
    --tmpfs /run:rw,noexec,nosuid,nodev,mode=0700,size=1m "$gerbil" -ec '
      if [ "$1" = 1 ]; then
        for attempt in $(seq 1 20); do
          [ ! -s /run/pabu-gerbil.key ] || break
          sleep 1
        done
        [ -s /run/pabu-gerbil.key ]
      fi
      exec gerbil --reachableAt=http://gerbil:3004 --generateAndSaveKeyTo=/run/pabu-gerbil.key \
        --remoteConfig=http://pangolin:3001/api/v1/
    ' gerbil "$require_key" >/dev/null
  # Stream only the fixture key into the container's protected tmpfs. Gerbil
  # cannot generate a replacement in the restore case before this write.
  if [[ -n $restored_key ]]; then
    docker exec -i "$name-gerbil" sh -ec \
      'umask 077; cat > /run/pabu-gerbil.pending; mv /run/pabu-gerbil.pending /run/pabu-gerbil.key' < "$restored_key"
  fi
  for ((attempt=0; attempt<30; attempt++)); do
    if [[ $(docker exec "$name-gerbil" wg show wg0 listen-port 2>/dev/null || true) == 51820 ]]; then
      return 0
    fi
    [[ $(docker inspect --format '{{.State.Running}}' "$name-gerbil") == true ]] || break
    sleep 1
  done
  return 1
}
start_newt() {
  local network=$1
  docker create --pull=never --name "$name-newt" --network "$network" \
    --user "$uid_gid" --cap-drop ALL --security-opt no-new-privileges \
    --env-file "$lab/newt.env" --mount "type=bind,src=$lab/ca.pem,dst=/fixture-ca.pem,readonly" \
    --mount "type=bind,src=$lab/newt-home,dst=/fixture-home" "$newt" >/dev/null
  docker network connect "$name-origin" "$name-newt"
  docker start "$name-newt" >/dev/null
}
start_tunnel_edge() {
  docker run -d --pull=never --name "$name-tunnel-edge" --network "container:$name-gerbil" \
    --user "$uid_gid" --cap-drop ALL --security-opt no-new-privileges "$traefik" \
    --entrypoints.tcp-18081.address=:18081 --providers.http.endpoint=http://pangolin:3001/api/v1/traefik-config \
    --providers.http.pollinterval=2s >/dev/null
}
wait_for_tunnel() {
  local attempt
  for ((attempt=0; attempt<30; attempt++)); do
    if [[ $(docker exec "$name-app" curl -qfsS --max-time 2 http://gerbil:18081/pabu 2>/dev/null || true) == "$marker" ]]; then
      return 0
    fi
    [[ $(docker inspect --format '{{.State.Running}}' "$name-newt") == true ]] || break
    [[ $(docker inspect --format '{{.State.Running}}' "$name-tunnel-edge") == true ]] || break
    sleep 1
  done
  return 1
}
start_crowdsec() {
  local network=$1 volumes=$2 attempt
  docker run -d --pull=never --name "$name-crowdsec" --network "$network" --network-alias crowdsec \
    --hostname pabu-crowdsec --cap-drop ALL --security-opt no-new-privileges \
    --mount "type=volume,src=$volumes-etc,dst=/etc/crowdsec" \
    --mount "type=volume,src=$volumes-data,dst=/var/lib/crowdsec/data" \
    -e DISABLE_AGENT=true -e DISABLE_ONLINE_API=true -e USE_WAL=false \
    -e HOME=/tmp "$crowdsec" >/dev/null
  for ((attempt=0; attempt<25; attempt++)); do
    if docker exec "$name-crowdsec" cscli lapi status > "$lab/lapi-health.log" 2>&1; then return 0; fi
    [[ $(docker inspect --format '{{.State.Running}}' "$name-crowdsec") == true ]] || break
    sleep 1
  done
  grep -Eo 'no such file or directory|[Ii]nvalid credentials|[Ff]orbidden|[Pp]ermission denied|connection refused|hub index|cannot load|[Uu]nauthorized' \
    "$lab/lapi-health.log" | sort -u >&2 || true
  return 1
}
crowdsec_volume_io() {
  local volumes=$1
  shift
  docker run --rm -i --pull=never --network none --cap-drop ALL --security-opt no-new-privileges \
    --mount "type=volume,src=$volumes-etc,dst=/snapshot/etc" \
    --mount "type=volume,src=$volumes-data,dst=/snapshot/data" \
    --entrypoint /bin/sh "$crowdsec" -ec "$@"
}
decision_stream() {
  printf 'X-Api-Key: %s\n' "$(cat "$lab/crowdsec.key")" |
    docker exec -i "$name-app" curl -qfsS --noproxy '*' --max-time 5 --header @- \
      'http://crowdsec:8080/v1/decisions/stream?startup=true'
}
has_decision() {
  local ip=$1
  decision_stream | jq -e --arg ip "$ip" 'any(.new[]?; .value == $ip and .type == "ban")' >/dev/null
}
start_guard() {
  local directory=$1
  local bouncer_dir=$lab/bouncer
  mkdir "$bouncer_dir"
  # Fetch checked source on the runner. The Traefik fixture itself has no
  # internet route and reads the already restored bouncer key from a file.
  curl -qfsSL --proto '=https' --connect-timeout 10 --max-time 45 \
    "https://codeload.github.com/maxlerebourg/crowdsec-bouncer-traefik-plugin/tar.gz/$bouncer_commit" \
    -o "$lab/bouncer.tgz"
  printf '%s  %s\n' "$bouncer_sha" "$lab/bouncer.tgz" | sha256sum -c
  tar -xzf "$lab/bouncer.tgz" --strip-components=1 --no-same-owner --no-same-permissions -C "$bouncer_dir"
  cat > "$lab/guard.yml" <<'YAML'
http:
  routers:
    guard:
      rule: 'Host(`pangolin.fixture.test`) && Path(`/pabu`)'
      entryPoints: [guard]
      tls: {}
      service: tunnel
      middlewares: [crowdsec]
  services:
    tunnel:
      loadBalancer:
        servers: [{url: 'http://gerbil:18081'}]
  middlewares:
    crowdsec:
      plugin:
        pabu:
          enabled: true
          crowdsecMode: stream
          crowdsecLapiHost: 'crowdsec:8080'
          crowdsecLapiKeyFile: /fixture-key
          streamStartupBlock: true
          updateIntervalSeconds: 2
          updateMaxFailure: 3
tls:
  certificates:
    - certFile: /fixture-tls/server.pem
      keyFile: /fixture-tls/server.key
YAML
  docker create --pull=never --name "$name-guard" --network "$name-final" --network-alias crowdsec-guard \
    --user "$uid_gid" --cap-drop ALL --security-opt no-new-privileges --workdir /tmp \
    --mount "type=bind,src=$bouncer_dir,dst=/tmp/plugins-local/src/$bouncer_module,readonly" \
    --mount "type=bind,src=$lab/guard.yml,dst=/guard.yml,readonly" \
    --mount "type=bind,src=$lab/crowdsec.key,dst=/fixture-key,readonly" \
    --mount "type=bind,src=$directory/config/tls,dst=/fixture-tls,readonly" "$traefik" \
    --entrypoints.guard.address=:8443 --providers.file.filename=/guard.yml \
    --experimental.localplugins.pabu.modulename="$bouncer_module" >/dev/null
  docker network connect --alias "$host" "$name-clients" "$name-guard"
  docker start "$name-guard" >/dev/null
}
guard_request() {
  local client=$1
  shift
  docker exec "$name-$client" curl -qsS --noproxy '*' --max-time 5 --cacert /fixture-ca.pem "$@" "$origin/pabu"
}

cat > "$lab/keygen.go" <<'GO'
package main
import (
    "log"
    "os"
    "filippo.io/age"
)
func main() {
    id, err := age.GenerateHybridIdentity()
    if err != nil { log.Fatal(err) }
    if err := os.WriteFile(os.Args[1], []byte(id.String()+"\n"), 0600); err != nil { log.Fatal(err) }
    if err := os.WriteFile(os.Args[2], []byte(id.Recipient().String()+"\n"), 0600); err != nil { log.Fatal(err) }
}
GO
go run "$lab/keygen.go" "$lab/recovery" "$lab/recipient"

# The fixture runner, not the controller or operator CLI, owns this update.
# Recreate ONLY its Pangolin container; the TLS edge retains its exact ID.
phase=update-fixture-source
docker pull --quiet "$pangolin_previous" >/dev/null
update_source=$lab/update-source
update_stage=$lab/update-stage
update_candidate=$lab/update-candidate
update_rollback=$lab/update-rollback
cp -a -- "$source" "$update_source"
start_stack "$update_source" "$name-before" "$pangolin_previous"
setup_complete false
admin=rollback-fixture@fixture.test
printf 'Aa1!%s' "$(openssl rand -hex 24)" > "$lab/password"
docker exec "$name-app" pangctl set-admin-credentials --email "$admin" --password "$(cat "$lab/password")" > "$lab/update-bootstrap.log" 2>&1
setup_complete true
login

phase=update-fixture-checkpoint
snapshot_fixture "$update_source" "$update_stage" "$pangolin_previous"
"$binary" archive create --staged "$update_stage" --recipient-file "$lab/recipient" --output "$lab/pre-upgrade.age"
update_archive_sha=$(sha256sum "$lab/pre-upgrade.age" | cut -d' ' -f1)
phase=operator-sqlite-update-rehearsal
jq -n --arg container "$name-app" '{containers: [$container]}' > "$lab/update-services.json"
review_args=(rehearse-sqlite-update --isolated-local-docker --source-version 1.28.2 --target-version 1.28.3
  --manifest "$lab/update-services.json" --review-dir "$lab/update-review"
  --archive "$lab/pre-upgrade.age" --expected-sha256 "$update_archive_sha"
  --account-sha256 "$(account_digest "$update_source/config/db/db.sqlite")")
source_instance=$(docker container inspect --format '{{.Id}}' "$name-app")
approved_sha=$("$binary" "${review_args[@]}" --preview |
  jq -er --arg instance "$source_instance" 'select(.isolatedOnly and (.canApply|not) and .scope.containerId == $instance) | .reviewSha256 | select(test("^[0-9a-f]{64}$"))')
"$binary" "${review_args[@]}" --approve "$approved_sha" --identity-file "$lab/recovery" > "$lab/update-result.json"
jq -e --arg approved "$approved_sha" --arg archive "$update_archive_sha" --arg source "$pangolin_previous" --arg target "$pangolin" \
  '.reviewSha256 == $approved and .archiveSha256 == $archive and .sourceImage == $source and .targetImage == $target and .sourceBoot and .targetBoot and .rollbackBoot and .candidateUsedWorkingDatabase and .rollbackUsedFreshSnapshot and .candidateAttempted and .rollbackAttempted and .outcome == "passed" and .startedAt != null and .finishedAt != null and (.canApply|not)' "$lab/update-result.json" >/dev/null
jq -es '.[0] == .[1]' "$lab/update-result.json" "$lab/update-review/result.json" >/dev/null
if "$binary" "${review_args[@]}" --approve "$approved_sha" --identity-file "$lab/recovery" > "$lab/replay-output" 2> "$lab/replay-error"; then
  printf '%s\n' 'Unexpected success reusing the rehearsal approval.' >&2
  exit 1
fi
test ! -s "$lab/replay-output"
grep -q 'could not consume rehearsal approval' "$lab/replay-error"
test "$(docker container inspect --format '{{.Id}} {{.State.Status}}' "$name-app")" = "$source_instance running"
printf '%s\n' 'Operator command booted the candidate against the source working SQLite database and rolled back from untouched pre-upgrade bytes.'
printf '%s\n' 'One-use approval matched the exact isolated plan; replay was rejected and the enrolled container stayed running unchanged.'
phase=restore-dry-run
preview_rescue=("$binary" archive prepare-rescue --dry-run --archive "$lab/pre-upgrade.age"
  --identity-file "$lab/recovery" --expected-sha256 "$update_archive_sha")
"${preview_rescue[@]}" --destination "$update_candidate" |
  jq -e --arg digest "$update_archive_sha" '.dryRun and .destinationAbsent and (.destinationPrepared|not) and .ciphertextSHA256 == $digest and .bundleFiles > 1 and .bundleBytes > 0' >/dev/null
test ! -e "$update_candidate"
if "${preview_rescue[@]}" --destination "$update_source" >"$lab/held-rescue-preview" 2>"$lab/held-rescue-error"; then
  echo 'Dry run accepted an occupied destination.' >&2
  exit 1
fi
test ! -s "$lab/held-rescue-preview"
grep -q 'restore destination already exists' "$lab/held-rescue-error"
printf '%s\n' 'Dry run verified the genuine encrypted Pangolin backup without preparing its destination; an occupied destination was refused.'
phase=update-fixture-checkpoint
"$binary" archive prepare-rescue --archive "$lab/pre-upgrade.age" --identity-file "$lab/recovery" \
  --expected-sha256 "$update_archive_sha" --destination "$update_candidate"
cmp -s "$update_stage/config/db/db.sqlite" "$update_candidate/config/db/db.sqlite"
phase=rollback-after-candidate-write
PABU_TEST_ROLLBACK_BASELINE="$update_candidate" PABU_TEST_ROLLBACK_ARCHIVE_SHA256="$update_archive_sha" \
  PABU_TEST_ROLLBACK_ACCOUNT_SHA256="$(account_digest "$update_source/config/db/db.sqlite")" \
  go test -count=1 -v -run '^TestDockerRollbackAfterCandidateWrite$' ./internal/rescueboot
test "$(docker container inspect --format '{{.Id}} {{.State.Status}}' "$name-app")" = "$source_instance running"
cmp -s "$update_stage/config/db/db.sqlite" "$update_candidate/config/db/db.sqlite"
phase=update-fixture-checkpoint
edge_id=$(docker container inspect --format '{{.Id}}' "$name-edge")
source_image_id=$(docker container inspect --format '{{.Image}}' "$name-app")
target_image_id=$(docker image inspect --format '{{.Id}}' "$pangolin")
test "$source_image_id" != "$target_image_id"
jq -n --arg container "$name-app" --arg image "$pangolin" --arg imageId "$source_image_id" \
  '{targets:[{container:$container,expectedImageId:$imageId,targetImage:$image}]}' > "$lab/pinned-update.json"
"$binary" service-inventory --local-docker --manifest "$lab/update-services.json" > "$lab/update-observed.json"
update_sha=$("$binary" plan-update --inventory "$lab/update-observed.json" --targets "$lab/pinned-update.json" |
  jq -er 'select(.dryRun and (.canApply|not) and (.changes[0].status == "review_required")) |
    .planSha256 | select(test("^[0-9a-f]{64}$"))')
check_update=("$binary" recheck-update --local-docker --manifest "$lab/update-services.json" \
  --targets "$lab/pinned-update.json" --reviewed-sha256 "$update_sha")
"${check_update[@]}" --require-local-targets |
  jq -e --arg pin "$pangolin" --arg id "$target_image_id" \
    '.dryRun and (.canApply | not) and (.localTargets | length == 1 and .[0].image == $pin and .[0].imageId == $id)' >/dev/null
missing_pin="${pangolin%@*}@sha256:$(printf '%064d' 0)"
jq --arg image "$missing_pin" '.targets[0].targetImage = $image' "$lab/pinned-update.json" > "$lab/absent-update.json"
missing_review=$("$binary" plan-update --inventory "$lab/update-observed.json" --targets "$lab/absent-update.json" | jq -er '.planSha256')
if "$binary" recheck-update --local-docker --manifest "$lab/update-services.json" --targets "$lab/absent-update.json" \
  --reviewed-sha256 "$missing_review" --require-local-targets > "$lab/recheck-absent.json" 2> "$lab/recheck-absent.err"; then
  echo 'An absent local target was accepted.' >&2
  exit 1
fi
test ! -s "$lab/recheck-absent.json"
grep -q 'no image was pulled' "$lab/recheck-absent.err"
printf '%s\n' 'Exact reviewed target resolved locally; an absent digest was refused without pulling or changing a container.'

phase=update-fixture-upgrade
docker stop "$name-app" >/dev/null
docker rm "$name-app" >/dev/null
start_app "$update_candidate" "$name-before" "$pangolin"
wait_for_api
test "$(docker container inspect --format '{{.Image}}' "$name-app")" = "$target_image_id"
test "$(docker container inspect --format '{{.Id}}' "$name-edge")" = "$edge_id"
setup_complete true
login
# Confirm state changes on the upgraded copy, not the archived baseline.
printf 'Bb2!%s' "$(openssl rand -hex 24)" > "$lab/upgrade-password"
docker exec "$name-app" pangctl set-admin-credentials --email "$admin" --password "$(cat "$lab/upgrade-password")" > "$lab/update-credential.log" 2>&1
login "$lab/upgrade-password"
if "${check_update[@]}" >"$lab/old-review.json" 2>"$lab/old-review.log"; then
  printf '%s\n' 'The pre-upgrade review was still accepted after the container was replaced.' >&2
  exit 1
fi
test ! -s "$lab/old-review.json"
printf '%s\n' 'Isolated Pangolin 1.28.2 to 1.28.3 upgrade retained HTTPS login, changed only Pangolin, and invalidated the pre-upgrade review.'

phase=update-fixture-rollback
docker stop "$name-app" >/dev/null
docker rm "$name-app" >/dev/null
"$binary" archive prepare-rescue --archive "$lab/pre-upgrade.age" --identity-file "$lab/recovery" \
  --expected-sha256 "$update_archive_sha" --destination "$update_rollback"
cmp -s "$update_stage/config/db/db.sqlite" "$update_rollback/config/db/db.sqlite"
start_app "$update_rollback" "$name-before" "$pangolin_previous"
wait_for_api
test "$(docker container inspect --format '{{.Image}}' "$name-app")" = "$source_image_id"
test "$(docker container inspect --format '{{.Id}}' "$name-edge")" = "$edge_id"
setup_complete true
login
printf '%s\n' 'Isolated rollback restored the exact pre-upgrade SQLite backup, original HTTPS login and pinned 1.28.2 image; Traefik was never recreated.'
docker stop "$name-edge" "$name-app" >/dev/null
docker rm "$name-edge" "$name-app" >/dev/null
docker network rm "$name-before" >/dev/null

phase=source
start_stack "$source" "$name-before"
phase=read-only-service-inventory
jq -n --arg container "$name-app" '{containers: [$container]}' > "$lab/services.json"
container_id=$(docker container inspect --format '{{.Id}}' "$name-app")
image_id=$(docker container inspect --format '{{.Image}}' "$name-app")
"$binary" service-inventory --local-docker --manifest "$lab/services.json" | tee "$lab/observed-services.json" |
  jq -e --arg container "$name-app" --arg image "$pangolin" --arg imageId "$image_id" --arg containerId "$container_id" \
    '.services | length == 1 and .[0] == {container:$container,containerId:$containerId,state:"running",configuredImage:$image,imageId:$imageId}' >/dev/null
printf '%s\n' 'Read-only service inventory matched the exact enrolled container and local image ID.'
jq -n --arg app "$name-app" --arg edge "$name-edge" '{containers:[$app,$edge]}' > "$lab/service-releases.json"
mkdir -m 0700 "$lab/release-observations"
observation_path=$lab/release-observations/services.json
"$binary" discover-updates --local-docker --manifest "$lab/service-releases.json" --verify-image-pins --snapshot-output "$observation_path" |
  jq -e '(.canApply|not) and (.services | length == 2 and
    .[0].component == "Pangolin" and .[0].versionTag == "1.28.3" and
    .[1].component == "Traefik" and .[1].versionTag == "3.8.2" and
    all(.[]; .state == "running" and (.imageId | startswith("sha256:")) and .localPinState == "matched" and (.localPinDigest | test("^sha256:[0-9a-f]{64}$"))))' >/dev/null
printf '%s\n' 'Discovered both running service tags from Docker without requiring operator version input.'
test "$(stat -c %a "$observation_path")" = 600
jq -e '(.schema == 1) and (.observedAt | type == "string") and
  (.services | length == 2 and .[0].configuredTag == "1.28.3" and .[1].configuredTag == "3.8.2" and
    all(.[]; (has("imageId") or has("containerId") or has("releaseURL")) | not))' "$observation_path" >/dev/null
printf '%s\n' 'Published exact enrolled service tags from real Docker to a redacted private snapshot.'
printf '%s\n' 'Both pinned official repository digests matched Docker metadata by immutable local image ID; no images were pulled by discovery.'

phase=selective-update-preview
jq -n --arg container "$name-app" --arg image "$pangolin" --arg imageId "$image_id" \
  '{targets:[{container:$container,expectedImageId:$imageId,targetImage:$image}]}' > "$lab/update-targets.json"
"$binary" plan-update --inventory "$lab/observed-services.json" --targets "$lab/update-targets.json" |
  jq -e '.dryRun and (.canApply|not) and (has("planSha256")|not) and (.changes|length == 1 and .[0].status == "unchanged")' >/dev/null
# This deliberately nonexistent target is parse-only; no image is fetched or started.
fixture_target="docker.io/fosrl/pangolin:99.0.0@sha256:$(printf '%064d' 1)"
jq -n --arg container "$name-app" --arg image "$fixture_target" --arg imageId "$image_id" \
  '{targets:[{container:$container,expectedImageId:$imageId,targetImage:$image}]}' > "$lab/update-targets.json"
reviewed_sha=$("$binary" plan-update --inventory "$lab/observed-services.json" --targets "$lab/update-targets.json" |
  jq -er 'select(.dryRun and (.canApply|not) and (.changes[0].status == "review_required")) |
    .planSha256 | select(test("^[0-9a-f]{64}$"))')
recheck=("$binary" recheck-update --local-docker --manifest "$lab/services.json" --targets "$lab/update-targets.json")
"${recheck[@]}" --reviewed-sha256 "$reviewed_sha" |
  jq -e --arg reviewed "$reviewed_sha" '.dryRun and (.canApply|not) and .planSha256 == $reviewed' >/dev/null
if "${recheck[@]}" --reviewed-sha256 "$(printf '%064d' 0)" >"$lab/invalid-recheck.json" 2>"$lab/invalid-recheck.log"; then
  printf '%s\n' 'A mismatched review fingerprint was accepted.' >&2
  exit 1
fi
test ! -s "$lab/invalid-recheck.json"
printf '%s\n' 'Live update recheck matched the reviewed fingerprint and refused a mismatched review.'
test "$(docker container inspect --format '{{.Id}} {{.Image}}' "$name-app")" = "$container_id $image_id"
printf '%s\n' 'Selective update preview fingerprinted a proposal against the actual container and image identities without changing either.'
phase=bootstrap
setup_complete false
admin=backup-fixture@fixture.test
printf 'Aa1!%s' "$(openssl rand -hex 24)" > "$lab/password"
docker exec "$name-app" pangctl set-admin-credentials --email "$admin" --password "$(cat "$lab/password")" > "$lab/bootstrap.log" 2>&1
setup_complete true
login

phase=capture
expected_account=$(account_digest "$source/config/db/db.sqlite")
snapshot_fixture "$source" "$staged"
"$binary" archive create --staged "$staged" --recipient-file "$lab/recipient" --output "$lab/fixture.age"
expected_fixture=$(sha256sum "$lab/fixture.age" | cut -d' ' -f1)
"$binary" archive verify --archive "$lab/fixture.age" --identity-file "$lab/recovery" --expected-sha256 "$expected_fixture"

phase=standalone-boot-proof
"$binary" boot-rescue --isolated-local-docker --source-version 1.28.3 \
  --archive "$lab/fixture.age" --identity-file "$lab/recovery" \
  --expected-sha256 "$expected_fixture" --account-sha256 "$expected_account" |
  jq -e --arg archive "$expected_fixture" --arg image "$pangolin" \
    '.archiveSHA256 == $archive and .image == $image and .setupComplete and .accountPresent' >/dev/null
printf '%s\n' 'Isolated Pangolin boot proof passed with the original fixture account still present.'

phase=generated-https-rehearsal
leaf_sha=$(openssl x509 -in "$source/config/tls/server.pem" -outform DER | sha256sum | cut -d' ' -f1)
phase=operator-https-boot-check
"$binary" rehearse-https-rescue --isolated-local-docker --source-version 1.28.3 \
  --archive "$lab/fixture.age" --identity-file "$lab/recovery" --server-secret-file "$lab/server-secret" \
  --expected-sha256 "$expected_fixture" --origin "$origin" --base-domain fixture.test \
  --leaf-sha256 "$leaf_sha" --ca-file "$lab/ca.pem" --account-sha256 "$expected_account" |
  jq -e --arg archive "$expected_fixture" --arg leaf "$leaf_sha" --arg origin "$origin" \
   '.archiveSha256 == $archive and .leafSha256 == $leaf and .origin == $origin and .setupComplete and .accountPresent and (.canCutOver|not)' >/dev/null
test -z "$(docker ps -aq --filter 'label=com.docker.compose.project' --filter 'name=pabu-https-')"
test -z "$(docker network ls -q --filter 'label=com.docker.compose.project' --filter 'name=pabu-https-')"
printf '%s\n' 'Operator HTTPS rehearsal booted the stock profile, verified the pinned TLS identity and original account, and cleaned up.'
phase=generated-https-rehearsal
"$binary" prepare-https-rescue --source-version 1.28.3 --archive "$lab/fixture.age" --identity-file "$lab/recovery" \
  --server-secret-file "$lab/server-secret" --expected-sha256 "$expected_fixture" --origin "$origin" \
  --base-domain fixture.test --leaf-sha256 "$leaf_sha" --ca-file "$lab/ca.pem" --destination "$lab/https-project"
cmp -s "$source/config/tls/server.pem" "$lab/https-project/edge/tls/server.pem"
cmp -s "$staged/config/db/db.sqlite" "$lab/https-project/pangolin/config/db/db.sqlite"
compose=(docker compose -p "$https_name" -f "$lab/https-project/compose.json")
"${compose[@]}" config --format json | jq -e --arg app "$pangolin" --arg edge "$traefik" \
  '.networks.rehearsal.internal and (.services.pangolin.image == $app and .services.traefik.image == $edge)
   and ([.services[] | has("ports") or .privileged == true or has("network_mode")] | any | not)
   and ([.services[] | .volumes[] | .target] | sort == ["/app/config","/rehearsal"])' >/dev/null
"${compose[@]}" up -d --pull never --no-build >/dev/null
"${compose[@]}" exec -T pangolin sh -ec 'umask 077; cat > /tmp/rescue-ca.pem' < "$lab/ca.pem"
request_generated() {
  "${compose[@]}" exec -T pangolin curl -qfsS --max-time 5 --noproxy '*' \
    --cacert /tmp/rescue-ca.pem -H "Origin: $origin" "$@"
}
generated_ok=false
for ((attempt=0; attempt<40; attempt++)); do
  if request_generated "$origin/api/v1/auth/initial-setup-complete" 2>/dev/null |
    jq -e '.success and .data.complete == true' >/dev/null; then
    generated_ok=true
    break
  fi
  sleep 1
done
test "$generated_ok" = true
jq -n --rawfile password "$lab/password" --arg email "$admin" '{email:$email,password:$password}' |
  request_generated -H 'Content-Type: application/json' -H 'X-CSRF-Token: x-csrf-protection' \
    --data-binary @- "$origin/api/v1/auth/login" | jq -e '.success and .data == null' >/dev/null
request_generated --location --max-redirs 3 --max-filesize 1048576 "$origin/" > "$lab/generated-dashboard.html"
grep -qi '<!doctype html>' "$lab/generated-dashboard.html"
"${compose[@]}" down --timeout 6 >/dev/null
printf '%s\n' 'Generated private Pangolin and Traefik rehearsal served the dashboard and authenticated through the original trusted HTTPS origin without archived Compose.'

phase=cold-restore
docker stop "$name-edge" "$name-app" >/dev/null
docker rm "$name-edge" "$name-app" >/dev/null
docker network rm "$name-before" >/dev/null
"$binary" archive prepare-rescue --archive "$lab/fixture.age" --identity-file "$lab/recovery" --expected-sha256 "$expected_fixture" --destination "$restored"
cmp "$source/config/tls/server.pem" "$restored/config/tls/server.pem"
start_stack "$restored" "$name-after"
# Run the product readiness probe in the recovered stack's private namespace.
docker cp "$binary" "$name-app:/tmp/pabu-readiness"
staged_ipv4=$(docker inspect --format '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "$name-edge")
docker exec "$name-app" /tmp/pabu-readiness probe-staged-pangolin \
  --hostname "$host" --address "$staged_ipv4:8443" --ca-file /fixture-ca.pem
setup_complete true
login
printf '%s\n' 'Cold restored Pangolin login passed on unchanged trusted HTTPS hostname (no Gerbil, Newt or CrowdSec).'

phase=wireguard-capability
docker pull --quiet "$gerbil" >/dev/null
# Use only the container's disposable network namespace. Never load modules
# on the host or share its interfaces. Deleting the container removes the link.
docker run --rm --pull=never --network none --cap-drop ALL --cap-add NET_ADMIN \
  --security-opt no-new-privileges --entrypoint ip "$gerbil" link add dev pabu-probe type wireguard

phase=restored-gerbil-registration
start_gerbil "$name-after"
printf '%s\n' 'Gerbil obtained its WireGuard configuration from restored Pangolin.'

# A raw TCP resource needs no ACME or downloaded plugins. It still uses the
# real Pangolin Traefik configuration provider and the actual WireGuard peer.
phase=isolated-origin
docker pull --quiet "$newt" >/dev/null
docker network create --internal --subnet 172.30.238.0/28 "$name-origin" >/dev/null
marker="pabu-tunnel-$(openssl rand -hex 16)"
docker run -d --pull=never --name "$name-origin" --network "$name-origin" --ip 172.30.238.4 \
  --user "$uid_gid" --cap-drop ALL --security-opt no-new-privileges \
  -e "PABU_MARKER=$marker" --entrypoint node "$pangolin" -e \
  'require("http").createServer((req,res)=>{ if (req.url === "/pabu") res.end(process.env.PABU_MARKER); else { res.statusCode=404; res.end(); } }).listen(18080,"0.0.0.0")' >/dev/null
target_ip=$(docker inspect --format '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "$name-origin")
[[ $target_ip =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$ ]]
test "$(docker exec "$name-origin" curl -qfsS --retry 5 --retry-connrefused --max-time 2 http://127.0.0.1:18080/pabu)" = "$marker"
if docker exec "$name-app" curl -qfsS --max-time 2 "http://$target_ip:18080/pabu" >/dev/null 2>&1; then
  printf '%s\n' 'Origin was directly reachable from the Pangolin network.' >&2
  exit 1
fi

phase=site-provisioning
api() {
  request -b /tmp/fixture-session -H 'Content-Type: application/json' \
    -H 'X-CSRF-Token: x-csrf-protection' "$@"
}
api "$origin/api/v1/pick-org-defaults" | jq -ce \
  '.data | {name:"PABU tunnel fixture",orgId:"pabu-fixture",subnet,utilitySubnet}' |
  api -X PUT --data-binary @- "$origin/api/v1/org" | jq -e '.success' >/dev/null
printf '%s' '{"name":"PABU Newt site","type":"newt"}' |
  api -X PUT --data-binary @- "$origin/api/v1/org/pabu-fixture/site" > "$lab/site.json"
site_id=$(jq -er '.data.siteId | numbers | select(. > 0)' "$lab/site.json")
newt_id=$(jq -er '.data.newtId | strings | select(test("^[a-z0-9]+$"))' "$lab/site.json")
jq -er '.data | select((.newtId|test("^[a-z0-9]+$")) and (.secret|test("^[a-z0-9]+$"))) | "NEWT_ID=" + .newtId, "NEWT_SECRET=" + .secret' "$lab/site.json" > "$lab/newt.env"
printf 'PANGOLIN_ENDPOINT=%s\nSSL_CERT_FILE=/fixture-ca.pem\nHOME=/fixture-home\n' "$origin" >> "$lab/newt.env"
mkdir "$lab/newt-home"
resource_id=$(printf '%s' '{"name":"PABU private origin","mode":"tcp","proxyPort":18081}' |
  api -X PUT --data-binary @- "$origin/api/v1/org/pabu-fixture/resource" |
  jq -er '.data.resourceId | numbers | select(. > 0)')
jq -n --argjson siteId "$site_id" --arg ip "$target_ip" '{siteId:$siteId,ip:$ip,mode:"tcp",port:18080}' |
  api -X PUT --data-binary @- "$origin/api/v1/resource/$resource_id/target" |
  jq -e '.success and (.data.internalPort > 0)' >/dev/null

phase=newt-traffic
start_newt "$name-after"
start_tunnel_edge
wait_for_tunnel

phase=crowdsec-source
docker network create --internal --subnet 172.29.237.0/28 "$name-clients" >/dev/null
for client in allow deny; do
  client_ip=172.29.237.5
  if [[ $client == deny ]]; then client_ip=172.29.237.4; fi
  docker run -d --pull=never --name "$name-$client" --network "$name-clients" --ip "$client_ip" \
    --user "$uid_gid" --cap-drop ALL --security-opt no-new-privileges \
    --mount "type=bind,src=$lab/ca.pem,dst=/fixture-ca.pem,readonly" \
    --entrypoint /bin/sleep "$pangolin" infinity >/dev/null
done
docker pull --quiet "$crowdsec" >/dev/null
start_crowdsec "$name-after" "$name-cs-source"
docker exec "$name-crowdsec" cscli bouncers add pabu-remediator -o raw > "$lab/crowdsec.key"
test -s "$lab/crowdsec.key"
old_decision=$(docker inspect --format '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "$name-deny")
[[ $old_decision =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$ ]]
docker exec "$name-crowdsec" cscli decisions add --ip "$old_decision" --duration 20m >/dev/null
has_decision "$old_decision"

phase=tunnel-capture
tunnel_stage=$lab/tunnel-staged
final=$lab/tunnel-restored
snapshot_fixture "$restored" "$tunnel_stage"
docker exec "$name-gerbil" cat /run/pabu-gerbil.key > "$tunnel_stage/gerbil.key"
chmod 600 "$tunnel_stage/gerbil.key"
test -s "$tunnel_stage/gerbil.key"
relay_public_key=$(docker exec "$name-gerbil" wg show wg0 public-key)
test -n "$relay_public_key"
"$binary" archive create --staged "$tunnel_stage" --recipient-file "$lab/recipient" --output "$lab/transport-only.age"
expected_transport=$(sha256sum "$lab/transport-only.age" | cut -d' ' -f1)
# This fixture uses a cleanly stopped SQLite engine, not a hot file copy.
docker stop "$name-crowdsec" >/dev/null
crowd_files=(etc/config.yaml etc/local_api_credentials.yaml etc/profiles.yaml data/crowdsec.db)
mkdir "$tunnel_stage/crowdsec"
crowdsec_volume_io "$name-cs-source" '
  cd /snapshot
  [ ! -s data/crowdsec.db-wal ] && [ ! -s data/crowdsec.db-journal ] && [ -s data/crowdsec.db ] || exit 1
  for item; do [ -f "$item" ] && [ ! -L "$item" ] || exit 1; done
  tar -cf - "$@"
' crowdsec "${crowd_files[@]}" | tar --no-same-owner --no-same-permissions -xf - -C "$tunnel_stage/crowdsec"
docker rm "$name-crowdsec" >/dev/null
"$binary" archive create --staged "$tunnel_stage" --recipient-file "$lab/recipient" --output "$lab/tunnel.age"
expected_tunnel=$(sha256sum "$lab/tunnel.age" | cut -d' ' -f1)
"$binary" archive verify --archive "$lab/tunnel.age" --identity-file "$lab/recovery" --expected-sha256 "$expected_tunnel"

phase=operator-gerbil-identity-rehearsal
"$binary" rehearse-https-rescue --isolated-local-docker --source-version 1.28.3 \
  --archive "$lab/tunnel.age" --identity-file "$lab/recovery" --server-secret-file "$lab/server-secret" \
  --expected-sha256 "$expected_tunnel" --origin "$origin" --base-domain fixture.test \
  --leaf-sha256 "$leaf_sha" --ca-file "$lab/ca.pem" --account-sha256 "$expected_account" \
  --relay-hostname "$relay" --relay-public-key "$relay_public_key" |
  jq -e --arg archive "$expected_tunnel" '.archiveSha256 == $archive and .setupComplete and .accountPresent and .relayVerified and (.canCutOver|not)' >/dev/null
test -z "$(docker ps -aq --filter 'label=com.docker.compose.project' --filter 'name=pabu-https-')"
printf '%s\n' 'Generated operator rehearsal booted pinned Gerbil with the original WireGuard identity and no published ports.'

phase=newt-negative
docker stop "$name-newt" >/dev/null
test "$(docker exec "$name-origin" curl -qfsS --max-time 2 http://127.0.0.1:18080/pabu)" = "$marker"
if docker exec "$name-app" curl -qfsS --max-time 3 http://gerbil:18081/pabu >/dev/null 2>&1; then
  printf '%s\n' 'Tunnel traffic unexpectedly succeeded after Newt stopped.' >&2
  exit 1
fi
printf '%s\n' 'The origin responded through Pangolin-managed Traefik, Gerbil and Newt; direct access and the stopped-Newt request both failed.'

phase=tunnel-cold-restore
# The remote origin and its existing Newt credentials and local state stay
# independent. The entire old gateway and its network are removed first.
docker rm "$name-newt" >/dev/null
docker stop "$name-tunnel-edge" "$name-gerbil" "$name-edge" "$name-app" >/dev/null
docker rm "$name-tunnel-edge" "$name-gerbil" "$name-edge" "$name-app" >/dev/null
docker network rm "$name-after" >/dev/null
"$binary" archive prepare-rescue --archive "$lab/tunnel.age" --identity-file "$lab/recovery" --expected-sha256 "$expected_tunnel" --destination "$final"
cmp -s "$tunnel_stage/config/tls/server.pem" "$final/config/tls/server.pem"
cmp -s "$tunnel_stage/gerbil.key" "$final/gerbil.key"
start_stack "$final" "$name-final"
setup_complete true
login
api "$origin/api/v1/site/$site_id" | jq -e --arg id "$newt_id" \
  '.success and .data.type == "newt" and .data.newtId == $id' >/dev/null
phase=restored-relay-identity
start_gerbil "$name-final" "$final/gerbil.key"
test "$(docker exec "$name-gerbil" wg show wg0 public-key)" = "$relay_public_key"
phase=existing-newt-reconnect
start_newt "$name-final"
start_tunnel_edge
wait_for_tunnel
printf '%s\n' 'Cold recovery retained the Gerbil key and original Newt site, and restored trusted HTTPS login and the pre-backup tunnel route without re-enrollment.'

phase=crowdsec-cold-restore
cmp -s "$tunnel_stage/crowdsec/data/crowdsec.db" "$final/crowdsec/data/crowdsec.db"
# The image's stock ancillary config is immutable. Seed it before the archive
# overrides its exact config, local credentials, profiles, and database.
# Startup skips the stock copy when restored local credentials already exist.
tar -C "$final/crowdsec" -cf - "${crowd_files[@]}" |
  crowdsec_volume_io "$name-cs-final" '
    umask 077
    rsync -a --ignore-existing /staging/etc/crowdsec/ /snapshot/etc/
    tar --no-same-owner -xf - -C /snapshot
  '
phase=crowdsec-restored-readiness
start_crowdsec "$name-final" "$name-cs-final"
phase=crowdsec-restored-decision
has_decision "$old_decision"
phase=crowdsec-invalid-key
bad_status=$(docker exec "$name-app" curl -qsS --noproxy '*' --max-time 5 -o /dev/null -w '%{http_code}' \
  -H 'X-Api-Key: unknown-fixture-key' 'http://crowdsec:8080/v1/decisions/stream?startup=true')
[[ $bad_status == 401 || $bad_status == 403 ]]
phase=crowdsec-fresh-decision
fresh_decision=192.0.2.58
docker exec "$name-crowdsec" cscli decisions add --ip "$fresh_decision" --duration 20m >/dev/null
has_decision "$fresh_decision"
printf '%s\n' 'Recovered CrowdSec accepted its original bouncer key, rejected a wrong key and returned both the restored and a newly added decision. HTTP enforcement is a separate check.'

phase=restored-crowdsec-enforcement
start_guard "$final"
allowed=false
for ((attempt=0; attempt<40; attempt++)); do
  if [[ $(guard_request allow -f 2>/dev/null || true) == "$marker" ]]; then
    allowed=true
    break
  fi
  [[ $(docker inspect --format '{{.State.Running}}' "$name-guard") == true ]] || break
  sleep 1
done
test "$allowed" = true
test "$(guard_request deny -o /dev/null -w '%{http_code}')" = 403

phase=crowdsec-fresh-poll
previously_allowed=$(docker inspect --format '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "$name-allow")
[[ $previously_allowed =~ ^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$ ]]
docker exec "$name-crowdsec" cscli decisions add --ip "$previously_allowed" --duration 20m >/dev/null
changed=false
for ((attempt=0; attempt<25; attempt++)); do
  if [[ $(guard_request allow -o /dev/null -w '%{http_code}' 2>/dev/null || true) == 403 ]]; then
    changed=true
    break
  fi
  sleep 1
done
test "$changed" = true
# A third unlisted source still succeeds, so the two denies are not merely
# the bouncer's startup or outage policy rejecting everyone.
test "$(docker exec "$name-app" curl -qfsS --noproxy '*' --max-time 5 --cacert /fixture-ca.pem \
  --connect-to "$host:8443:crowdsec-guard:8443" "$origin/pabu")" = "$marker"
printf '%s\n' 'Recovered CrowdSec enforced the archived deny on the trusted HTTPS Newt route, admitted unlisted traffic and applied a fresh decision without blocking an unlisted client.'

phase=operator-newt-tunnel-rehearsal
# Free the fixture's fixed marker subnet before testing the product-generated
# sandbox. The recovered stack itself is never used as the marker target.
docker stop "$name-newt" "$name-origin" "$name-guard" "$name-allow" "$name-deny" >/dev/null
docker rm "$name-newt" "$name-origin" "$name-guard" "$name-allow" "$name-deny" >/dev/null
docker network rm "$name-origin" "$name-clients" >/dev/null
jq -ce '.data | {id:.newtId, secret:.secret}' "$lab/site.json" > "$lab/private-newt.json"
jq -nce --rawfile key "$lab/crowdsec.key" --arg deny "$old_decision"   '{bouncerKey:($key|rtrimstr("\n")),deniedIp:$deny,unlistedIp:"172.29.237.5"}' > "$lab/private-crowdsec.json"
openssl genpkey -algorithm ED25519 -out "$lab/receipt-key.pem"
openssl pkey -in "$lab/receipt-key.pem" -pubout -out "$lab/receipt-pub.pem"
issued=$(date +%s)
jq -nce --arg nonce "$(openssl rand -hex 32)" --arg scope "$(openssl rand -hex 32)" \
  --arg archive "$expected_tunnel" --argjson issued "$issued" --argjson expires "$((issued+600))" \
  '{nonce:$nonce,scope:$scope,archiveSha256:$archive,issuedAt:$issued,expiresAt:$expires}' > "$lab/receipt-challenge.json"
"$binary" rehearse-https-rescue --isolated-local-docker --source-version 1.28.3 \
  --archive "$lab/tunnel.age" --identity-file "$lab/recovery" --server-secret-file "$lab/server-secret" \
  --expected-sha256 "$expected_tunnel" --origin "$origin" --base-domain fixture.test \
  --leaf-sha256 "$leaf_sha" --ca-file "$lab/ca.pem" --account-sha256 "$expected_account" \
  --relay-hostname "$relay" --relay-public-key "$relay_public_key" --newt-fixture-file "$lab/private-newt.json" \
  --crowdsec-fixture-file "$lab/private-crowdsec.json" --crowdsec-bouncer-source "$lab/bouncer.tgz" \
  --receipt-challenge-file "$lab/receipt-challenge.json" --receipt-signing-key-file "$lab/receipt-key.pem" > "$lab/receipt-report.json"
jq -e --arg archive "$expected_tunnel" --slurpfile challenge "$lab/receipt-challenge.json" \
  '.archiveSha256 == $archive and .setupComplete and .accountPresent and .relayVerified and .tunnelVerified and .crowdSecDecisionsVerified and .crowdSecHTTPVerified and .crowdSecLifecycleVerified and (.canCutOver|not) and (.receipt.challenge == $challenge[0]) and (.receipt.profile == "pabu-isolated-https-gerbil-newt-crowdsec-v1") and (.receipt.completedAt >= $challenge[0].issuedAt and .receipt.completedAt < $challenge[0].expiresAt) and (.receipt.signature | test("^[0-9a-f]{128}$"))' "$lab/receipt-report.json" >/dev/null
verify_operator_receipt() {
  local report=$1
  jq -r '.receipt.signature' "$report" | python3 -c 'import sys; sys.stdout.buffer.write(bytes.fromhex(sys.stdin.read()))' > "$lab/receipt.sig"
  {
    if jq -e '.receipt.challenge.stageJobId' "$report" >/dev/null; then
      printf 'pabu:isolated-rescue-stage-receipt:v2\0'
    else
      printf 'pabu:isolated-rescue-receipt:v1\0'
    fi
    jq -cj '.receipt | .signature = ""' "$report"
  } > "$lab/receipt.message"
  openssl pkeyutl -verify -rawin -pubin -inkey "$lab/receipt-pub.pem" \
    -in "$lab/receipt.message" -sigfile "$lab/receipt.sig" >/dev/null
}
verify_operator_receipt "$lab/receipt-report.json"
printf '%s\n' 'OpenSSL independently verified the isolated Quick Rescue receipt for the expected challenge and archive.'

phase=operator-no-crowdsec-receipt
issued=$(date +%s)
jq -nce --arg nonce "$(openssl rand -hex 32)" --arg scope "$(openssl rand -hex 32)" \
  --arg archive "$expected_transport" --argjson issued "$issued" --argjson expires "$((issued+600))" \
  '{nonce:$nonce,scope:$scope,archiveSha256:$archive,issuedAt:$issued,expiresAt:$expires,profile:"pabu-isolated-https-gerbil-newt-no-crowdsec-v1"}' > "$lab/transport-challenge.json"
transport_args=(rehearse-https-rescue --isolated-local-docker --source-version 1.28.3
  --identity-file "$lab/recovery" --server-secret-file "$lab/server-secret" --origin "$origin" --base-domain fixture.test
  --leaf-sha256 "$leaf_sha" --ca-file "$lab/ca.pem" --account-sha256 "$expected_account"
  --relay-hostname "$relay" --relay-public-key "$relay_public_key" --newt-fixture-file "$lab/private-newt.json"
  --receipt-signing-key-file "$lab/receipt-key.pem")
"$binary" "${transport_args[@]}" --archive "$lab/transport-only.age" --expected-sha256 "$expected_transport" \
  --receipt-challenge-file "$lab/transport-challenge.json" > "$lab/transport-report.json"
jq -e --slurpfile challenge "$lab/transport-challenge.json" \
  '.archiveSha256 == $challenge[0].archiveSha256 and .setupComplete and .accountPresent and .relayVerified and
    .tunnelVerified and .noCrowdSecStateVerified and (has("crowdSecHTTPVerified")|not) and (.canCutOver|not) and
    .receipt.challenge == $challenge[0] and .receipt.profile == $challenge[0].profile' "$lab/transport-report.json" >/dev/null
verify_operator_receipt "$lab/transport-report.json"
jq -ce --arg digest "$expected_tunnel" '.archiveSha256 = $digest' "$lab/transport-challenge.json" > "$lab/wrong-transport-challenge.json"
if "$binary" "${transport_args[@]}" --archive "$lab/tunnel.age" --expected-sha256 "$expected_tunnel" \
    --receipt-challenge-file "$lab/wrong-transport-challenge.json" > "$lab/wrong-transport-result" 2>"$lab/wrong-transport-error"; then
  printf '%s\n' 'A CrowdSec archive was accepted for the no-CrowdSec profile.' >&2
  exit 1
fi
test ! -s "$lab/wrong-transport-result"
grep -q 'CrowdSec state is present' "$lab/wrong-transport-error"
printf '%s\n' 'OpenSSL independently verified the no-CrowdSec Quick Rescue receipt; the same profile refused an archive containing CrowdSec state.'

phase=operator-approved-stage-rehearsal
mkdir -m700 "$lab/approved-vault" "$lab/approved-staging" "$lab/approved-journal"
cp "$lab/transport-only.age" "$lab/approved-vault/transport.age"
chmod 0600 "$lab/approved-vault/transport.age"
jq -nce --arg vault "$lab/approved-vault" --arg stage "$lab/approved-staging" \
  --arg journal "$lab/approved-journal" --arg identity "$lab/recovery" \
  '{destinationId:"isolated-restore",profile:"without-crowdsec",vault:$vault,restoreRoot:$stage,journalRoot:$journal,identityFile:$identity}' \
  > "$lab/approved-enrollment.json"
stage_args=(--enrollment "$lab/approved-enrollment.json" --job approved-transport --backup transport --sha256 "$expected_transport")
"$binary" stage-enrolled-rescue "${stage_args[@]}" --preview > "$lab/stage-review.json"
stage_review=$(jq -er '.reviewSha256' "$lab/stage-review.json")
"$binary" stage-enrolled-rescue "${stage_args[@]}" --approve "$stage_review" > "$lab/stage-result.json"
"$binary" verify-enrolled-rescue "${stage_args[@]}" --review "$stage_review" > "$lab/staged-match.json"
jq -e --slurpfile review "$lab/stage-review.json" \
  '.stageReview == $review[0] and .stagedCopyMatches and (.servicesVerified|not)' "$lab/staged-match.json" >/dev/null
issued=$(date +%s)
jq -nce --arg nonce "$(openssl rand -hex 32)" --arg scope "$(openssl rand -hex 32)" \
  --arg archive "$expected_transport" --arg review "$stage_review" --argjson issued "$issued" --argjson expires "$((issued+600))" \
  '{nonce:$nonce,scope:$scope,archiveSha256:$archive,issuedAt:$issued,expiresAt:$expires,profile:"pabu-isolated-https-gerbil-newt-no-crowdsec-v1",stageJobId:"approved-transport",stageReviewSha256:$review}' \
  > "$lab/staged-boot-challenge.json"
"$binary" "${transport_args[@]}" --archive "$lab/transport-only.age" --expected-sha256 "$expected_transport" \
  --stage-enrollment "$lab/approved-enrollment.json" --stage-job approved-transport --stage-backup transport --stage-review "$stage_review" \
  --receipt-challenge-file "$lab/staged-boot-challenge.json" > "$lab/staged-boot.json"
jq -e --slurpfile review "$lab/stage-review.json" --slurpfile challenge "$lab/staged-boot-challenge.json" \
  '.stageReview == $review[0] and .stagedCopyMatches and .setupComplete and .accountPresent and .relayVerified and
    .tunnelVerified and .noCrowdSecStateVerified and (.canCutOver|not) and .receipt.challenge == $challenge[0]' "$lab/staged-boot.json" >/dev/null
verify_operator_receipt "$lab/staged-boot.json"
printf '%s\n' 'OpenSSL verified the job-bound receipt after the pinned isolated service and route checks.'

test -z "$(docker ps -aq --filter 'label=com.docker.compose.project' --filter 'name=pabu-https-')"
printf '%s\n' 'Operator rehearsal verified the exact isolated marker through the existing Newt identity; direct access and the stopped-Newt path failed.'
printf '%s\n' 'Operator rehearsal verified an archived CrowdSec decision and original bouncer authentication in the generated isolated stack.'
printf '%s\n' 'The generated HTTPS guard returned 403 to the archived banned client while the unlisted client received the exact Newt marker.'
printf '%s\n' 'The generated HTTPS guard enforced and removed a fresh ban, failed closed on a stale decision stream and recovered control traffic.'
