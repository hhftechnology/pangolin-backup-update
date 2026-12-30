// Package hostcheck reads the prerequisites a Pangolin VPS needs for the
// controller's managed backups, upgrades and migrations, and turns any gap
// into a plain explanation with an install command for the host's Linux
// distribution. The probe is a fixed POSIX shell script that only reads.
package hostcheck

import (
	"bufio"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
)

// Script prints one key=value fact per line. It needs only a POSIX shell and
// coreutils, so it also works on a host that lacks Python or Docker. It never
// prints file contents, paths outside the fixed stack folder, or secrets.
const Script = `export LC_ALL=C PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
v() { printf '%s=%s\n' "$1" "$2"; }
osr() { sed -n "s/^$1=//p" /etc/os-release 2>/dev/null | head -n 1 | tr -d '"' | tr ' ' '_'; }
v os_id "$(osr ID)"
v os_like "$(osr ID_LIKE)"
v os_version "$(osr VERSION_ID)"
v arch "$(uname -m)"
d=/opt/pangolin
p=${d%/*}
uid=$(id -u)
H=/usr/local/libexec/pabu-host
if [ "$uid" != 0 ] && [ -z "$PABU_VIA_HELPER" ] && [ -x "$H" ] && command -v sudo >/dev/null 2>&1; then
  hs=$(sudo -n "$H" root check "$d" @HELPER_DIGEST@ 2>/dev/null) || hs=denied
  case "$hs" in
    ok) exec sudo -n "$H" root probe "$d";;
    stale|stack|config|denied) v helper "$hs";;
    *) v helper unknown;;
  esac
elif [ -z "$PABU_VIA_HELPER" ]; then
  v helper missing
fi
R=""
if [ -n "$PABU_VIA_HELPER" ] && [ "$uid" = 0 ]; then
  v uid "${SUDO_UID:-unknown}"
  v helper ok
  v sudo helper
elif [ "$uid" = 0 ]; then
  v uid 0
  v sudo root
elif command -v sudo >/dev/null 2>&1 && sudo -n true >/dev/null 2>&1; then
  v uid "$uid"; v sudo ok; R="sudo -n"
elif command -v sudo >/dev/null 2>&1; then
  v uid "$uid"; v sudo password
else
  v uid "$uid"; v sudo missing
fi
if command -v python3 >/dev/null 2>&1; then
  v python "$(python3 -I -c 'import sys;print("%d.%d"%sys.version_info[:2])' 2>/dev/null || echo broken)"
  if python3 -I -c 'import sqlite3' >/dev/null 2>&1; then v python_sqlite ok; else v python_sqlite missing; fi
else
  v python missing; v python_sqlite missing
fi
if command -v docker >/dev/null 2>&1; then
  if docker info >/dev/null 2>&1; then v docker ok
  elif [ -n "$R" ] && $R docker info >/dev/null 2>&1; then v docker sudo
  elif docker info 2>&1 | grep -qi 'permission denied'; then v docker denied
  else v docker down; fi
  if docker compose version --short 2>/dev/null | grep -Eq '^v?([2-9]|[1-9][0-9]+)\.'; then v compose ok; else v compose missing; fi
  v compose_version "$($R docker compose version --short 2>/dev/null | head -n 1 | tr -d v)"
else
  v docker missing; v compose missing
fi
if $R tar --acls --xattrs --version 2>/dev/null | head -n 1 | grep -q GNU; then v gnu_tar ok; else v gnu_tar missing; fi
if $R bash -c 'exit 0' >/dev/null 2>&1; then v bash ok; else v bash missing; fi
if $R sh -c 'for cmd in df du mv cut tail sort sha256sum find; do "$cmd" --version 2>/dev/null | grep -q GNU || exit 1; done'; then v tools ok; else v tools missing; fi
if [ -n "$R" ] && $R python3 -I -c 'import sqlite3,sys; sys.exit(sys.version_info < (3,8))' >/dev/null 2>&1; then v sudo_sqlite ok; fi
if $R python3 -I -c 'import grp,hashlib,json,pwd,ssl,sys; sys.exit(sys.version_info < (3,8))' >/dev/null 2>&1; then v move_python ok; else v move_python missing; fi
if $R docker info >/dev/null 2>&1 && $R docker compose start --help >/dev/null 2>&1; then
  v move_docker ok
  if $R docker compose start --help 2>/dev/null | grep -q -- '--wait-timeout'; then v compose_wait native; else v compose_wait poll; fi
else v move_docker missing; fi
if ports=$($R ss -Hlnut 'sport = :80 or sport = :443 or sport = :51820 or sport = :21820' 2>/dev/null); then
  v ss ok
  if [ -z "$ports" ]; then v ports free; else v ports busy; fi
else v ss missing; fi
v stack_dir "$d"
if $R test -e "$p/.pabu-stage" || $R test -L "$p/.pabu-stage"; then v stage busy; else v stage free; fi
if $R test -e "$p/.pabu-source" || $R test -L "$p/.pabu-source"; then v source busy; else v source free; fi
found=$($R docker ps --filter label=com.docker.compose.service=pangolin --format '{{.Label "com.docker.compose.project.working_dir"}}' 2>/dev/null | head -n 1)
case "$found" in /*) v found_stack "$found";; esac
if $R test -L "$d"; then v stack link; elif $R test -e "$d"; then v stack present; elif $R test -x "$p"; then v stack absent; else v stack unknown; fi
if [ -f "$d/docker-compose.yml" ] || { [ -n "$R" ] && $R test -f "$d/docker-compose.yml"; }; then v compose_file ok
else
  v compose_file missing
  for alt in compose.yaml compose.yml docker-compose.yaml; do
    if $R test -f "$d/$alt"; then v compose_alt "$alt"; break; fi
  done
fi
if $R test -f "$d/docker-compose.yml" && command -v python3 >/dev/null 2>&1 && $R docker compose version >/dev/null 2>&1; then
  set -- -f "$d/docker-compose.yml"
  if $R test -f "$d/docker-compose.override.yml"; then set -- "$@" -f "$d/docker-compose.override.yml"; fi
  $R docker compose --project-directory "$d" "$@" config --format json 2>/dev/null | python3 -I -c '
import json,os,sys
d=os.path.realpath(sys.argv[1]);p=json.load(sys.stdin)
named=any(p.get(k) for k in ("volumes","secrets","configs"))
out=0
for s in (p.get("services") or {}).values():
  for m in s.get("volumes") or []:
    if not isinstance(m,dict): continue
    if m.get("type")=="volume": named=True
    elif m.get("type")=="bind":
      if m.get("source") in ("/var/run/docker.sock","/run/docker.sock"): continue
      src=os.path.realpath(m.get("source") or "/")
      if src!=d and not src.startswith(d+"/"): out+=1
print("named_volumes="+("yes" if named else "no"))
print("outside_mounts=%d"%min(out,999))' "$d" 2>/dev/null
  $R docker compose --project-directory "$d" "$@" config --format json 2>/dev/null | $R python3 -I -c '` + StackLinksProgram + `' "$d" probe 2>/dev/null
fi
db="$d/config/db/db.sqlite"
if [ -f "$db" ] && [ -r "$db" ] && [ -r "$d/config/db" ]; then v db readable
elif [ -n "$R" ] && $R test -f "$db"; then v db sudo
elif [ -e "$db" ]; then v db unreadable
else v db missing; fi
if [ -f "$db" ] || { [ -n "$R" ] && $R test -f "$db"; }; then
  # ok, busy (locked by a writer for a while) or bad (not a database it can read).
  db_open=$($R python3 -I -c 'import sqlite3,sys
try:
  c=sqlite3.connect("file:"+sys.argv[1]+"?mode=ro",uri=True,timeout=3); c.execute("select count(*) from sqlite_master").fetchone(); print("ok")
except sqlite3.OperationalError as e:
  print("busy" if "locked" in str(e) or "busy" in str(e) else "bad")
except Exception:
  print("bad")' "$db" 2>/dev/null) || db_open=
  case $db_open in ok|busy|bad) v db_open "$db_open";; esac
fi
cfg="$d/config/config.yml"
if $R test -L "$cfg"; then v config_file link
elif [ -f "$cfg" ] || { [ -n "$R" ] && $R test -f "$cfg"; }; then v config_file ok
elif $R test -e "$cfg"; then v config_file other
else v config_file missing; fi
if [ -d "$d" ] && [ -w "$d" ]; then v stack_write ok
elif [ -n "$R" ] && $R test -d "$d" && $R test -w "$d"; then v stack_write sudo
else v stack_write no; fi
if ! $R test -L "$d" && $R test -d "$d/config"; then
  if links=$($R python3 -I -c '` + StockConfigLinksProgram + `' "$d" 2>/dev/null); then
    v config_links "$links"
  elif links=$($R find "$d/config" -type l -print -quit 2>/dev/null); then
    if [ -n "$links" ]; then v config_links yes; else v config_links no; fi
  fi
  if size=$($R du -sk "$d/config" 2>/dev/null); then
    v config_bytes "$(printf '%s\n' "$size" | awk '{printf "%.0f", $1*1024}')"
  fi
  if size=$($R du -sb "$d" 2>/dev/null); then v stack_bytes "${size%%[[:space:]]*}"; fi
fi
v opt_free "$(df -Pk "$p" 2>/dev/null | awk 'NR==2{printf "%.0f", $4*1024}')"
v done 1`

// Facts are the probe's parsed answers.
type Facts map[string]string

var (
	keyPattern   = regexp.MustCompile(`^[a-z_]{1,32}$`)
	pathPattern  = regexp.MustCompile(`^(/[A-Za-z0-9._-]+)+$`)
	valuePattern = regexp.MustCompile(`^[A-Za-z0-9._-]{0,64}$`)
	userPattern  = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)
)

// MaxOutput bounds what the controller reads from the probe.
const MaxOutput = 4 << 10

// Parse reads the probe output. It ignores unknown keys and drops any value
// that is not a short plain token, so remote text never reaches the UI.
func Parse(r io.Reader) (Facts, error) {
	facts := Facts{}
	limited := &io.LimitedReader{R: r, N: MaxOutput + 1}
	scanner := bufio.NewScanner(limited)
	for scanner.Scan() {
		key, value, ok := strings.Cut(scanner.Text(), "=")
		if !ok || !keyPattern.MatchString(key) {
			continue
		}
		if key == "stack_dir" || key == "found_stack" {
			if !ValidStackPath(value) {
				continue
			}
		} else if !valuePattern.MatchString(value) {
			continue
		}
		facts[key] = value
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if limited.N == 0 || facts["done"] != "1" {
		return nil, fmt.Errorf("incomplete host check output")
	}
	return facts, nil
}

// Check is one prerequisite and, when it is missing, how to fix it.
type Check struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail,omitempty"`
	Fix    string `json:"fix,omitempty"`
}

// Feature groups the checks one controller feature needs.
type Feature struct {
	Ready  bool    `json:"ready"`
	Checks []Check `json:"checks"`
}

// Result is the evaluated report for one host.
type Result struct {
	OS       string             `json:"os"`
	Family   string             `json:"family"`
	Features map[string]Feature `json:"features"`
}

// Feature names.
const (
	Backups              = "backups"
	Upgrades             = "upgrades"
	MigrationSource      = "migrationSource"
	MigrationDestination = "migrationDestination"
)

// Family groups distributions that share package commands.
func Family(f Facts) string {
	ids := append([]string{f["os_id"]}, strings.Split(f["os_like"], "_")...)
	for _, id := range ids {
		switch id {
		case "debian", "ubuntu", "raspbian", "linuxmint", "pop":
			return "debian"
		case "fedora", "rhel", "centos", "rocky", "almalinux", "ol", "amzn":
			return "rhel"
		case "alpine":
			return "alpine"
		case "arch", "manjaro":
			return "arch"
		case "opensuse", "opensuse-leap", "opensuse-tumbleweed", "sles", "suse":
			return "suse"
		}
	}
	return "unknown"
}

var packageCommands = map[string]map[string]string{
	"debian": {"docker": "sudo apt-get update && sudo apt-get install -y docker-ce docker-ce-cli containerd.io docker-buildx-plugin docker-compose-plugin", "bash": "sudo apt-get install -y bash", "tools": "sudo apt-get install -y coreutils findutils", "python": "sudo apt-get update && sudo apt-get install -y python3", "tar": "sudo apt-get install -y tar",
		"ss": "sudo apt-get install -y iproute2", "compose": "sudo apt-get update && sudo apt-get install -y docker-compose-plugin",
		"sudo": "su -c 'apt-get update && apt-get install -y sudo'"},
	"rhel": {"docker": "sudo dnf install -y docker-ce docker-ce-cli containerd.io docker-buildx-plugin docker-compose-plugin && sudo systemctl enable --now docker", "bash": "sudo dnf install -y bash", "tools": "sudo dnf install -y coreutils findutils", "python": "sudo dnf install -y python3", "tar": "sudo dnf install -y tar", "ss": "sudo dnf install -y iproute",
		"compose": "sudo dnf install -y docker-compose-plugin", "sudo": "su -c 'dnf install -y sudo'"},
	"alpine": {"bash": "sudo apk add bash", "tools": "sudo apk add coreutils findutils", "python": "sudo apk add python3", "tar": "sudo apk add tar", "ss": "sudo apk add iproute2-ss",
		"compose": "sudo apk add docker-cli-compose", "sudo": "su -c 'apk add sudo'",
		"docker": "sudo apk add docker docker-cli-compose && sudo rc-update add docker default && sudo service docker start"},
	"arch": {"bash": "sudo pacman -S --needed bash", "tools": "sudo pacman -S --needed coreutils findutils", "python": "sudo pacman -S --needed python", "tar": "sudo pacman -S --needed tar", "ss": "sudo pacman -S --needed iproute2",
		"compose": "sudo pacman -S --needed docker-compose", "sudo": "su -c 'pacman -S --needed sudo'",
		"docker": "sudo pacman -S --needed docker docker-compose && sudo systemctl enable --now docker"},
	"suse": {"bash": "sudo zypper install -y bash", "tools": "sudo zypper install -y coreutils findutils", "python": "sudo zypper install -y python3", "tar": "sudo zypper install -y tar", "ss": "sudo zypper install -y iproute2",
		"compose": "sudo zypper install -y docker-compose", "sudo": "su -c 'zypper install -y sudo'",
		"docker": "sudo zypper install -y docker docker-compose && sudo systemctl enable --now docker"},
}

func install(family, what string) string {
	if cmd := packageCommands[family][what]; cmd != "" {
		return cmd
	}
	names := map[string]string{"bash": "Bash", "tools": "GNU coreutils and findutils", "python": "python3", "tar": "GNU tar", "ss": "iproute2 (ss)", "compose": "the Docker Compose v2 plugin", "sudo": "sudo", "docker": "Docker Engine"}
	return "Install " + names[what] + " with your distribution's package manager."
}

// HelperRelease is the controller's release version, used to download the
// matching pabu-host helper. It stays empty for a development build.
var HelperRelease = ""

var releasePattern = regexp.MustCompile(`^[0-9]{1,4}\.[0-9]{1,4}\.[0-9]{1,4}$`)

// helperSetup is the administrator command that installs the pabu-host
// helper, lists the Pangolin folder it may act on, and lets the SSH user run
// only the helper through sudo. visudo checks the rule before replacing the
// drop-in, so it also replaces an older rule that allowed every command.
func helperSetup(f Facts, user, dir string) string {
	if !userPattern.MatchString(user) || user == "root" {
		user = "<ssh-user>"
	}
	if !ValidStackPath(dir) {
		dir = DefaultStack
	}
	arch := "amd64"
	if f["arch"] == "aarch64" || f["arch"] == "arm64" {
		arch = "arm64"
	}
	file := "pabu-host"
	get := ""
	if releasePattern.MatchString(HelperRelease) {
		file = "pabu-host-linux-" + arch
		base := "https://github.com/hhftechnology/pangolin-backup-update/releases/download/v" + HelperRelease + "/"
		get = "cd \"$(mktemp -d)\" && curl -fsSLO " + base + file + " -fsSLO " + base + "SHA256SUMS.txt && grep ' ./" + file + "$' SHA256SUMS.txt | sha256sum -c - && "
	}
	return get + "sudo install -D -o root -g root -m 0755 " + file + " /usr/local/libexec/pabu-host" +
		" && sudo install -d -o root -g root -m 0755 /etc/pabu-host" +
		" && echo '{\"stacks\":[\"" + dir + "\"]}' | sudo tee /etc/pabu-host/root.json >/dev/null" +
		" && echo '" + user + " ALL=(root) NOPASSWD: /usr/local/libexec/pabu-host root *' | sudo EDITOR='tee' visudo -f /etc/sudoers.d/pangolin-backup"
}

// SudoNote explains what the helper setup grants, beside the command.
const SudoNote = "Run this once as an administrator. It installs the pabu-host helper and lets the SSH user run only that helper as root, for the backup, update and move steps this dashboard knows. It does not allow other commands."

// helperDetail explains why an installed helper could not be used.
func helperDetail(f Facts, dir string) string {
	switch f["helper"] {
	case "stale":
		return "The pabu-host helper on this VPS comes from another release. Install the one that matches this dashboard."
	case "stack":
		return "The pabu-host helper does not list " + dir + " in /etc/pabu-host/root.json."
	case "owner":
		return "The pabu-host helper refuses " + dir + " because it, or a folder above it, can be changed by someone other than root. Keep Pangolin in a folder like /opt/pangolin that only root can change."
	case "config":
		return "/etc/pabu-host/root.json is missing, not valid, or can be changed by someone other than root."
	case "denied":
		return "The pabu-host helper is installed, but sudo does not let the SSH user run it without a password."
	}
	return ""
}

func addUser(family string) string {
	if family == "debian" {
		return "sudo adduser --disabled-password --gecos '' pabu && sudo install -d -m 700 -o pabu -g pabu /home/pabu/.ssh"
	}
	return "sudo useradd -m pabu && sudo install -d -m 700 -o pabu -g pabu /home/pabu/.ssh"
}

func number(f Facts, key string) (int64, bool) {
	n, err := strconv.ParseInt(f[key], 10, 64)
	return n, err == nil && n >= 0
}

func pythonVersion(f Facts) (major, minor int, ok bool) {
	a, b, found := strings.Cut(f["python"], ".")
	if !found {
		return 0, 0, false
	}
	x, err1 := strconv.Atoi(a)
	y, err2 := strconv.Atoi(b)
	return x, y, err1 == nil && err2 == nil
}

// MinPython is the oldest Python the controller's remote scripts support.
var MinPython = [2]int{3, 8}

func gib(n int64) string { return strconv.FormatFloat(float64(n)/(1<<30), 'f', 1, 64) + " GiB" }

// Evaluate turns facts into per-feature checks for the given SSH user.
func Evaluate(f Facts, user string) Result {
	family := Family(f)
	osName := strings.TrimSpace(strings.ReplaceAll(f["os_id"]+" "+f["os_version"], "_", " "))
	if osName == "" {
		osName = "unknown Linux"
	}
	root := f["uid"] == "0" || user == "root"
	dir := f["stack_dir"]
	if !ValidStackPath(dir) {
		dir = DefaultStack
	}
	parent := StackParent(dir)

	python := Check{ID: "python", Label: fmt.Sprintf("Python %d.%d or newer", MinPython[0], MinPython[1])}
	if major, minor, ok := pythonVersion(f); ok {
		python.Detail = "Found Python " + f["python"]
		python.OK = major > MinPython[0] || (major == MinPython[0] && minor >= MinPython[1])
		if !python.OK {
			python.Fix = "Upgrade the VPS to a release that ships Python 3.8 or newer (for example Debian 11+, Ubuntu 20.04+, Rocky 9)."
		}
	} else {
		python.Detail = "python3 was not found"
		python.Fix = install(family, "python")
	}
	sqlite := Check{ID: "python_sqlite", Label: "Python sqlite3 module", OK: f["python_sqlite"] == "ok"}
	if !sqlite.OK {
		sqlite.Fix = install(family, "python")
	}
	fix := helperSetup(f, user, dir)
	sudoCheck := Check{ID: "sudo", Label: "Root access for the SSH user through the pabu-host helper", OK: f["sudo"] == "ok" || f["sudo"] == "helper"}
	switch f["sudo"] {
	case "helper":
		sudoCheck.Detail = "Through the pabu-host helper, limited to this dashboard's steps"
	case "ok":
		sudoCheck.Detail = "Full passwordless sudo works. The pabu-host helper allows only this dashboard's steps."
		if d := helperDetail(f, dir); d != "" {
			sudoCheck.Detail += " " + d
		}
	case "root":
		sudoCheck.Detail = "Signed in as root"
	case "missing":
		sudoCheck.Detail = "sudo is not installed"
		sudoCheck.Fix = install(family, "sudo")
	default:
		sudoCheck.Detail = SudoNote
		if d := helperDetail(f, dir); d != "" {
			sudoCheck.Detail = d + " " + SudoNote
		}
		sudoCheck.Fix = fix
	}
	uid, validUID := number(f, "uid")
	nonRoot := Check{ID: "non_root", Label: "A non-root SSH user", OK: !root && validUID && uid > 0}
	if !nonRoot.OK {
		nonRoot.Detail = "This feature refuses to sign in as root"
		nonRoot.Fix = "Create a dedicated user, add your public key to its ~/.ssh/authorized_keys and save it as the SSH user: " + addUser(family)
	}
	dockerFix := install(family, "docker")
	docker := Check{ID: "docker", Label: "Docker Engine"}
	switch f["docker"] {
	case "ok":
		docker.OK, docker.Detail = true, "Usable by the SSH user"
	case "sudo":
		docker.OK, docker.Detail = true, "Usable through sudo"
	case "denied":
		docker.Detail = "Installed, but the SSH user cannot use it"
		docker.Fix = fix
	case "down":
		docker.Detail = "Installed, but the Docker service is not running"
		docker.Fix = "sudo systemctl enable --now docker"
		if family == "alpine" {
			docker.Fix = "sudo rc-update add docker default && sudo service docker start"
		}
	default:
		docker.Detail = "docker was not found"
		docker.Fix = dockerFix
	}
	compose := Check{ID: "compose", Label: "Docker Compose v2", OK: f["compose"] == "ok"}
	if !compose.OK {
		compose.Fix = install(family, "compose")
	}
	if family == "debian" || family == "rhel" {
		const repo = "Enable the official Docker package repository for this distribution first. Check for conflicting packages before installing."
		if f["docker"] == "missing" {
			docker.Detail += ". " + repo
		}
		if !compose.OK {
			compose.Detail = repo
		}
	}
	bash := Check{ID: "bash", Label: "Bash", OK: f["bash"] == "ok"}
	if !bash.OK {
		bash.Fix = install(family, "bash")
	}
	tools := Check{ID: "tools", Label: "GNU coreutils and findutils", OK: f["tools"] == "ok"}
	if !tools.OK {
		tools.Fix = install(family, "tools")
	}
	movePython := python
	if python.OK && f["move_python"] != "ok" {
		movePython.OK = false
		movePython.Label = "Python 3.8+ with SSL and Unix account modules under sudo"
		movePython.Detail = "The migration interpreter could not load its required modules."
		movePython.Fix = install(family, "python")
	}
	tar := Check{ID: "gnu_tar", Label: "GNU tar", OK: f["gnu_tar"] == "ok"}
	if !tar.OK {
		tar.Fix = install(family, "tar")
	}
	ss := Check{ID: "ss", Label: "ss (iproute2)", OK: f["ss"] == "ok"}
	if !ss.OK {
		ss.Fix = install(family, "ss")
	}
	moveCompose := compose
	if docker.OK && compose.OK && f["move_docker"] != "ok" {
		moveCompose.OK = false
		moveCompose.Detail = "Docker or Docker Compose did not answer under sudo."
		moveCompose.Fix = "Check the administrator's Docker and Compose installation with sudo -n docker compose start --help."
	} else if moveCompose.OK && f["compose_wait"] == "poll" {
		version := f["compose_version"]
		if version == "" {
			version = "on this VPS"
		}
		moveCompose.Detail = "Docker Compose " + version + " can't wait for services itself, so moves check for up to 3 minutes that containers are running and healthy where they have a health check. Rolling back the source starts its existing containers and requires the same ones; the destination's containers are created with up -d. Installing Docker's own Compose plugin is not needed."
	}
	ports := Check{ID: "ports", Label: "Ports 80, 443, 51820 and 21820 available", OK: f["ports"] == "free"}
	if !ports.OK {
		ports.Fix = "Check listeners with sudo ss -lnutp on the receiving VPS. Resolve port conflicts before moving."
	}
	staging := func(id, path string) Check {
		c := Check{ID: id, Label: path + " is unused", OK: f[id] == "free"}
		if !c.OK {
			c.Fix = "Review the previous move and preserve its recovery files before clearing this location."
		}
		return c
	}
	stack := Check{ID: "stack", Label: "Pangolin installed in " + dir, OK: f["stack"] == "present" && f["compose_file"] == "ok"}
	if !stack.OK {
		stack.Detail = dir + "/docker-compose.yml was not found"
		stack.Fix = "Install Pangolin with its official installer, or set this VPS's Pangolin folder on Hosts & DNS."
		if found := f["found_stack"]; found != "" && found != dir {
			stack.Detail = "Pangolin is running from " + found
			stack.Fix = "Set the Pangolin folder for this VPS to " + found + " on Hosts & DNS, then check again."
		} else if alt := f["compose_alt"]; f["stack"] == "present" && composeVariant(alt) {
			// A valid stack in a layout this version does not manage. Say
			// exactly what differs, and leave the stack alone.
			stack.Detail = dir + " uses " + alt + ", not docker-compose.yml as Pangolin's installer writes it. Backups, updates and moves only manage the installer's layout."
			stack.Fix = "Nothing was changed. Keep this stack as it is: renaming its Compose file changes how you run it. Use a standard Pangolin folder for managed backups and updates."
		}
	}
	// Moves copy only the Pangolin folder, and backups hold only its files,
	// so data the stack keeps in named volumes or mounts elsewhere is left out.
	// Only confirmed named volumes or outside mounts block a move, since the
	// move step refuses them itself and an older helper reports neither.
	outside, _ := strconv.Atoi(f["outside_mounts"])
	confirmed := f["named_volumes"] == "yes" || outside > 0
	mounts := Check{ID: "stack_mounts", Label: "Stack data only in " + dir, OK: !confirmed}
	if confirmed {
		mounts.Detail = mountDetail(f["named_volumes"] == "yes", outside)
		mounts.Fix = "Moves copy only " + dir + ". Put that data inside the folder first, or move this stack by hand."
	} else if f["named_volumes"] == "" {
		mounts.Detail = "Could not read the stack's Compose mounts. The move checks them again before it changes anything."
	}
	// Moves keep CrowdSec's stock hub and data links and refuse every other
	// link, device, pipe or socket. Only a confirmed one blocks here, since
	// the move step checks again before it stops anything.
	stackLinks := Check{ID: "stack_links", Label: "Only CrowdSec's own links in " + dir, OK: f["stack_links"] != "other"}
	switch f["stack_links"] {
	case "other":
		stackLinks.Detail = dir + " holds a link, device, pipe or socket that a move can't copy safely. Moves keep only the links CrowdSec's stock image makes in its config and data folders, and the same links in the updater's recovery copies under .pabu/."
		stackLinks.Fix = "List them with: sudo find " + dir + " ! -type d ! -type f   then replace each with the real file or folder, or move it out of " + dir + "."
	case "crowdsec":
		stackLinks.Detail = "CrowdSec's own hub and data links are kept as they are"
	case "none":
	default:
		stackLinks.Detail = "Could not inspect the links in " + dir + ". The move checks them again before it changes anything."
	}
	backupMounts := Check{ID: mounts.ID, Label: mounts.Label, OK: true}
	if confirmed {
		backupMounts.Detail = mounts.Detail + " Backups don't include that data, so back it up separately."
	}
	empty := Check{ID: "stack_absent", Label: dir + " is unused", OK: f["stack"] == "absent"}
	if !empty.OK {
		empty.Detail = "Could not confirm that " + dir + " is unused"
		empty.Fix = "Use a fresh VPS where " + parent + " exists. Preserve any existing stack."
	}
	db := Check{ID: "db", Label: "Pangolin database is readable"}
	switch f["db"] {
	case "readable":
		db.OK = true
	case "sudo":
		db.OK, db.Detail = true, "Readable through sudo"
	case "unreadable":
		db.Detail = "The SSH user cannot read " + dir + "/config/db/db.sqlite"
		db.Fix = fix
	default:
		db.Detail = dir + "/config/db/db.sqlite was not found"
		db.Fix = "Use the SQLite edition of Pangolin, installed in " + dir + "."
	}
	// Backups copy Pangolin's config file with the database, so a stack
	// without it is refused here rather than by the first backup.
	config := Check{ID: "config_file", Label: "Pangolin config file in " + dir + "/config", OK: true}
	switch f["config_file"] {
	case "ok", "":
		// An answer from an older probe can't say, and the backup checks again.
	case "link":
		config.OK = false
		config.Detail = dir + "/config/config.yml is a symbolic link. Backups copy only real files."
		config.Fix = "Replace the link with the real config.yml, then check again."
	case "other":
		config.OK = false
		config.Detail = dir + "/config/config.yml is not a regular file."
		config.Fix = "Put Pangolin's config.yml back in " + dir + "/config, then check again."
	default:
		config.OK = false
		config.Detail = dir + "/config/config.yml was not found. Pangolin keeps its settings there, and backups copy it with the database."
		config.Fix = "Restore config.yml in " + dir + "/config from your own copy, or set the right Pangolin folder for this VPS on Hosts & DNS, then check again."
	}
	// Only a database the SSH user can read is called damaged; an unreadable
	// one keeps its access diagnostic and the helper fix.
	switch {
	case !db.OK:
	case f["db_open"] == "bad":
		db.OK = false
		db.Detail = dir + "/config/db/db.sqlite is not a SQLite database the backup can open"
		db.Fix = "Check that this Pangolin uses SQLite and that the file isn't damaged, then check again."
	case f["db_open"] == "busy":
		// A writer held the lock for the whole wait; the file itself may be fine.
		db.OK = false
		db.Detail = dir + "/config/db/db.sqlite stayed locked by another process, so it could not be read just now"
		db.Fix = "Wait for Pangolin to finish what it is writing, then check again. If it stays locked, restart Pangolin."
	}
	write := Check{ID: "stack_write", Label: "Stack folder is writable", OK: f["stack_write"] == "ok" || f["stack_write"] == "sudo"}
	if !write.OK {
		write.Fix = fix
	}
	// Backups keep CrowdSec's stock links in config/crowdsec and refuse every
	// other link, device, pipe or socket. Updates are held on the same check,
	// although their snapshot copies only Pangolin's own files, so an update
	// never starts on a stack that backups cannot copy.
	links := Check{ID: "config_links", Label: "Only CrowdSec's own links in " + dir + "/config", OK: f["config_links"] == "no" || f["config_links"] == "crowdsec"}
	switch f["config_links"] {
	case "no":
	case "crowdsec":
		links.Detail = "CrowdSec's own hub and data links are kept as they are"
	case "yes":
		links.Detail = dir + "/config holds a link, device, pipe or socket that backups can't copy safely, so backups and updates are held. Backups keep only the links CrowdSec's stock image makes in config/crowdsec."
		links.Fix = "List them with: sudo find " + dir + "/config ! -type d ! -type f   then replace each with the real file or folder."
	default:
		links.Detail = "Could not inspect " + dir + "/config"
		links.Fix = fix
	}
	// Backups copy the config folder too. Only a confirmed link blocks them,
	// since a backup that cannot inspect the folder still tries and reports.
	backupLinks := links
	backupLinks.OK = f["config_links"] != "yes"
	if backupLinks.OK && f["config_links"] != "crowdsec" {
		backupLinks.Detail, backupLinks.Fix = "", ""
	}
	free, freeOK := number(f, "opt_free")
	space := func(id, label, key string, factor int64) Check {
		c := Check{ID: id, Label: label}
		size, ok := number(f, key)
		if !ok || !freeOK || size > 1<<60 {
			c.Detail = "Could not measure the stack size and free space"
			c.Fix = fix
			return c
		}
		need := size*factor + 1<<30
		c.OK = free >= need
		c.Detail = "Needs " + gib(need) + ", " + gib(free) + " free on " + parent
		if !c.OK {
			c.Fix = "Free disk space on the VPS (check with: df -h " + parent + "), or grow the disk."
		}
		return c
	}
	freeDest := Check{ID: "disk", Label: "Free space on " + parent, OK: freeOK && free >= 1<<30}
	if freeOK {
		freeDest.Detail = gib(free) + " free on " + parent
	}
	if !freeDest.OK {
		freeDest.Fix = "Free disk space on the VPS (check with: df -h " + parent + "), or grow the disk."
	}

	// The administrator's Python can differ from the SSH user's interpreter.
	sqliteFor := func(sudo bool) Check {
		if sudo && sqlite.OK && !UsesHelper(f) && (f["sudo"] != "ok" || f["sudo_sqlite"] != "ok") {
			return Check{ID: "sudo_sqlite", Label: "Python 3.8+ with sqlite3 under sudo", Fix: install(family, "python")}
		}
		return sqlite
	}
	features := map[string]Feature{
		Backups:              feature(stack, config, db, python, sqliteFor(DatabaseNeedsSudo(f)), backupLinks, backupMounts),
		Upgrades:             feature(nonRoot, stack, config, db, python, sqliteFor(NeedsSudo(f)), docker, compose, write, links, space("disk", "Free space for the pre-update snapshot", "config_bytes", 2)),
		MigrationSource:      feature(nonRoot, sudoCheck, stack, config, mounts, stackLinks, movePython, bash, tools, docker, moveCompose, tar, staging("source", parent+"/.pabu-source"), space("disk", "Free space for the stack copy", "stack_bytes", 2)),
		MigrationDestination: feature(nonRoot, sudoCheck, empty, movePython, bash, tools, docker, moveCompose, tar, ss, ports, staging("stage", parent+"/.pabu-stage"), freeDest),
	}
	return Result{OS: osName, Family: family, Features: features}
}

// composeVariant reports a Compose file name other than docker-compose.yml.
func composeVariant(name string) bool {
	return name == "compose.yaml" || name == "compose.yml" || name == "docker-compose.yaml"
}

func mountDetail(named bool, n int) string {
	switch {
	case named && n > 0:
		return fmt.Sprintf("The stack uses named volumes and %d mount(s) outside the folder.", n)
	case named:
		return "The stack uses named volumes, secrets or configs."
	default:
		return fmt.Sprintf("The stack mounts %d path(s) outside the folder.", n)
	}
}

// CheckMoveSpace applies the same capacity requirement as the offline copy
// once the source and receiving host have been checked as a pair.
func (r Result) CheckMoveSpace(source, destination Facts) {
	size, ok := number(source, "stack_bytes")
	free, measured := number(destination, "opt_free")
	if !ok || size > 1<<60 || !measured {
		return
	}
	needed := 3*size + (1 << 30)
	dest := r.Features[MigrationDestination]
	for i, c := range dest.Checks {
		if c.ID == "disk" && free < needed {
			dest.Ready = false
			dest.Checks[i].OK = false
			dest.Checks[i].Detail = "This move needs " + gib(needed) + ", " + gib(free) + " free"
			dest.Checks[i].Fix = "Free space on the receiving VPS or grow its disk, then check the move again."
			r.Features[MigrationDestination] = dest
			return
		}
	}
}

func feature(checks ...Check) Feature {
	ready := true
	for _, c := range checks {
		ready = ready && c.OK
	}
	return Feature{Ready: ready, Checks: checks}
}

// NeedsSudo reports whether a script that drives Docker and writes the stack
// must run through sudo for this host.
func NeedsSudo(f Facts) bool {
	if f["uid"] == "0" {
		return false
	}
	return f["docker"] != "ok" || f["stack_write"] != "ok" || f["db"] != "readable" || f["config_links"] == ""
}

// DatabaseNeedsSudo reports whether the backup snapshot must use sudo.
func DatabaseNeedsSudo(f Facts) bool { return f["uid"] != "0" && f["db"] == "sudo" }

// HelperDigest identifies the controller's scripts. The probe hands over to
// the pabu-host helper only when the helper carries the same scripts. The
// hostops package sets it.
var HelperDigest = "none"

// UsesHelper reports that the probe ran through the pabu-host helper, so
// every root operation must go through the helper too.
func UsesHelper(f Facts) bool { return f["sudo"] == "helper" }

// DefaultStack is where Pangolin's official installer puts the stack.
const DefaultStack = "/opt/pangolin"

// ValidStackPath accepts a clean absolute folder at least two levels deep,
// made only of letters, digits, dots, dashes and underscores. The path is
// quoted into remote scripts, so it must never contain quotes or spaces.
func ValidStackPath(p string) bool {
	if len(p) < 3 || len(p) > 200 || !pathPattern.MatchString(p) || strings.Count(p, "/") < 2 {
		return false
	}
	for _, part := range strings.Split(p[1:], "/") {
		if part == "." || part == ".." || strings.HasPrefix(part, "-") {
			return false
		}
	}
	return true
}

// StackDir returns the saved stack folder, or the default when none is set.
func StackDir(saved string) string {
	if saved == "" {
		return DefaultStack
	}
	return saved
}

// StackParent is the folder that holds the stack and the move's staging folders.
func StackParent(dir string) string {
	return dir[:strings.LastIndex(dir, "/")]
}

// Command wraps Script so a plain SSH exec runs it under sh as the SSH user.
func Command() string {
	return CommandFor(DefaultStack)
}

// CommandFor checks the stack in dir. An invalid dir falls back to the default.
func CommandFor(dir string) string {
	if !ValidStackPath(dir) {
		dir = DefaultStack
	}
	script := strings.Replace(Script, "d=/opt/pangolin\n", "d="+dir+"\n", 1)
	script = strings.Replace(script, "@HELPER_DIGEST@", HelperDigest, 1)
	return "sh -c '" + strings.ReplaceAll(script, "'", `'"'"'`) + "'"
}

// Missing lists the labels of the failed checks of one feature.
func (r Result) Missing(feature string) []string {
	var out []string
	for _, c := range r.Features[feature].Checks {
		if !c.OK {
			out = append(out, c.Label)
		}
	}
	return out
}
