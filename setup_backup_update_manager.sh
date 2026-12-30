#!/usr/bin/env bash
# Guided, private Pangolin Backup & Move bootstrap; never modifies Pangolin itself.
set -euo pipefail
umask 077
export PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
unset CDPATH
die() { printf 'Setup stopped: %s\n' "$*" >&2; exit 1; }
say() { printf '%s\n' "$*"; }
usage() {
  cat <<'HELP'
Usage: sudo bash setup_backup_update_manager.sh --version vX.Y.Z [options]
  --same-host             Install dashboard on the existing Pangolin VPS (default)
  --controller            Separate Linux controller; follow the enrollment prompt
  --enroll --public-key KEY
                          On the Pangolin VPS, install only the restricted SSH helper
  --stack /opt/pangolin    Existing root-owned Pangolin folder
  --ssh-port 22            Existing SSH server port
  --source-ip IP           Literal IPv4/IPv6 reachable from the controller (optional
                          for same-host, required for separate controller)
  --install-dir /opt/pangolin-backup-quickstart
                          Private controller folder under /opt or /srv
  --port 8088              Dashboard loopback port
  --local-artifacts DIR --image IMAGE
                          Development only: trusted directory containing helper and
                          SHA256SUMS.txt, and an already built matching image
  --upgrade --version vX.Y.Z
                          Move an installation made by this script to a newer release.
                          On the controller it keeps every saved setting; with --enroll
                          it replaces only pabu-host on the Pangolin VPS
  --yes                   Accept the displayed installation plan (not recovery setup)
  --check-options         Validate the options and print the plan, without root and
                          without changing anything
HELP
}
mode='' version='' stack=/opt/pangolin ssh_port=22 source_ip='' port=8088
install_dir=/opt/pangolin-backup-quickstart public_key='' artifact_dir='' image='' yes=0 check_only=0
upgrade=0 given=' '
set_mode() {
  [[ -z $mode || $mode == "$1" ]] || die 'Choose only one of --same-host, --controller or --enroll.'
  mode=$1 given+="--$1 "
}
while (($#)); do
  case "$1" in
    --same-host) set_mode same-host; shift;;
    --controller) set_mode controller; shift;;
    --enroll) set_mode enroll; shift;;
    --yes) yes=1; shift;;
    --check-options) check_only=1; shift;;
    --upgrade) upgrade=1; shift;;
    --help|-h) usage; exit 0;;
    --version|--stack|--ssh-port|--source-ip|--port|--install-dir|--public-key|--local-artifacts|--image)
      (($# >= 2)) || die "Missing value for $1"
      given+="$1 "
      case "$1" in
        --version) version=$2;; --stack) stack=$2;; --ssh-port) ssh_port=$2;;
        --source-ip) source_ip=$2;; --port) port=$2;; --install-dir) install_dir=$2;;
        --public-key) public_key=$2;; --local-artifacts) artifact_dir=$2;; --image) image=$2;;
      esac
      shift 2;;
    *) die "Unknown option: $1";;
  esac
done
if (( upgrade )); then
  # An upgrade keeps the saved installation exactly; only the release changes.
  for opt in --same-host --controller --stack --ssh-port --source-ip --port --public-key; do
    [[ $given != *" $opt "* ]] || die "$opt cannot be used with --upgrade; the saved installation settings are kept."
  done
  [[ $mode == enroll ]] || mode=upgrade
else
  mode=${mode:-same-host}
fi
# Every option is checked before root access, the confirmation prompt or any change.
command -v python3 >/dev/null || die 'Install python3 first.'
python3 -I - "$upgrade" "$stack" "$install_dir" "$port" "$ssh_port" <<'PY' || die 'Invalid options; nothing was changed.'
import re,sys
upgrade=sys.argv.pop(1)=='1'
for p in sys.argv[1:3]:
    if len(p)>200 or not re.fullmatch(r'(/[A-Za-z0-9._-]+){2,}',p) or any(x in ('.','..') or x.startswith('-') for x in p.split('/')[1:]):
        sys.exit('Use normalized absolute stack and installation paths.')
for p in sys.argv[3:]:
    if not p.isascii() or not p.isdigit() or not 1<=int(p)<=65535 or str(int(p))!=p:
        sys.exit('Ports must be plain integers from 1 to 65535.')
if not sys.argv[2].startswith(("/opt/","/srv/")):
    sys.exit("Install the controller under /opt or /srv.")
# An upgrade checks the overlap once it has read the saved Pangolin folder.
if not upgrade and (sys.argv[1] == sys.argv[2] or sys.argv[2].startswith(sys.argv[1]+'/') or sys.argv[1].startswith(sys.argv[2]+'/')):
    sys.exit('Dashboard installation must be separate from the Pangolin folder.')
PY
if [[ -z $artifact_dir ]]; then
  [[ $version =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ && -z $image ]] || die 'Specify an exact released --version vX.Y.Z. Do not use latest.'
  image="hhftechnology/pangolin-backup-update:$version"
else
  [[ $version =~ ^dev-[a-zA-Z0-9.-]+$ && -n $image && $artifact_dir = /* ]] || die 'Local artifacts require an explicit dev version, image and absolute directory.'
fi
[[ $image =~ ^[a-zA-Z0-9][a-zA-Z0-9._/@:-]+$ ]] || die 'Invalid image reference.'
if [[ -n $source_ip ]]; then
  source_ip=$(python3 -I -c 'import ipaddress,sys; a=ipaddress.ip_address(sys.argv[1]); assert not (a.is_loopback or a.is_link_local or a.is_multicast or a.is_unspecified or a.is_reserved) and getattr(a,"ipv4_mapped",None) is None; print(a)' "$source_ip" 2>/dev/null) || die 'Use a literal reachable SSH address, not a hostname or loopback.'
fi
[[ $mode != controller || -n $source_ip ]] || die 'Separate controller requires --source-ip.'
# Exactly one plain Ed25519 public key, without options; ssh-keygen parses it later.
public_key_format() {
  [[ ${#1} -le 160 && $1 =~ ^ssh-ed25519\ [A-Za-z0-9+/]+={0,2}$ ]] || die 'Expected one plain Ed25519 public key (type and base64 only).'
}
if [[ $mode == enroll ]] && (( ! upgrade )); then
  public_key_format "$public_key"
else
  [[ -z $public_key ]] || die '--public-key is only used with --enroll; the controller generates its own key.'
fi
if (( check_only )); then
  if (( upgrade )) && [[ $mode == enroll ]]; then say "Options are valid. Plan: upgrade pabu-host on this VPS to $version."
  elif (( upgrade )); then say "Options are valid. Plan: upgrade the installation in $install_dir to $version."
  else say "Options are valid. Plan: $mode; existing stack $stack; release $version."; fi
  exit 0
fi
[[ $EUID == 0 ]] || die 'Run this reviewed script with sudo on the intended Linux host.'
[[ -r /etc/os-release ]] || die 'Linux is required.'
for cmd in ssh-keygen sha256sum stat install cmp mktemp flock awk cut grep find; do
  command -v "$cmd" >/dev/null || die "Install $cmd first."
done
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
# No files may be placed under an attacker-writable path or through a symlink.
root_path() {
  python3 -I - "$1" <<'PY'
import os,stat,sys
p=sys.argv[1]
while p!='/':
    try: s=os.lstat(p)
    except FileNotFoundError: pass
    else:
        if stat.S_ISLNK(s.st_mode) or s.st_uid!=0 or s.st_mode & 0o022:
            sys.exit('Unsafe ownership, permissions or symbolic link: '+p)
    p=os.path.dirname(p)
PY
}
write_once() {
  local src=$1 dst=$2 mode=$3 group=$4
  root_path "$dst"
  if [[ -e $dst ]]; then
    if ! [[ -f $dst && $(stat -c '%a:%u:%g' "$dst") == "$mode:0:$group" ]] || ! cmp -s "$src" "$dst"; then die "Existing file differs: $dst. Nothing will be overwritten."; fi
  else
    local staged
    staged=$(mktemp --tmpdir="$(dirname "$dst")" .pabu-install.XXXXXXXX)
    install -o root -g "$group" -m "$mode" "$src" "$staged"
    ln -- "$staged" "$dst" || { rm -f -- "$staged"; die "File appeared during installation: $dst"; }
    rm -f -- "$staged"
  fi
}
# Upgrades only: atomically replace a file this script installed earlier.
# The existing file must still have the mode and owner it was installed with.
replace_file() {
  local src=$1 dst=$2 mode=$3 group=$4 staged
  root_path "$dst"
  [[ -f $dst && ! -L $dst && $(stat -c '%a:%u:%g' "$dst") == "$mode:0:$group" ]] || die "Expected the installed $dst with mode $mode; nothing was replaced."
  cmp -s "$src" "$dst" && return 0
  staged=$(mktemp --tmpdir="$(dirname "$dst")" .pabu-install.XXXXXXXX)
  if ! install -o root -g "$group" -m "$mode" "$src" "$staged" || ! mv -fT -- "$staged" "$dst"; then
    rm -f -- "$staged"
    die "Could not replace $dst."
  fi
}
# read_saved FILE LINES: the root-only record this script wrote, one value a line.
read_saved() {
  root_path "$1"
  [[ -f $1 && ! -L $1 && $(stat -c '%a:%u:%g' "$1") == 600:0:0 ]] || die "No installation made by this script was found ($1). Use the guided install first, or the manual upgrade steps."
  mapfile -t saved < "$1"
  (( ${#saved[@]} == $2 )) || die "$1 is not a record this script wrote; nothing was changed."
}
# Upgrades go forward only, release to release or dev build to dev build.
check_upgrade() {
  python3 -I - "$1" "$2" <<'PY' || die 'Choose a newer release than the one installed; nothing was changed.'
import re,sys
old,new=sys.argv[1:]
r=re.compile(r'v(\d+)\.(\d+)\.(\d+)')
a,b=r.fullmatch(old),r.fullmatch(new)
if a and b:
    if tuple(map(int,b.groups()))<tuple(map(int,a.groups())):
        sys.exit(f'Installed {old} is newer than {new}; downgrades are not supported.')
elif not (old.startswith('dev-') and new.startswith('dev-')):
    sys.exit(f'Cannot upgrade {old} to {new}; upgrade a release to a release, or a dev build to a dev build.')
PY
}
# JSON is valid YAML. Python serializes all operator input rather than interpolating it into shell or YAML syntax.
render_compose() {
  python3 -I - "$1" "$project" "$origin" "$port" "$install_dir" "$source_ip" "$ssh_port" "$fingerprint" <<'PY'
import ipaddress,json,sys
image,project,origin,port,dir,ip,ssh_port,fp=sys.argv[1:]
a=ipaddress.ip_address(ip)
endpoint=f'[{a}]:{ssh_port}' if a.version==6 else f'{a}:{ssh_port}'
enrollment={'quickstart':{'address':endpoint,'sshUser':'pabu','hostKeyFingerprint':fp}}
svc={'image':image,'user':'65532:65532','read_only':True,'cap_drop':['ALL'],'security_opt':['no-new-privileges:true'],'stop_grace_period':'30s','tmpfs':['/tmp:mode=1700,size=128m,noexec,nosuid,nodev'],'environment':{'PABU_LISTEN':':8080','PABU_ALLOW_PRIVATE_BIND':'1','PABU_PUBLIC_ORIGIN':origin,'PABU_OPERATOR_TOKEN_FILE':'/run/secrets/operator_token','PABU_SSH_ENROLLMENTS':json.dumps(enrollment,separators=(',',':'))},'volumes':['controller_state:/data',dir+'/operator_token:/run/secrets/operator_token:ro',dir+'/ssh-key:/run/secrets/quickstart:ro'],'ports':['127.0.0.1:'+port+':8080'],'restart':'unless-stopped'}
print(json.dumps({'name':project,'services':{'controller':svc},'volumes':{'controller_state':None}},indent=2))
PY
}
# Upgrades: only the image may differ, so a hand-edited Compose file is refused.
# A file that is ours but names a third image is left by an upgrade to that
# image that stopped before the plan was saved; that one is named instead.
check_upgrade_compose() {
  local found
  render_compose "$old_image" > "$work/compose-before.yml"
  render_compose "$image" > "$work/compose.yml"
  cmp -s "$work/compose-before.yml" "$install_dir/compose.yml" || cmp -s "$work/compose.yml" "$install_dir/compose.yml" && return 0
  found=$(python3 -I -c 'import json,sys; print(json.load(open(sys.argv[1]))["services"]["controller"]["image"])' "$install_dir/compose.yml" 2>/dev/null) || found=
  if [[ $found =~ ^[a-zA-Z0-9][a-zA-Z0-9._/@:-]+$ ]] && render_compose "$found" > "$work/compose-found.yml" && cmp -s "$work/compose-found.yml" "$install_dir/compose.yml"; then
    die "$install_dir/compose.yml already runs $found, so an earlier --upgrade to that release stopped partway; nothing was replaced. Run that upgrade again first, then upgrade to $version."
  fi
  die "$install_dir/compose.yml was changed after installation; nothing was replaced. Upgrade it by hand."
}
# check_host: sign in from the controller's Docker network with the pinned
# fingerprint and the controller key, and compare pabu-host's release with
# this one. It changes nothing. Sets host_reason, host_message, host_subnet.
check_host() {
  local net endpoint output
  host_reason=failed host_subnet='the controller network'
  net=$(docker network ls --filter "label=com.docker.compose.project=$project" --format '{{.Name}}' | head -n 1)
  if [[ -z $net ]]; then
    host_message="The controller's Docker network was not found; start it with: sudo docker compose -f $install_dir/compose.yml up -d."
    return 1
  fi
  host_subnet=$(docker network inspect "$net" --format '{{(index .IPAM.Config 0).Subnet}}' 2>/dev/null) || host_subnet='the controller network'
  endpoint=$(python3 -I -c 'import ipaddress,sys; a=ipaddress.ip_address(sys.argv[1]); print(f"[{a}]:{sys.argv[2]}" if a.version==6 else f"{a}:{sys.argv[2]}")' "$source_ip" "$ssh_port")
  output=$(docker run --rm --network "$net" --user 65532:65532 --read-only --cap-drop ALL --security-opt no-new-privileges:true \
    --volume "$install_dir/ssh-key:/run/secrets/quickstart:ro" "$image" check-host --address "$endpoint" --user pabu \
    --host-key "$fingerprint" --key-file /run/secrets/quickstart --want-version "$version" 2>/dev/null) || true
  printf '%s\n' "$output" > "$work/host-check"
  mapfile -t answer < <(python3 -I - "$work/host-check" <<'PY'
import json,sys
try: r=json.loads(open(sys.argv[1],encoding='utf-8').read().strip().splitlines()[-1])
except (OSError,ValueError,IndexError): r={}
ok=r.get('ok') is True
print('ok' if ok else str(r.get('reason') or 'failed'))
print(''.join(c for c in str(r.get('message') or 'The SSH check could not run in the controller image.') if c.isprintable())[:300])
PY
)
  host_reason=${answer[0]:-failed} host_message=${answer[1]:-The SSH check could not run.}
  [[ $host_reason == ok ]]
}
marker=/var/lib/pabu-quickstart-host/plan
# A pabu account or helper that this script did not install is never adopted.
# It is refused before anything is created, on the controller side too; an
# installation this script started (its marker exists) is resumed instead.
host_collision() {
  [[ ! -e $marker ]] || return 0
  command -v getent >/dev/null || die 'Install getent first.'
  if getent passwd pabu >/dev/null || [[ -e /usr/local/libexec/pabu-host || -e /etc/pabu-host/root.json || -e /etc/sudoers.d/pangolin-backup ]]; then
    die 'An existing pabu account/helper was found. Keep that installation; use the manual enrollment guide.'
  fi
}
# Confirm before creating any account, privilege or persistent state.
root_path /run/pabu-quickstart.lock
exec 9>/run/pabu-quickstart.lock
flock -n 9 || die 'Another setup is already in progress.'
if (( upgrade )); then
  if [[ $mode == enroll ]]; then
    read_saved "$marker" 3
    old_version=${saved[0]} stack=${saved[1]} public_key=${saved[2]}
    public_key_format "$public_key"
  else
    read_saved "$install_dir/plan" 7
    mode=${saved[0]} old_version=${saved[1]} old_image=${saved[2]} stack=${saved[3]} ssh_port=${saved[4]} port=${saved[5]} source_ip=${saved[6]}
    [[ $mode == same-host || $mode == controller ]] || die "$install_dir/plan is not a record this script wrote; nothing was changed."
    [[ $stack != "$install_dir" && $install_dir != "$stack"/* && $stack != "$install_dir"/* ]] || die 'Dashboard installation must be separate from the Pangolin folder.'
  fi
  check_upgrade "$old_version" "$version"
  say "Plan: upgrade the $mode installation from $old_version to $version; existing stack $stack."
  case $mode in
    enroll) say 'This replaces only pabu-host. The pabu account, its key, the sudo rule and the folder list stay as they are.';;
    same-host) say "This replaces pabu-host on this VPS and the controller image in $install_dir. Saved settings, keys, the schedule and archives are kept.";;
    controller) say "This replaces the controller image in $install_dir and asks you to upgrade pabu-host on the Pangolin VPS. Saved settings, keys, the schedule and archives are kept.";;
  esac
  say "A newer controller may update its database, so going back to $old_version afterwards is not supported."
else
  say "Plan: $mode; existing stack $stack; release $version."
  [[ $mode == enroll ]] || say "Dashboard: http://127.0.0.1:$port only, in $install_dir."
  say 'This provisions a dedicated SSH identity and narrowly scoped helper. It does not update Pangolin, change DNS, or enable backups.'
fi
if (( ! yes )); then
  [[ -t 0 ]] || die 'Use an interactive terminal or explicitly pass --yes after reviewing the plan.'
  read -r -p 'Continue? Type yes: ' reply
  [[ $reply == yes ]] || die 'Cancelled.'
fi
# Validate public key as exactly one Ed25519 public key, without options.
validate_public_key() {
  public_key_format "$1"
  printf '%s\n' "$1" > "$work/key.pub"
  ssh-keygen -lf "$work/key.pub" >/dev/null || die 'Invalid SSH public key.'
}
fetch_helper() {
  local arch file base
  case $(uname -m) in x86_64) arch=amd64;; aarch64|arm64) arch=arm64;; *) die 'Only Linux amd64 and arm64 are supported.';; esac
  file=pabu-host-linux-$arch
  if [[ -n $artifact_dir ]]; then
    cp -- "$artifact_dir/$file" "$artifact_dir/SHA256SUMS.txt" "$work/"
  else
    command -v curl >/dev/null || die 'Install curl first.'
    base="https://github.com/hhftechnology/pangolin-backup-update/releases/download/$version"
    curl -qfsSL --proto '=https' --proto-redir '=https' --max-time 120 -o "$work/$file" "$base/$file"
    curl -qfsSL --proto '=https' --proto-redir '=https' --max-time 30 -o "$work/SHA256SUMS.txt" "$base/SHA256SUMS.txt"
  fi
  python3 -I - "$work/SHA256SUMS.txt" "$file" <<'PY' > "$work/checksum"
import re,sys
lines=open(sys.argv[1],encoding='ascii').read(65537).splitlines()
matches=[m.group(1) for l in lines if (m:=re.fullmatch(r'([0-9a-f]{64})  (?:\./)?'+re.escape(sys.argv[2]),l))]
if len(matches)!=1: sys.exit('Missing or duplicate exact helper checksum.')
print(matches[0]+'  '+sys.argv[2])
PY
  (cd "$work" && sha256sum --strict -c checksum)
  helper="$work/$file"
}
# Backups copy these three files, so a stack without any of them is refused
# before anything is installed, not by the first backup.
check_stack() {
  local need
  root_path "$stack"
  [[ ! -L $stack/config && ! -L $stack/config/db ]] || die 'Database path must not contain symbolic links.'
  for need in docker-compose.yml config/config.yml config/db/db.sqlite; do
    [[ ! -L $stack/$need ]] || die "$stack/$need is a symbolic link; backups copy only real files. Expected a standard SQLite Pangolin stack."
    [[ -f $stack/$need ]] || die "$stack/$need was not found. Expected a standard SQLite Pangolin stack (docker-compose.yml, config/config.yml and config/db/db.sqlite)."
  done
  root_path "$stack/docker-compose.yml"
}
# Upgrades: refuse unless the file is exactly what this script installed.
same_file() {
  root_path "$2"
  if ! [[ -f $2 && ! -L $2 && $(stat -c '%a:%u:%g' "$2") == "$3:0:$4" ]] || ! cmp -s "$1" "$2"; then
    die "Existing file differs: $2. Nothing was replaced."
  fi
}
# Actual allowlisted read-only database probe; no administrative root shell.
helper_ready() {
  [[ $(runuser -u pabu -- sudo -n /usr/local/libexec/pabu-host root sqlite-probe "$stack" 2>/dev/null) == ready ]]
}
# The installed helper must report the release this script installs.
helper_release() {
  [[ $(runuser -u pabu -- sudo -n /usr/local/libexec/pabu-host root version 2>/dev/null) == "$version" ]]
}
# Check the effective sudo policy for pabu, not just the one file we created.
check_sudo_policy() {
  if runuser -u pabu -- sudo -n true >/dev/null 2>&1; then die 'The dedicated account has unexpected unrestricted sudo.'; fi
  policy=$(LC_ALL=C sudo -l -U pabu) || die 'Could not read the effective sudo policy for pabu; SSH authorization was not added.'
  printf '%s\n' "$policy" > "$work/effective-sudo"
  python3 -I - "$work/effective-sudo" <<'PY'
import sys
lines=open(sys.argv[1],encoding='utf-8').read().splitlines()
head=next((i for i,l in enumerate(lines) if l.startswith('User pabu may run the following commands')),None)
if head is None or [l.strip() for l in lines[head+1:] if l.strip()] != ['(root) NOPASSWD: /usr/local/libexec/pabu-host root *']:
    sys.exit('Unexpected effective sudo policy for pabu; SSH authorization was not added.')
PY
}
enroll() {
  local marker_dir=/var/lib/pabu-quickstart-host home=/var/lib/pabu-quickstart-host/home
  local target=/usr/local/libexec/pabu-host config=/etc/pabu-host/root.json rule=/etc/sudoers.d/pangolin-backup
  for cmd in useradd getent visudo runuser sudo passwd id; do command -v "$cmd" >/dev/null || die "Install $cmd first."; done
  check_stack
  [[ -f /etc/ssh/ssh_host_ed25519_key.pub ]] || die 'Existing SSH Ed25519 host key is required.'
  validate_public_key "$public_key"
  fetch_helper
  root_path "$marker_dir"
  root_path "$target"
  root_path "$config"
  root_path "$rule"
  printf '%s\n%s\n%s\n' "$version" "$stack" "$public_key" > "$work/host-marker"
  if (( upgrade )); then
    # The VPS must hold this script's enrollment for the same stack and key.
    read_saved "$marker_dir/plan" 3
    [[ ${saved[1]} == "$stack" && ${saved[2]} == "$public_key" ]] || die 'The enrollment on this VPS differs from this installation; nothing was replaced.'
    [[ ${saved[0]} == "$old_version" || ${saved[0]} == "$version" ]] ||
      die "pabu-host on this VPS is already at ${saved[0]}, so an earlier --upgrade to that release stopped partway; nothing was replaced. Run that upgrade again first, then upgrade to $version."
  elif [[ ! -e $marker_dir/plan ]]; then
    host_collision
    install -d -o root -g root -m 0755 "$marker_dir"
  fi
  (( upgrade )) || write_once "$work/host-marker" "$marker_dir/plan" 600 0
  if ! getent passwd pabu >/dev/null; then
    (( ! upgrade )) || die 'The pabu account is missing; nothing was replaced.'
    useradd --home-dir "$home" --shell /bin/sh --user-group --no-create-home pabu
  fi
  [[ $(getent passwd pabu | cut -d: -f6-7) == "$home:/bin/sh" && $(id -u pabu) != 0 && $(id -G pabu) == "$(id -g pabu)" ]] || die 'Existing account does not match the restricted installer identity.'
  [[ $(passwd -S pabu | awk '{print $2}') == L ]] || die 'The dedicated account must be password locked.'
  root_path "$home"; root_path "$home/.ssh"
  if (( upgrade )); then
    # sshd reads authorized_keys as pabu, so both folders must stay as a fresh
    # install made them; a tightened folder would lock the controller out.
    for dir in "$home" "$home/.ssh"; do
      [[ -d $dir && ! -L $dir && $(stat -c '%a:%u:%g' "$dir") == 755:0:0 ]] || die "$dir must be a folder with mode 0755 owned by root, as the installer made it; nothing was replaced."
    done
  else
    install -d -o root -g root -m 0755 "$home" "$home/.ssh"
  fi
  printf 'restrict %s\n' "$public_key" > "$work/authorized_keys"

  python3 -I -c 'import json,sys; print(json.dumps({"stacks":[sys.argv[1]]},separators=(",",":")))' "$stack" > "$work/root.json"
  printf '%s\n' 'pabu ALL=(root) NOPASSWD: /usr/local/libexec/pabu-host root *' > "$work/sudoers"
  visudo -c >/dev/null
  visudo -cf "$work/sudoers" >/dev/null
  if (( upgrade )); then
    # Everything an upgrade keeps is checked before pabu-host is replaced, so
    # a refusal leaves the helper and its release record as they were.
    same_file "$work/root.json" "$config" 644 0
    same_file "$work/sudoers" "$rule" 440 0
    same_file "$work/authorized_keys" "$home/.ssh/authorized_keys" 644 0
    check_sudo_policy
    [[ -f $target && ! -L $target ]] || die "Expected the installed $target; nothing was replaced."
    install -m 0700 "$target" "$work/previous-helper"
    replace_file "$helper" "$target" 755 0
    if ! helper_ready || ! helper_release; then
      replace_file "$work/previous-helper" "$target" 755 0
      die "The new pabu-host did not pass its checks or report $version, so the earlier one was put back. Nothing else was changed."
    fi
  else
    [[ -d /usr/local/libexec ]] || install -d -o root -g root -m 0755 /usr/local/libexec
    [[ -d /etc/pabu-host ]] || install -d -o root -g root -m 0755 /etc/pabu-host
    write_once "$helper" "$target" 755 0
    write_once "$work/root.json" "$config" 644 0
    write_once "$work/sudoers" "$rule" 440 0
    visudo -c >/dev/null
    helper_ready || die 'Restricted helper did not open the Pangolin database.'
    helper_release || die "The downloaded pabu-host does not report $version; nothing was authorized."
    # Refuse other global/user grants before authorizing the new SSH public key.
    check_sudo_policy
  fi
  # Public key is root-controlled and readable by sshd after switching user.
  write_once "$work/authorized_keys" "$home/.ssh/authorized_keys" 644 0
  fingerprint=$(ssh-keygen -E sha256 -lf /etc/ssh/ssh_host_ed25519_key.pub | awk '{print $2}')
  [[ $fingerprint =~ ^SHA256:[A-Za-z0-9+/]{43}$ ]] || die 'Could not read SSH host fingerprint.'
  # Record the new release only once its helper passed every check above.
  if (( upgrade )); then replace_file "$work/host-marker" "$marker_dir/plan" 600 0; fi
}
if [[ $mode == enroll ]]; then
  enroll
  if (( upgrade )); then
    say "pabu-host is now $version. Host fingerprint (unchanged): $fingerprint"
    say 'Return to the waiting controller upgrade and press Enter.'
    exit 0
  fi
  say "Verified host fingerprint: $fingerprint"
  say 'Return to the waiting controller setup and paste this fingerprint.'
  exit 0
fi
if [[ $mode == same-host ]]; then
  check_stack
  (( upgrade )) || host_collision
fi
for cmd in docker curl openssl; do command -v "$cmd" >/dev/null || die "Install $cmd first."; done
docker() { command docker --host unix:///var/run/docker.sock "$@"; }
unset DOCKER_HOST DOCKER_CONTEXT COMPOSE_FILE COMPOSE_PROJECT_NAME COMPOSE_PROFILES COMPOSE_ENV_FILES
docker compose version >/dev/null || die 'Docker Compose v2 is required.'
docker info >/dev/null || die 'Docker must already be running.'
if [[ -z $artifact_dir ]]; then docker pull "$image"; fi
[[ $(docker image inspect "$image" --format '{{index .Config.Labels "org.opencontainers.image.version"}}') == "$version" ]] || die 'Controller image version does not match the helper release.'
if [[ $mode == same-host && -z $source_ip ]]; then
  source_ip=$(docker network inspect bridge --format '{{(index .IPAM.Config 0).Gateway}}')
  [[ -n $source_ip ]] || die 'Docker bridge has no gateway; specify --source-ip.'
fi
root_path "$install_dir"
project="pabu-quickstart-$(printf '%s' "$install_dir" | sha256sum | cut -c1-12)"
if [[ ! -e $install_dir/plan ]]; then
  [[ -z $(docker ps -aq --filter "label=com.docker.compose.project=$project") && -z $(docker volume ls -q --filter "label=com.docker.compose.project=$project") ]] || die 'Existing Compose resources found; refusing adoption.'
  if [[ -z $artifact_dir && -n $(docker network ls -q --filter "label=com.docker.compose.project=$project") ]]; then die 'Existing Compose network found; refusing adoption.'; fi
  if [[ -z $artifact_dir ]]; then
    python3 -I -c 'import socket,sys; s=socket.socket(); s.bind(("127.0.0.1",int(sys.argv[1]))); s.close()' "$port" || die 'Dashboard loopback port is already in use.'
  fi
  if [[ -e $install_dir ]]; then
    [[ -d $install_dir && -z $(find "$install_dir" -mindepth 1 -maxdepth 1 -print -quit) ]] || die 'Installation directory already exists with files.'
  else install -d -o root -g root -m 0700 "$install_dir"; fi
fi
[[ -d $install_dir && $(stat -c '%a:%u' "$install_dir") == 700:0 ]] || die 'Installation directory must be private and root-owned.'
printf '%s\n%s\n%s\n%s\n%s\n%s\n%s\n' "$mode" "$version" "$image" "$stack" "$ssh_port" "$port" "$source_ip" > "$work/plan"
# Until a pinned SSH check has passed (the verified record), a rerun may
# correct the SSH address, port or fingerprint; nothing else may change.
verified="$install_dir/verified"
unverified=0
if (( ! upgrade )) && [[ ! -e $verified && -e $install_dir/plan ]]; then
  read_saved "$install_dir/plan" 7
  if [[ ${saved[0]} == "$mode" && ${saved[1]} == "$version" && ${saved[2]} == "$image" && ${saved[3]} == "$stack" && ${saved[5]} == "$port" ]]; then
    unverified=1
    # Only the SSH address, port and fingerprint may change: a Compose file
    # edited since an earlier run is refused, not overwritten. The baseline is
    # the file regenerated from its own SSH endpoint, so a run that stopped
    # after saving the plan or enrollment but before Compose can still resume.
    if [[ -e $install_dir/compose.yml ]]; then
      root_path "$install_dir/compose.yml"
      mapfile -t endpoint < <(python3 -I - "$install_dir/compose.yml" <<'PY' 2>/dev/null
import ipaddress,json,sys
e=json.loads(json.load(open(sys.argv[1]))['services']['controller']['environment']['PABU_SSH_ENROLLMENTS'])['quickstart']
host,port=e['address'].rsplit(':',1)
print(ipaddress.ip_address(host.strip('[]'))); print(int(port)); print(e['hostKeyFingerprint'])
PY
)
      edited="$install_dir/compose.yml was changed after an earlier run; nothing was replaced. Put back the generated file, then run the same command again."
      (( ${#endpoint[@]} == 3 )) || die "$edited"
      keep=("$source_ip" "$ssh_port" "${fingerprint:-}")
      origin="http://127.0.0.1:$port" source_ip=${endpoint[0]} ssh_port=${endpoint[1]} fingerprint=${endpoint[2]}
      render_compose "$image" > "$work/compose-before.yml"
      source_ip=${keep[0]} ssh_port=${keep[1]} fingerprint=${keep[2]}
      cmp -s "$work/compose-before.yml" "$install_dir/compose.yml" || die "$edited"
    fi
  fi
fi
# write_once, or a replacement while setup is still unverified.
record() {
  if (( unverified )) && [[ -e $2 ]]; then replace_file "$1" "$2" 600 0; else write_once "$1" "$2" 600 0; fi
}
# An upgrade records the new release only after the new controller passed its checks.
(( upgrade )) || record "$work/plan" "$install_dir/plan"
origin="http://127.0.0.1:$port"
if (( upgrade )); then
  # Check the saved Compose file before anything is replaced, pabu-host included.
  [[ -f $install_dir/enrollment ]] || die 'This installation has no saved enrollment; finish the guided install first.'
  root_path "$install_dir/enrollment"
  fingerprint=$(cat "$install_dir/enrollment")
  check_upgrade_compose
  : > "$work/empty-env"
  same_file "$work/empty-env" "$install_dir/empty.env" 600 0
  if [[ $mode == same-host ]] && [[ $(ssh-keygen -E sha256 -lf /etc/ssh/ssh_host_ed25519_key.pub | awk '{print $2}') != "$fingerprint" ]]; then
    die "This VPS's SSH host key is not the one pinned at installation; nothing was replaced."
  fi
fi
# Never overwrite a private key or regenerate a lost credential for existing state.
key="$install_dir/ssh-key"
if [[ ! -e $key ]]; then
  [[ ! -e $install_dir/compose.yml && ! -e $install_dir/ssh-key.pub ]] || die 'Existing controller key is missing; restore it first.'
  ssh-keygen -q -t ed25519 -N '' -C pabu-quickstart -f "$key"
else
  root_path "$key"
  [[ $(stat -c '%a:%u:%g' "$key") == 640:0:65532 || $(stat -c '%a:%u' "$key") == 600:0 ]] || die 'Unexpected key permissions.'
fi
[[ ! -L $key && -f $key ]] || die 'Invalid key file.'
chown 0:65532 "$key"; chmod 640 "$key"
install -m 0600 "$key" "$work/private-key"
public_key=$(ssh-keygen -y -f "$work/private-key" | awk '{print $1" "$2}')
validate_public_key "$public_key"
# The operator credential is checked before anything on the VPS changes.
token_file="$install_dir/operator_token"
if [[ ! -e $token_file ]]; then
  [[ ! -e $install_dir/compose.yml ]] || die 'Existing operator credential is missing; restore it first.'
  openssl rand -hex 32 > "$work/operator_token"
  write_once "$work/operator_token" "$token_file" 640 65532
else
  root_path "$token_file"
fi
if ! [[ $(stat -c '%a:%u:%g' "$token_file") == 640:0:65532 && $(wc -c < "$token_file") == 65 ]] || ! grep -Eq '^[0-9a-f]{64}$' "$token_file"; then die 'Invalid existing operator credential.'; fi
if [[ $mode == same-host ]]; then
  enroll
else
  if [[ -f $install_dir/enrollment ]]; then
    root_path "$install_dir/enrollment"
    fingerprint=$(cat "$install_dir/enrollment")
    if (( upgrade )); then
      # Keep the helper and the controller on one release: upgrade the VPS first.
      [[ -t 0 ]] || die 'A separate controller upgrade requires an interactive terminal.'
      say "On the Pangolin VPS, download the $version setup script, verify it, and run:"
      printf 'sudo bash setup_backup_update_manager.sh --enroll --upgrade --version %q\n' "$version"
      read -r -p 'Press Enter once it has finished on the VPS: ' _
      # Pressing Enter proves nothing: ask the VPS's helper for its release.
      check_host || die "$host_message Run the --enroll --upgrade command on the VPS first, then run this upgrade again. Nothing on this controller was changed."
    elif (( unverified )) && [[ -t 0 ]]; then
      say "The saved fingerprint $fingerprint has not been verified yet."
      read -r -p 'Paste the fingerprint printed on that VPS (Enter keeps the saved one): ' typed
      [[ -z $typed ]] || fingerprint=$typed
    fi
  elif (( upgrade )); then
    die 'This installation has no saved enrollment; finish the guided install first.'
  else
    [[ -t 0 ]] || die 'Separate controller enrollment requires an interactive terminal.'
    say 'On the Pangolin VPS, download the same reviewed setup script and run:'
    printf "sudo bash setup_backup_update_manager.sh --enroll --version %q --stack %q --public-key %q\n" "$version" "$stack" "$public_key"
    read -r -p 'Paste the fingerprint printed on that VPS: ' fingerprint
  fi
fi
[[ $fingerprint =~ ^SHA256:[A-Za-z0-9+/]{43}$ ]] || die 'Enter the verified SHA256 host fingerprint.'
printf '%s\n' "$fingerprint" > "$work/enrollment"
record "$work/enrollment" "$install_dir/enrollment"
render_compose "$image" > "$work/compose.yml"
if (( upgrade )); then
  check_upgrade_compose
  replace_file "$work/compose.yml" "$install_dir/compose.yml" 600 0
else
  record "$work/compose.yml" "$install_dir/compose.yml"
fi
: > "$work/empty-env"
write_once "$work/empty-env" "$install_dir/empty.env" 600 0
compose() { docker compose --env-file "$install_dir/empty.env" --project-directory "$install_dir" -p "$project" -f "$install_dir/compose.yml" "$@"; }
compose config --quiet
compose up -d
if [[ ! -e $verified ]] || (( ! upgrade )); then
  # Before the host is saved: sign in from the controller's own network with
  # the pinned fingerprint and ask pabu-host for its release.
  if ! check_host; then
    case $host_reason in
      host_key)
        [[ $mode == same-host ]] || die "$host_message Check the fingerprint printed on the VPS, then run this command again; it asks for the fingerprint again because none has been verified."
        die "$host_message";;
      unreachable|timeout)
        if [[ $mode == same-host ]]; then
          die "$host_message A host firewall may drop SSH from Docker networks. Allow only $host_subnet to port $ssh_port, or run again with --source-ip set to an address of this VPS that $host_subnet can reach, or use a separate controller. Nothing was opened or changed; run the same command again after the fix."
        fi
        # Traffic to another machine leaves with this controller's own address, not the Docker subnet.
        die "$host_message Check that the VPS accepts SSH on port $ssh_port from this controller's address, without opening SSH to everyone. Nothing was changed on the VPS; run the same command again after the fix.";;
      sign_in) die "$host_message Run the printed --enroll command on the VPS first, then run this command again.";;
      helper) die "$host_message Run the --enroll command with --version $version on the VPS, then run this command again.";;
      *) die "$host_message";;
    esac
  fi
  printf '%s\n' "$fingerprint" > "$work/verified"
  if [[ -e $verified ]]; then same_file "$work/verified" "$verified" 600 0; else write_once "$work/verified" "$verified" 600 0; fi
  unverified=0
fi
# Pass authentication through curl's stdin (no secret in process args or stdout).
# api ROUTE OUTPUT [curl options] writes the answer to OUTPUT. On a refusal it
# sets api_error to the HTTP status and the controller's own reason.
api() {
  local route=$1 out=$2 code; shift 2
  api_error='the controller did not answer'
  code=$(printf 'user = "operator:%s"\n' "$(cat "$token_file")" | curl -q --config - --noproxy 127.0.0.1 --max-time 35 --silent --show-error -o "$out" -w '%{http_code}' -H "Origin: $origin" -H 'Content-Type: application/json' "$@" "$origin/api/v1/$route") || return 1
  [[ $code == 2[0-9][0-9] ]] && return 0
  api_error="HTTP $code: $(python3 -I - "$out" <<'PY'
import json,sys
try: reason=str(json.load(open(sys.argv[1],encoding='utf-8')).get('error',''))
except (OSError,ValueError,AttributeError): reason=''
print(''.join(c for c in reason if c.isprintable())[:300] or 'no reason given')
PY
)"
  return 1
}
ready=0
for ((i=0;i<40;i++)); do
  if api overview "$work/overview" 2>/dev/null; then ready=1; break; fi
  sleep 1
done
(( ready )) || die 'Controller is not ready. Check Compose status; no existing state was deleted.'
python3 -I -c 'import json,sys; assert json.load(open(sys.argv[1]))["version"]==sys.argv[2]' "$work/overview" "$version" || die 'Running controller version differs.'
api hosts "$work/hosts.json" || die "Could not list saved hosts ($api_error)."
python3 -I - "$source_ip" "$ssh_port" "$fingerprint" "$stack" <<'PY' > "$work/host.json"
import json,sys
ip,port,fp,stack=sys.argv[1:]
print(json.dumps({'name':'Pangolin','role':'source','ip':ip,'sshPort':int(port),'sshUser':'pabu','hostKeyFingerprint':fp,'credentialRef':'quickstart','stackPath':stack if stack!='/opt/pangolin' else ''}))
PY
existing=$(python3 -I - "$work/hosts.json" "$work/host.json" <<'PY'
import json,sys
hosts=json.load(open(sys.argv[1]))['hosts']; desired=json.load(open(sys.argv[2]))
matching=[h for h in hosts if h.get('credentialRef')=='quickstart']
if not matching:
    if hosts: sys.exit('Setup stopped: an existing inventory is present; refusing automatic changes.')
    print('new')
# The display name is the operator's to change in the dashboard; every connection field must still match.
elif len(matching)==1 and all(matching[0].get(k)==v for k,v in desired.items() if k!='name'):
    print(matching[0]['id'])
else: sys.exit('Setup stopped: the saved host differs; refusing to overwrite it.')
PY
)
if [[ $existing == new ]]; then
  api hosts "$work/saved.json" -X POST --data-binary "@$work/host.json" || die "The controller did not save the Pangolin host ($api_error)."
else
  python3 -I -c 'import json,sys; print(json.dumps(next(h for h in json.load(open(sys.argv[1]))["hosts"] if h["id"]==int(sys.argv[2]))))' "$work/hosts.json" "$existing" > "$work/saved.json"
fi
host_id=$(python3 -I -c 'import json,sys; print(json.load(open(sys.argv[1]))["id"])' "$work/saved.json")
python3 -I -c 'import json,sys; print(json.dumps({"revision":json.load(open(sys.argv[1]))["revision"],"privateKey":""}))' "$work/saved.json" > "$work/check.json"
api "hosts/$host_id/prerequisites" "$work/report.json" -X POST --data-binary "@$work/check.json" || die "Could not verify the pinned SSH host ($api_error). Check the address, port, verified fingerprint, and whether the controller Docker network can reach SSH. Do not open SSH broadly or disable your firewall."
python3 -I - "$work/report.json" <<'PY'
import json,sys
report=json.load(open(sys.argv[1]))
checks=report['result']['features']['backups']
if not checks['ready']:
    for c in checks['checks']:
        if not c['ok']: print('Missing: '+c['label']+'; '+c.get('fix',''),file=sys.stderr)
    sys.exit('Backup prerequisites are not ready; complete the displayed checks and rerun the installer.')
print('Pinned SSH and backup prerequisites verified.')
PY
if (( upgrade )); then
  replace_file "$work/plan" "$install_dir/plan" 600 0
  say "Upgraded from $old_version to $version at $origin. Saved settings, the backup schedule and archives were kept."
  say 'Open Settings > Backups & schedule and check that the next backup is scheduled.'
  exit 0
fi
say "Dashboard ready at $origin. From another computer, open a private SSH tunnel:"
say "ssh -N -o ExitOnForwardFailure=yes -L 127.0.0.1:$port:127.0.0.1:$port YOUR_USER@YOUR_CONTROLLER"
say "For private HTTPS or Tailscale, use the README access guide; never publish the plain HTTP port."
say "Retrieve the operator password privately: sudo cat $token_file"
say 'In Settings > Backups & schedule, save and verify the recovery key, choose the schedule, and activate. Then run the first backup. No backups or updates were enabled automatically.'
