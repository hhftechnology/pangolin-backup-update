#!/usr/bin/env bash
# One guided-installer case, run as root inside a disposable Debian/Ubuntu
# container by quickstart-enrollment-smoke.sh. It creates a pabu account, sudo
# rules and /opt/pangolin, so it refuses to run anywhere it was not asked to.
set -euo pipefail
[[ $EUID == 0 && ${PABU_DISPOSABLE_FIXTURE:-} == 1 && $# == 2 ]] || {
  echo 'Usage (disposable container only): PABU_DISPOSABLE_FIXTURE=1 quickstart-fixture.sh MODE DEV_VERSION' >&2
  exit 2
}
mode=$1 version=$2 lab=${PABU_LAB:-/lab}
next="$version-next"
setup="$lab/setup.sh"
test ! -e /var/run/docker.sock
mkdir -p /opt/pangolin/config/db /run/sshd
printf 'services:\n  pangolin:\n    image: alpine:3.23\n' > /opt/pangolin/docker-compose.yml
printf 'app:\n  dashboard_url: https://pangolin.example\n' > /opt/pangolin/config/config.yml
python3 -I -c 'import sqlite3; d=sqlite3.connect("/opt/pangolin/config/db/db.sqlite"); d.execute("create table if not exists marker (x int)"); d.commit(); d.close()'
ssh-keygen -A >/dev/null
case $(uname -m) in x86_64) arch=amd64;; aarch64|arm64) arch=arm64;; esac
helper_file=pabu-host-linux-$arch
target=/usr/local/libexec/pabu-host
marker=/var/lib/pabu-quickstart-host/plan

out='' rc=0
run() { set +e; out=$(bash "$setup" "$@" 2>&1); rc=$?; set -e; }
fail() { printf 'FAIL (%s): %s\n%s\n' "$mode" "$1" "$out" >&2; exit 1; }
expect_ok() { run "$@"; [[ $rc == 0 ]] || fail "expected success: $*"; }
expect_refused() {
  local want=$1; shift
  run "$@"
  if [[ $rc == 0 ]] || ! grep -Fq -- "$want" <<< "$out"; then fail "expected refusal '$want': $*"; fi
}
release=(--local-artifacts "$lab/artifacts" --image pabu-test:dev)
# A second dev release whose helper differs by a few appended bytes, which a
# static Go binary ignores, so the replacement is visible and still runs.
make_next() {
  next_dir=$(mktemp -d)
  cp "$lab/artifacts/$helper_file" "$next_dir/"
  printf '\n# next release\n' >> "$next_dir/$helper_file"
  (cd "$next_dir" && sha256sum "./$helper_file" > SHA256SUMS.txt)
  upgraded=(--local-artifacts "$next_dir" --image pabu-test:next)
}
probe() { [[ $(runuser -u pabu -- sudo -n "$target" root sqlite-probe /opt/pangolin) == ready ]] || fail 'helper probe failed'; }
# A refused upgrade must leave every installed piece exactly as it was.
state() { sha256sum "$target" "$marker" "$@" 2>/dev/null; [[ ! -f /run/pabu-fake/running-image ]] || cat /run/pabu-fake/running-image; }
refused_unchanged() {
  local want=$1 before; shift
  before=$(state "${watched[@]}")
  expect_refused "$want" "$@"
  [[ $(state "${watched[@]}") == "$before" ]] || fail "refusal '$want' changed the installation"
}

ssh-keygen -qt ed25519 -N '' -f /tmp/controller-key
pub=$(awk '{print $1" "$2}' /tmp/controller-key.pub)
case $mode in
  safe)
    expect_ok --enroll --public-key "$pub" --version "$version" "${release[@]}" --yes
    test -f /var/lib/pabu-quickstart-host/home/.ssh/authorized_keys
    echo 'PASS: fresh source enrolled only after exact sudo policy';;
  unsafe)
    printf 'ALL ALL=(root) NOPASSWD: /bin/false\n' > /etc/sudoers.d/lab-unsafe
    chmod 440 /etc/sudoers.d/lab-unsafe
    expect_refused 'Unexpected effective sudo policy' --enroll --public-key "$pub" --version "$version" "${release[@]}" --yes
    test ! -e /var/lib/pabu-quickstart-host/home/.ssh/authorized_keys
    echo 'PASS: extra global sudo grant refused before key authorization';;
  incomplete)
    # A stack without the files a backup copies is refused before any change.
    mv /opt/pangolin/config/config.yml /tmp/config.yml
    expect_refused '/opt/pangolin/config/config.yml was not found' --enroll --public-key "$pub" --version "$version" "${release[@]}" --yes
    ln -s /tmp/config.yml /opt/pangolin/config/config.yml
    expect_refused '/opt/pangolin/config/config.yml is a symbolic link' --enroll --public-key "$pub" --version "$version" "${release[@]}" --yes
    rm /opt/pangolin/config/config.yml
    printf 'not a database\n' > /tmp/garbage
    cp /opt/pangolin/config/db/db.sqlite /tmp/db.sqlite
    cp /tmp/garbage /opt/pangolin/config/db/db.sqlite
    cp /tmp/config.yml /opt/pangolin/config/config.yml
    expect_refused 'Restricted helper did not open the Pangolin database' --enroll --public-key "$pub" --version "$version" "${release[@]}" --yes
    test ! -e /var/lib/pabu-quickstart-host/home/.ssh/authorized_keys || fail 'key authorized for a damaged database'
    cp /tmp/db.sqlite /opt/pangolin/config/db/db.sqlite
    expect_ok --enroll --public-key "$pub" --version "$version" "${release[@]}" --yes
    echo 'PASS: missing or linked config.yml and a damaged database refused; corrected rerun enrolled';;
  existing)
    useradd pabu
    expect_refused 'existing pabu account/helper' --enroll --public-key "$pub" --version "$version" "${release[@]}" --yes
    test ! -e "$target"
    echo 'PASS: existing account not adopted';;
  enroll-upgrade)
    make_next
    expect_refused 'No installation made by this script' --enroll --upgrade --version "$next" "${upgraded[@]}" --yes
    expect_ok --enroll --public-key "$pub" --version "$version" "${release[@]}" --yes
    keys=$(sha256sum /var/lib/pabu-quickstart-host/home/.ssh/authorized_keys /etc/sudoers.d/pangolin-backup /etc/pabu-host/root.json)
    expect_refused 'Cannot upgrade' --enroll --upgrade --version v9.9.9 --yes
    expect_ok --enroll --upgrade --version "$next" "${upgraded[@]}" --yes
    grep -Fq "pabu-host is now $next" <<< "$out" || fail 'no upgrade summary'
    cmp -s "$next_dir/$helper_file" "$target" || fail 'helper not replaced'
    [[ $(head -1 "$marker") == "$next" && $(stat -c '%a:%U' "$target") == 755:root ]] || fail 'marker or helper mode not updated'
    [[ $(sha256sum /var/lib/pabu-quickstart-host/home/.ssh/authorized_keys /etc/sudoers.d/pangolin-backup /etc/pabu-host/root.json) == "$keys" ]] || fail 'key, sudo rule or folder list changed'
    probe
    expect_ok --enroll --upgrade --version "$next" "${upgraded[@]}" --yes
    # From the installed release, each refusal leaves helper and record as they were.
    cp "$lab/artifacts/$helper_file" "$target"; printf '%s\n%s\n%s\n' "$version" /opt/pangolin "$pub" > "$marker"
    watched=(/etc/pabu-host/root.json /etc/sudoers.d/pangolin-backup)
    printf 'ALL ALL=(root) NOPASSWD: /bin/false\n' > /etc/sudoers.d/lab-unsafe
    chmod 440 /etc/sudoers.d/lab-unsafe
    refused_unchanged 'Unexpected effective sudo policy' --enroll --upgrade --version "$next" "${upgraded[@]}" --yes
    rm /etc/sudoers.d/lab-unsafe
    cp -p /etc/pabu-host/root.json /tmp/root.json
    printf '{"stacks":["/opt/pangolin","/srv/other"]}\n' > /etc/pabu-host/root.json
    refused_unchanged 'Existing file differs: /etc/pabu-host/root.json' --enroll --upgrade --version "$next" "${upgraded[@]}" --yes
    cp -p /tmp/root.json /etc/pabu-host/root.json
    expect_ok --enroll --upgrade --version "$next" "${upgraded[@]}" --yes
    cmp -s "$next_dir/$helper_file" "$target" || fail 'helper not replaced after the refusals were fixed'
    echo 'PASS: source helper upgraded in place; key, sudo rule and folder list kept; refusals changed nothing';;
  same-host-upgrade)
    make_next
    fake=/run/pabu-fake
    mkdir -p "$fake/images" "$fake/helpers"
    install -d /usr/local/lib/pabu-fake
    install -m 0755 "$lab/fake/docker" /usr/local/lib/pabu-fake/docker
    install -m 0644 "$lab/fake/controller.py" /usr/local/lib/pabu-fake/controller.py
    ln -sf /usr/local/lib/pabu-fake/docker /usr/local/bin/docker
    printf '%s\n' "$version" > "$fake/images/pabu-test_dev"
    printf '%s\n' "$next" > "$fake/images/pabu-test_next"
    sha256sum < "$lab/artifacts/$helper_file" | cut -d' ' -f1 > "$fake/helpers/$version"
    sha256sum < "$next_dir/$helper_file" | cut -d' ' -f1 > "$fake/helpers/$next"
    trap 'kill "$(cat /run/pabu-fake/server.pid 2>/dev/null)" 2>/dev/null || true' EXIT
    dir=/opt/pangolin-backup-quickstart
    expect_refused 'No installation made by this script' --upgrade --version "$next" "${upgraded[@]}" --yes
    expect_ok --version "$version" "${release[@]}" --yes
    grep -Fq 'Pinned SSH and backup prerequisites verified.' <<< "$out" || fail 'install did not verify prerequisites'
    # Plain docker compose commands in the folder must find the installed project.
    python3 -I -c 'import json,sys; assert json.load(open(sys.argv[1]))["name"].startswith("pabu-quickstart-")' "$dir/compose.yml" || fail 'compose.yml has no project name'
    expect_ok --version "$version" "${release[@]}" --yes
    before=$(sha256sum "$dir/ssh-key" "$dir/operator_token" "$dir/enrollment" /var/lib/pabu-quickstart-host/home/.ssh/authorized_keys)
    cp -p "$dir/plan" /tmp/plan-before
    cp -p "$dir/compose.yml" /tmp/compose-before
    # Each refusal comes before any change: pabu-host, both release records,
    # Compose and the running controller all stay on the installed release.
    watched=("$dir/compose.yml" "$dir/plan" "$dir/enrollment" "$dir/operator_token" /etc/pabu-host/root.json /etc/sudoers.d/pangolin-backup)
    sed -i 's/unless-stopped/always/' "$dir/compose.yml"
    refused_unchanged 'was changed after installation' --upgrade --version "$next" "${upgraded[@]}" --yes
    cat /tmp/compose-before > "$dir/compose.yml"
    mv "$dir/operator_token" /tmp/operator_token
    refused_unchanged 'Existing operator credential is missing' --upgrade --version "$next" "${upgraded[@]}" --yes
    mv /tmp/operator_token "$dir/operator_token"
    printf 'ALL ALL=(root) NOPASSWD: /bin/false\n' > /etc/sudoers.d/lab-unsafe
    chmod 440 /etc/sudoers.d/lab-unsafe
    refused_unchanged 'Unexpected effective sudo policy' --upgrade --version "$next" "${upgraded[@]}" --yes
    rm /etc/sudoers.d/lab-unsafe
    cp -p /etc/pabu-host/root.json /tmp/root.json
    printf '{"stacks":["/opt/pangolin","/srv/other"]}\n' > /etc/pabu-host/root.json
    refused_unchanged 'Existing file differs: /etc/pabu-host/root.json' --upgrade --version "$next" "${upgraded[@]}" --yes
    cp -p /tmp/root.json /etc/pabu-host/root.json
    [[ $(head -1 "$marker") == "$version" && $(cat "$fake/running-image") == pabu-test:dev ]] || fail 'a refusal advanced the release'
    expect_refused 'Cannot upgrade' --upgrade --version v9.9.9 --yes
    # A host renamed in the dashboard is still the installed host.
    python3 -I -c 'import json,sys; p=sys.argv[1]; h=json.load(open(p)); h[0]["name"]="Production"; open(p,"w").write(json.dumps(h))' "$fake/hosts.json"
    expect_ok --upgrade --version "$next" "${upgraded[@]}" --yes
    grep -Fq "Upgraded from $version to $next" <<< "$out" || fail 'no upgrade summary'
    cmp -s "$next_dir/$helper_file" "$target" || fail 'helper not replaced'
    [[ $(sed -n 2p "$dir/plan") == "$next" && $(sed -n 3p "$dir/plan") == pabu-test:next && $(head -1 "$marker") == "$next" ]] || fail 'plan or marker not updated'
    [[ $(cat "$fake/running-image") == pabu-test:next ]] || fail 'controller not restarted on the new image'
    [[ $(sha256sum "$dir/ssh-key" "$dir/operator_token" "$dir/enrollment" /var/lib/pabu-quickstart-host/home/.ssh/authorized_keys) == "$before" ]] || fail 'keys, credential or enrollment changed'
    [[ $(stat -c '%a:%U:%G' "$dir/plan" "$dir/compose.yml" | sort -u) == 600:root:root ]] || fail 'record modes changed'
    probe
    # An upgrade interrupted after Compose switched, before the plan was saved, resumes.
    cat /tmp/plan-before > "$dir/plan"
    expect_ok --upgrade --version "$next" "${upgraded[@]}" --yes
    [[ $(sed -n 2p "$dir/plan") == "$next" ]] || fail 'resumed upgrade did not record the release'
    expect_ok --version "$next" "${upgraded[@]}" --yes
    expect_refused 'Existing file differs' --version "$version" "${release[@]}" --yes
    echo 'PASS: same-host install, rerun, refusals and resumable upgrade kept keys and settings';;
  *) echo "Unknown mode $mode" >&2; exit 2;;
esac
