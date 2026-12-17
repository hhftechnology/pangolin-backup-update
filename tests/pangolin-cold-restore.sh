#!/usr/bin/env bash
# Run from the repository root on a disposable Linux Docker runner as an
# unprivileged host user. No host ports, host network,
# Docker socket mounts, real domains, or external credentials.
set -euo pipefail
umask 077

pangolin='docker.io/fosrl/pangolin:1.28.3@sha256:4c584321065bf8b3be177a30592f91e28e088c50ea5b2e3649438c463a13edc3'
traefik='docker.io/library/traefik:3.8.2@sha256:941d9c397e4e3a22376d0c7d188c441375f42ff6314330a67ab9ea5a21c32968'
gerbil='docker.io/fosrl/gerbil:1.6.1@sha256:03f61662b13d711e2c5f54238deaafe898a718d72dcec38cf0041ad4b932d9d2'
docker info --format '{{.OSType}}' | grep -qx linux
test "$(id -u)" != 0
binary=${1:?usage: bash tests/pangolin-cold-restore.sh /absolute/path/to/pangolin-backup}
test "${binary:0:1}" = / && test -x "$binary"
lab=$(mktemp -d /tmp/pabu-cold.XXXXXXXX)
name=${lab##*/}
uid_gid="$(id -u):$(id -g)"
host=pangolin.fixture.test
origin=https://$host:8443
source=$lab/source
staged=$lab/staged
restored=$lab/restored
phase=prepare
cleanup() {
  rc=$?
  trap - EXIT
  if (( rc != 0 )); then
    printf 'Cold restore did not pass; phase: %s\n' "$phase" >&2
    docker inspect --format '{{.Name}} {{.State.Status}} exit={{.State.ExitCode}}' "$name-app" "$name-edge" "$name-gerbil" 2>/dev/null || true
    # Never emit raw logs: the first clean boot can print a setup token.
    for service in "$name-app" "$name-edge" "$name-gerbil"; do
      markers=$(docker logs --tail 100 "$service" 2>&1 | grep -Eo \
        'EACCES|EPERM|ENOENT|EADDRINUSE|ECONNREFUSED|SQLITE_[A-Z_]+|MODULE_NOT_FOUND|Cannot find module|Invalid configuration file|Permission denied|Read-only file system|[Uu]nknown field|Failed to start|Failed to fetch|command not found|Operation not permitted|Operation not supported|invalid CIDR|/app/([a-zA-Z0-9_.-]+/){0,5}[a-zA-Z0-9_.-]+' | sort -u || true)
      printf '%s startup markers: %s\n' "$service" "${markers:-none}" >&2
    done
  fi
  docker rm -f "$name-gerbil" "$name-edge" "$name-app" >/dev/null 2>&1 || true
  docker network rm "$name-before" "$name-after" >/dev/null 2>&1 || true
  rm -rf -- "$lab"
  exit "$rc"
}
trap cleanup EXIT
trap 'exit 130' INT TERM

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

cat > "$source/config/config.yml" <<YAML
# Pangolin 1.28.3 validates this endpoint even with no Gerbil service.
gerbil:
  base_endpoint: "$host"
app:
  dashboard_url: "$origin"
  telemetry:
    anonymous_usage: false
domains:
  fixture:
    base_domain: "fixture.test"
server:
  secret: "$(openssl rand -hex 32)"
  cors:
    origins: ["$origin"]
    credentials: true
flags:
  require_email_verification: false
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
start_stack() {
  local directory=$1 network=$2
  docker network create --internal "$network" >/dev/null
  docker run -d --pull=never --name "$name-app" --network "$network" --network-alias pangolin \
    --user "$uid_gid" --cap-drop ALL --security-opt no-new-privileges \
    --mount "type=bind,src=$directory/config,dst=/app/config" \
    --mount "type=bind,src=$lab/ca.pem,dst=/fixture-ca.pem,readonly" \
    -e HOME=/tmp -e NEXT_TELEMETRY_DISABLED=1 "$pangolin" >/dev/null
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
  jq -n --rawfile password "$lab/password" --arg email "$admin" '{email:$email,password:$password}' |
    request -D /tmp/fixture-login-headers -H 'Content-Type: application/json' \
      -H 'X-CSRF-Token: x-csrf-protection' --data-binary @- "$origin/api/v1/auth/login" |
    jq -e '.success and .data == null' >/dev/null
  docker exec "$name-app" grep -qi '^set-cookie:' /tmp/fixture-login-headers
}

phase=source
start_stack "$source" "$name-before"
phase=bootstrap
setup_complete false
admin=backup-fixture@fixture.test
printf 'Aa1!%s' "$(openssl rand -hex 24)" > "$lab/password"
docker exec "$name-app" pangctl set-admin-credentials --email "$admin" --password "$(cat "$lab/password")" > "$lab/bootstrap.log" 2>&1
setup_complete true
login

phase=capture
"$binary" stage-pangolin-sqlite --compose-dir "$source" --new-stage "$staged"
cp "$source/config/config.yml" "$source/config/edge.yml" "$staged/config/"
cp -r "$source/config/tls" "$staged/config/tls"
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
"$binary" archive create --staged "$staged" --recipient-file "$lab/recipient" --output "$lab/fixture.age"
"$binary" archive verify --archive "$lab/fixture.age" --identity-file "$lab/recovery"

phase=cold-restore
docker stop "$name-edge" "$name-app" >/dev/null
docker rm "$name-edge" "$name-app" >/dev/null
docker network rm "$name-before" >/dev/null
"$binary" archive restore --archive "$lab/fixture.age" --identity-file "$lab/recovery" --destination "$restored"
cmp "$source/config/tls/server.pem" "$restored/config/tls/server.pem"
start_stack "$restored" "$name-after"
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
docker run -d --pull=never --name "$name-gerbil" --network "$name-after" --network-alias gerbil \
  --cap-drop ALL --cap-add NET_ADMIN --security-opt no-new-privileges \
  --tmpfs /run:rw,noexec,nosuid,nodev,mode=0700,size=1m "$gerbil" \
  --reachableAt=http://gerbil:3004 --generateAndSaveKeyTo=/run/pabu-gerbil.key \
  --remoteConfig=http://pangolin:3001/api/v1/ >/dev/null
for ((attempt=0; attempt<30; attempt++)); do
  if [[ $(docker exec "$name-gerbil" wg show wg0 listen-port 2>/dev/null || true) == 51820 ]]; then
    printf '%s\n' 'Gerbil obtained its WireGuard configuration from restored Pangolin (no peer or traffic tested).'
    exit 0
  fi
  [[ $(docker inspect --format '{{.State.Running}}' "$name-gerbil") == true ]] || break
  sleep 1
done
exit 1
