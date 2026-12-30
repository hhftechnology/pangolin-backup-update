#!/usr/bin/env bash
# Fast, unprivileged argument contract test. Every case starts with
# --check-options, so even an option the installer failed to refuse exits
# before root access, the confirmation prompt or any change.
set -euo pipefail
root=$(cd "$(dirname "$0")/.." && pwd)
script="$root/setup_backup_update_manager.sh"
key='ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIBpvdeRS4rZzuGHbEG2o0D8DjX+Jtm4Uq0rWvQ3hUZcU'
failures=0
bash -n "$script"
bash "$script" --help | grep -F 'Usage:' >/dev/null

# refuse EXPECTED_MESSAGE ARGS...: the installer must fail and say why.
refuse() {
  local want=$1 out rc
  shift
  set +e
  out=$(bash "$script" --check-options "$@" 2>&1)
  rc=$?
  set -e
  if [[ $rc == 0 ]] || ! grep -Fq -- "$want" <<< "$out"; then
    printf 'FAIL: %s\n  expected refusal containing: %s\n  got (exit %s): %s\n' "$*" "$want" "$rc" "$out" >&2
    failures=$((failures + 1))
  fi
}
# accept ARGS...: valid options pass validation without root.
accept() {
  local out
  if ! out=$(bash "$script" --check-options "$@" 2>&1) || ! grep -Fq 'Options are valid.' <<< "$out"; then
    printf 'FAIL: expected valid options: %s\n  got: %s\n' "$*" "$out" >&2
    failures=$((failures + 1))
  fi
}

refuse 'Missing value for --version' --version
refuse 'Missing value for --source-ip' --source-ip
refuse 'Unknown option: --unknown-option' --unknown-option
refuse 'Specify an exact released --version' --version latest
refuse 'Specify an exact released --version' --version v1.2
refuse 'Specify an exact released --version' --version v1.0.5 --image evil/image:tag
refuse 'Ports must be plain integers' --version v1.0.5 --port 0
refuse 'Ports must be plain integers' --version v1.0.5 --port 08088
refuse 'Ports must be plain integers' --version v1.0.5 --ssh-port 65536
refuse 'normalized absolute' --version v1.0.5 --stack opt/pangolin
refuse 'normalized absolute' --version v1.0.5 --stack /opt/../etc
refuse 'normalized absolute' --version v1.0.5 --stack /opt/-pangolin
refuse 'under /opt or /srv' --version v1.0.5 --install-dir /home/user/pabu
refuse 'separate from the Pangolin folder' --version v1.0.5 --stack /opt/pangolin --install-dir /opt/pangolin/pabu
refuse 'Separate controller requires --source-ip' --controller --version v1.0.5
refuse 'not a hostname or loopback' --controller --version v1.0.5 --source-ip vps.example.com
refuse 'not a hostname or loopback' --controller --version v1.0.5 --source-ip 127.0.0.1
refuse 'not a hostname or loopback' --controller --version v1.0.5 --source-ip 169.254.1.1
refuse 'not a hostname or loopback' --controller --version v1.0.5 --source-ip ::ffff:10.0.0.2
refuse 'Choose only one of' --controller --enroll --version v1.0.5 --source-ip 10.0.0.2
refuse 'plain Ed25519 public key' --enroll --version v1.0.5
refuse 'plain Ed25519 public key' --enroll --version v1.0.5 --public-key 'ssh-rsa AAAAB3NzaC1yc2E'
refuse 'plain Ed25519 public key' --enroll --version v1.0.5 --public-key "restrict $key"
refuse 'plain Ed25519 public key' --enroll --version v1.0.5 --public-key "$key comment"
refuse 'only used with --enroll' --version v1.0.5 --public-key "$key"
refuse 'explicit dev version' --version v1.0.5 --local-artifacts /tmp/artifacts --image pabu:dev
refuse 'explicit dev version' --version dev-abc --local-artifacts relative --image pabu:dev
refuse 'Invalid image reference' --version dev-abc --local-artifacts /tmp/artifacts --image '-bad'
refuse 'cannot be used with --upgrade' --upgrade --version v1.0.6 --port 9090
refuse 'cannot be used with --upgrade' --upgrade --version v1.0.6 --stack /srv/pangolin
refuse 'cannot be used with --upgrade' --upgrade --version v1.0.6 --source-ip 10.0.0.2
refuse 'cannot be used with --upgrade' --upgrade --controller --version v1.0.6
refuse 'cannot be used with --upgrade' --enroll --upgrade --version v1.0.6 --public-key "$key"
refuse 'Specify an exact released --version' --upgrade --version latest

accept --version v1.0.5
accept --upgrade --version v1.0.6
accept --upgrade --version v1.0.6 --install-dir /srv/pabu
# The overlap with the Pangolin folder is checked against the saved folder, after root.
accept --upgrade --version v1.0.6 --install-dir /opt/pangolin
accept --enroll --upgrade --version v1.0.6
accept --upgrade --version dev-abc124 --local-artifacts /tmp/artifacts --image pabu-test:next
accept --same-host --version v1.0.5 --stack /srv/pangolin --ssh-port 2222 --port 9090
accept --controller --version v1.0.5 --source-ip 10.0.0.2 --install-dir /srv/pabu
accept --controller --version v1.0.5 --source-ip 2001:db8::2
accept --enroll --version v1.0.5 --public-key "$key"
accept --version dev-abc123 --local-artifacts /tmp/artifacts --image pabu-test:dev

# Upgrades compare release numbers, not text, and never go back.
die() { printf 'Setup stopped: %s\n' "$*" >&2; return 1; }
eval "$(sed -n '/^check_upgrade() {/,/^}/p' "$script")"
upgrade_case() {
  local result=refused
  if (check_upgrade "$1" "$2") 2>/dev/null; then result=allowed; fi
  if [[ $result != "$3" ]]; then
    printf 'FAIL: upgrade %s to %s was %s, expected %s\n' "$1" "$2" "$result" "$3" >&2
    failures=$((failures + 1))
  fi
}
upgrade_case v1.0.5 v1.0.6 allowed
upgrade_case v1.0.5 v1.0.5 allowed
upgrade_case v1.2.0 v1.10.0 allowed
upgrade_case v1.9.9 v2.0.0 allowed
upgrade_case v1.0.10 v1.0.9 refused
upgrade_case v2.0.0 v1.9.9 refused
upgrade_case dev-abc dev-def allowed
upgrade_case dev-abc v1.0.6 refused
upgrade_case v1.0.6 dev-abc refused

if ((failures)); then
  echo "FAIL: $failures installer argument cases" >&2
  exit 1
fi
echo 'PASS: installer help, valid options, invalid argument refusals and upgrade ordering'
