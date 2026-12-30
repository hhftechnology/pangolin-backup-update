#!/usr/bin/env bash
# Run against a disposable Debian/Ubuntu image with python3, sudo, openssh-server,
# openssh-client, passwd, util-linux and coreutils installed. No host socket or
# writable host path is mounted. The helper is a checksum-listed dev artifact.
set -euo pipefail
if [[ $# != 3 ]]; then
  echo "Usage: $0 TEST_IMAGE ARTIFACT_DIRECTORY DEV_VERSION" >&2
  exit 2
fi
image=$1
artifacts=$(realpath "$2")
version=$3
root=$(cd "$(dirname "$0")/.." && pwd)
[[ $version == dev-* && -f $artifacts/SHA256SUMS.txt ]] || exit 2
for mode in safe unsafe existing; do
  docker run --rm -i --network none \
    --mount "type=bind,source=$root/setup_backup_update_manager.sh,target=/lab/setup.sh,readonly" \
    --mount "type=bind,source=$artifacts,target=/lab/artifacts,readonly" \
    "$image" bash -s -- "$mode" "$version" <<'FIXTURE'
set -euo pipefail
test ! -e /var/run/docker.sock
mkdir -p /opt/pangolin/config/db /run/sshd
printf 'services:\n  pangolin:\n    image: alpine:3.23\n' > /opt/pangolin/docker-compose.yml
python3 -I -c 'import sqlite3; d=sqlite3.connect("/opt/pangolin/config/db/db.sqlite"); d.execute("create table marker (x int)"); d.commit(); d.close()'
ssh-keygen -A >/dev/null
ssh-keygen -qt ed25519 -N '' -f /tmp/controller-key
pub=$(awk '{print $1" "$2}' /tmp/controller-key.pub)
case "$1" in
  unsafe) printf 'ALL ALL=(root) NOPASSWD: /bin/false\n' >/etc/sudoers.d/lab-unsafe; chmod 440 /etc/sudoers.d/lab-unsafe;;
  existing) useradd pabu;;
esac
set +e
out=$(bash /lab/setup.sh --enroll --public-key "$pub" --version "$2" --local-artifacts /lab/artifacts --image pabu-test:dev --yes 2>&1)
rc=$?
set -e
case "$1" in
  safe) test "$rc" -eq 0; test -f /var/lib/pabu-quickstart-host/home/.ssh/authorized_keys; echo 'PASS: fresh source enrolled only after exact sudo policy';;
  unsafe) test "$rc" -ne 0; grep -Fq 'Unexpected effective sudo policy' <<< "$out"; test ! -e /var/lib/pabu-quickstart-host/home/.ssh/authorized_keys; echo 'PASS: extra global sudo grant refused before key authorization';;
  existing) test "$rc" -ne 0; grep -Fq 'existing pabu account/helper' <<< "$out"; test ! -e /usr/local/libexec/pabu-host; echo 'PASS: existing account not adopted';;
esac
FIXTURE
done
