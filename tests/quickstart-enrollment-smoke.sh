#!/usr/bin/env bash
# Run against a disposable Debian/Ubuntu image with python3, sudo, openssh-server,
# openssh-client, passwd, util-linux, coreutils, curl and openssl installed. No
# host socket or writable host path is mounted, and the network is off. The
# helper is a checksum-listed dev artifact built to report DEV_VERSION, with
# next/ holding the same helper built as DEV_VERSION-next. Each case runs in a
# fresh container; the same-host and controller cases use test doubles for
# Docker and the controller API (tests/quickstart-fake) and the container's
# own sshd, so the install and upgrade run end to end.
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
for mode in safe unsafe existing incomplete enroll-upgrade same-host-upgrade controller; do
  docker run --rm --network none -e PABU_DISPOSABLE_FIXTURE=1 \
    --mount "type=bind,source=$root/setup_backup_update_manager.sh,target=/lab/setup.sh,readonly" \
    --mount "type=bind,source=$root/tests/quickstart-fixture.sh,target=/lab/fixture.sh,readonly" \
    --mount "type=bind,source=$root/tests/quickstart-fake,target=/lab/fake,readonly" \
    --mount "type=bind,source=$artifacts,target=/lab/artifacts,readonly" \
    "$image" bash /lab/fixture.sh "$mode" "$version"
done
