package hostops

import "github.com/hhftechnology/pangolin-backup-update/internal/hostcheck"

// The fixed scripts the controller runs on a VPS. The controller and the
// pabu-host helper share them, so the helper can run each one as root by
// name without ever accepting script text from the network.

const ReadMoveAccess = `python3 -I -c '
import grp,json,os,pwd,stat
path=os.environ["S"]
s=os.lstat(path)
mode=stat.S_IMODE(s.st_mode)
if os.geteuid()!=0 or not stat.S_ISDIR(s.st_mode) or os.path.realpath(path)!=path: raise SystemExit(1)
if mode & 0o700 != 0o700 or mode & 0o7002: raise SystemExit(1)
print(json.dumps(dict(path=path,owner=pwd.getpwuid(s.st_uid).pw_name,group=grp.getgrgid(s.st_gid).gr_name,uid=s.st_uid,gid=s.st_gid,mode=format(mode,"04o"))))
'`

const CheckMoveAccess = `python3 -I -c '
import grp,json,os,pwd,sys
a=json.load(sys.stdin)
if os.geteuid()!=0 or os.environ.get("SUDO_USER")!=a["sshUser"]: sys.exit(1)
if pwd.getpwnam(a["owner"]).pw_uid!=a["uid"] or grp.getgrnam(a["group"]).gr_gid!=a["gid"]: sys.exit(1)
if pwd.getpwuid(a["uid"]).pw_name!=a["owner"] or grp.getgrgid(a["gid"]).gr_name!=a["group"]: sys.exit(1)
parent=os.environ["P"]
s=os.stat(parent)
if os.path.realpath(parent)!=parent or s.st_uid!=0 or s.st_mode & 0o022: sys.exit(1)
if os.statvfs(parent).f_flag & os.ST_RDONLY or not os.access(parent,os.W_OK|os.X_OK): sys.exit(1)
if a["path"]!=os.environ["S"] or os.path.lexists(a["path"]) or os.path.lexists(parent+"/.pabu-stage"): sys.exit(1)
'`

const CheckPeers = `cd "$S"
python3 -I -c '
import hashlib,json,subprocess,sys,time
def compose(*args):
    return subprocess.check_output(["docker","compose",*args], text=True, timeout=12)
checks=json.load(sys.stdin)
services=json.loads(compose("config","--format","json"))["services"]
running=set(compose("ps","--status","running","--services").splitlines())
if set(services)!=running: sys.exit(1)
guards=[k for k,v in services.items() if k=="crowdsec" or "crowdsecurity/crowdsec" in v.get("image","")]
if guards != (["crowdsec"] if checks.get("crowdSecDenySHA256") else []): sys.exit(1)
rows=compose("exec","-T","gerbil","wg","show","wg0","latest-handshakes")
now=int(time.time())
peers={hashlib.sha256(k.encode()).hexdigest() for k,t in (line.split() for line in rows.splitlines()) if 0 <= now-int(t) <= 180}
for r in checks["routes"]:
    if r.get("newtPeerSHA256") and r["newtPeerSHA256"] not in peers: sys.exit(1)
'`

const CheckDenial = `python3 -I -c '
import hashlib,http.client,json,socket,ssl,sys
ip,source,checks=json.load(sys.stdin)
for r in checks["routes"]:
    host=r["hostname"]
    with socket.create_connection((ip,443),timeout=6,source_address=(source,0)) as sock:
        with ssl.create_default_context().wrap_socket(sock,server_hostname=host) as tls:
            tls.sendall(("GET "+r["path"]+" HTTP/1.1\r\nHost: "+host+"\r\nConnection: close\r\n\r\n").encode("ascii"))
            res=http.client.HTTPResponse(tls)
            res.begin()
            body=res.read(262145)
            if res.status!=403 or not 0<len(body)<=262144 or hashlib.sha256(body).hexdigest()!=checks["crowdSecDenySHA256"]: sys.exit(1)
'`

// ProveServiceAddress answers on port 443 of every IPv4 address for 20
// seconds with the nonce the controller sent over pinned SSH. The controller
// connects to the destination's public IPv4 meanwhile, so reading the nonce
// back proves that address reaches this host before anything is stopped. It
// runs while the destination's ports are still free.
//
// A connection from this host itself (its own address, loopback, or a
// container on it reaching the host through a private bridge) proves only
// that the host owns the address, not that the Internet reaches it (F13).
// So the listener prints "outside" when it answered at least one connection
// from a public address that is not its own, and "local" otherwise.
//
// The listener answers on every address, so an outside connection counts
// only when it arrived on the selected public IPv4, which the controller
// sends ahead of the nonce. An outside reader of another address proves
// nothing about the selected one. Behind 1:1 NAT the host never sees the
// public address as its own, so it reports "local" and the source's read
// must prove the address instead. The address comes first so that a helper
// that expects only the nonce refuses the input rather than reporting on
// connections to any address.
const ProveServiceAddress = `python3 -I -c '
import ipaddress,re,socket,sys,time
words=sys.stdin.read(82).split()
if len(words)!=2 or not re.fullmatch("[0-9a-f]{64}",words[1]): sys.exit(2)
try: selected=ipaddress.IPv4Address(words[0])
except ValueError: sys.exit(2)
if not selected.is_global: sys.exit(2)
selected,nonce=str(selected),words[1]
def outside(ip):
    try: a=ipaddress.ip_address(ip)
    except ValueError: return False
    if not a.is_global: return False
    t=socket.socket(socket.AF_INET,socket.SOCK_STREAM)
    try:
        t.bind((ip,0))
        return False
    except OSError: return True
    finally: t.close()
s=socket.socket(socket.AF_INET,socket.SOCK_STREAM)
s.setsockopt(socket.SOL_SOCKET,socket.SO_REUSEADDR,1)
s.bind(("0.0.0.0",443))
s.listen(8)
seen=False
end=time.monotonic()+20
while True:
    left=end-time.monotonic()
    if left<=0: break
    s.settimeout(left)
    try: c,peer=s.accept()
    except socket.timeout: break
    with c:
        c.settimeout(2)
        try:
            c.sendall(("pabu-proof "+nonce+"\n").encode("ascii"))
            seen=seen or (c.getsockname()[0]==selected and outside(peer[0]))
        except OSError: pass
print("outside" if seen else "local")
'`

// ReadPeerProof runs on the source while the destination's proof listener
// is open. It reads the destination's public IPv4 from stdin, connects to its
// port 443 for up to 15 seconds and prints the first proof line it reads. The
// source is another machine, so its read shows the public address reaches the
// destination even when the controller runs on the destination itself.
const ReadPeerProof = `python3 -I -c '
import ipaddress,socket,sys,time
ip=ipaddress.IPv4Address(sys.stdin.read(16).strip())
if not ip.is_global: sys.exit(2)
end=time.monotonic()+15
while time.monotonic()<end:
    try:
        with socket.create_connection((str(ip),443),timeout=3) as c:
            c.settimeout(3)
            line=b""
            while b"\n" not in line and len(line)<128:
                chunk=c.recv(128-len(line))
                if not chunk: break
                line+=chunk
        line=line.split(b"\n")[0]
        if line.startswith(b"pabu-proof "):
            print(line.decode("ascii"))
            sys.exit(0)
    except (OSError,UnicodeDecodeError): pass
    time.sleep(0.5)
sys.exit(1)
'`

const ProbeSQLite = `python3 -I - <<'PY'
import os,sqlite3
p='/opt/pangolin/config/db/db.sqlite'
assert os.path.realpath(p)==p and os.path.isfile(p)
db=sqlite3.connect('file:'+p+'?mode=ro',uri=True,timeout=2)
assert db.execute('pragma page_count').fetchone()[0]>0
print('ready')
PY`

// SnapshotSQLite streams an online SQLite backup of at most 64 MiB. It exits
// 3, before writing anything, when the database is larger.
const SnapshotSQLite = `python3 -I - <<'PY'
import os,sqlite3,tempfile,sys,shutil,time
p='/opt/pangolin/config/db/db.sqlite'
if os.path.realpath(p)!=p or not os.path.isfile(p): raise ValueError()
src=sqlite3.connect('file:'+p+'?mode=ro',uri=True,timeout=3)
end=time.monotonic()+120
size=src.execute('pragma page_size').fetchone()[0]
class TooLarge(Exception): pass
def check(code,left,total):
 if total*size>67108864: raise TooLarge()
 if time.monotonic()>end: raise ValueError()
try:
 check(0,0,src.execute('pragma page_count').fetchone()[0])
except TooLarge:
 sys.exit(3)
with tempfile.TemporaryDirectory() as work:
 f=work+'/snapshot'
 dst=sqlite3.connect(f)
 try:
  src.backup(dst,pages=256,progress=check)
 except TooLarge:
  sys.exit(3)
 dst.close()
 with open(f,'rb') as data: shutil.copyfileobj(data,sys.stdout.buffer)
PY`

// Migration scripts run under bash -euo pipefail with S (the stack folder),
// P (its parent) and N (its name) set and umask 077.
const (
	SourceCheck = `cd "$S"
test "$(pwd -P)" = "$S"
test ! -e "$P/.pabu-source" && test ! -L "$P/.pabu-source" || exit 1
docker compose config --format json | python3 -I -c '
import json,sys,os
p=json.load(sys.stdin)
s=p["services"]
stack=os.environ["S"]+"/"
if not p.get("name") or not {"pangolin","gerbil","traefik"}<=set(s) or any(p.get(k) for k in ("volumes","secrets","configs")): sys.exit(1)
for v in s.values():
 if v.get("build") or v.get("volumes_from") or v.get("profiles"): sys.exit(1)
 for m in v.get("volumes",[]):
  if m["type"]!="bind" or not (m["source"]=="/var/run/docker.sock" or os.path.realpath(m["source"]).startswith(stack)): sys.exit(1)
'
test "$(docker compose config --services | sort)" = "$(docker compose ps --status running --services | sort)"
docker compose config --format json | python3 -I -c '` + hostcheck.StackLinksProgram + `' "$S" move
n=$(du -sb . | cut -f1)
test "$(df -B1 --output=avail "$P" | tail -1)" -gt "$((n*2+1073741824))"
echo "$n"`
	DestinationCheck = `cd "$P"
test "$(pwd -P)" = "$P"
for p in "$N" .pabu-stage; do test ! -e "$p"; test ! -L "$p"; done
docker compose version >/dev/null
existing=$(docker ps -aq --filter "label=com.docker.compose.project.working_dir=$S")
test -z "$existing"
ports=$(ss -Hlnut 'sport = :80 or sport = :443 or sport = :51820 or sport = :21820')
test -z "$ports"
df -B1 --output=avail "$P" | tail -1`
	SourceStopped = `cd "$S"
ids=$(docker compose ps -aq)
test -n "$ids"
for id in $ids; do
  test "$(docker inspect -f '{{.State.Status}}' "$id")" = exited
done`
	StopSource = `cd "$S"
docker compose stop --timeout 60
` + SourceStopped
	BackupSource = `cd "$P"
mkdir -m700 .pabu-source
tar --numeric-owner --acls --xattrs -cf .pabu-source/stack.tar "$N"
cd .pabu-source
sha256sum stack.tar | cut -d" " -f1`
	ReadBackup    = `cat "$P/.pabu-source/stack.tar"`
	ReceiveBackup = `cd "$P"
mkdir -m700 .pabu-stage
cd .pabu-stage
cat > stack.tar
sha256sum stack.tar | cut -d" " -f1`
	// InstallBackup checks the received copy's links before it takes the
	// stack's place. An env_file named by its final path exists only after
	// the mv, so the check skips loading env files where Compose can; the
	// mounts it reads do not depend on them.
	InstallBackup = `cd "$P/.pabu-stage"
tar --numeric-owner --acls --xattrs -xf stack.tar
tar --numeric-owner --acls --xattrs -df stack.tar
test ! -L "$N"
test -d "$N"
noenv=
case "$(docker compose config --help 2>/dev/null || true)" in
*--no-env-resolution*) noenv=--no-env-resolution ;;
esac
(cd "$N" && docker compose config --format json $noenv | python3 -I -c '` + hostcheck.StackLinksProgram + `' "$(pwd -P)" move "$S")
mv -nT "$N" "$S"
test ! -e "$N"
cd "$S"
docker compose config -q`
	// StartDestination starts the received stack. Compose versions that
	// can wait for services do; others start them and the bounded
	// readiness check below waits instead.
	StartDestination = `cd "$S"
help=$(docker compose up --help 2>/dev/null || true)
case "$help" in
*--wait-timeout*) docker compose up -d --wait --wait-timeout 180 ;;
*) docker compose up -d ;;
esac
python3 -I - 180 - <<'PY'
` + composeReady + `
PY`
	// RestartSource starts the source's own stopped containers again. It
	// records them first and requires the very same containers afterwards,
	// so a rollback never recreates one. It never runs compose up.
	RestartSource = `cd "$S"
before=$(docker compose ps -aq | sort | tr '\n' ' ')
test -n "$before"
help=$(docker compose start --help 2>/dev/null || true)
case "$help" in
*--wait-timeout*) docker compose start --wait --wait-timeout 180 ;;
*) docker compose start ;;
esac
python3 -I - 180 "$before" <<'PY'
` + composeReady + `
PY`
)

// composeReady is a Python program for python3 -I - SECONDS IDS. It waits
// at most SECONDS until every service of the stack in the working folder has
// a container that is running and, where the service has a Docker health
// check, healthy. When IDS is not "-", the stack must still have exactly
// those containers. It fails at once on an exited, dead, paused or
// restarting container, a failing health check, a container of an unknown
// service or a changed container set, and on timeout. The limit starts
// before the service list is read, each Docker call is bounded by the time
// left, and a poll that ends after the deadline fails even if it found the
// stack ready, so SECONDS is a hard limit. It only reads Docker's state.
const composeReady = `import json,subprocess,sys,time
end=time.monotonic()+float(sys.argv[1])
def stop(why):
    sys.stderr.write("compose readiness: "+why+"\n")
    sys.exit(1)
def docker(*a):
    left=min(30,end-time.monotonic())
    if left<=0: stop("timed out")
    try: return subprocess.check_output(["docker",*a],text=True,timeout=left)
    except subprocess.TimeoutExpired: stop("timed out")
pinned=sorted(sys.argv[2].split()) if sys.argv[2]!="-" else None
expected=set(docker("compose","config","--services").split())
if not expected: stop("no services")
while True:
    ids=sorted(docker("compose","ps","-aq").split())
    if pinned is not None and ids!=pinned: stop("containers changed")
    ready,waiting=set(),set()
    for c in (json.loads(docker("inspect",*ids)) if ids else []):
        service=((c.get("Config") or {}).get("Labels") or {}).get("com.docker.compose.service")
        state=c.get("State") or {}
        status=state.get("Status")
        health=(state.get("Health") or {}).get("Status")
        if service not in expected: stop("unexpected service")
        if status in ("exited","dead","removing","restarting","paused") or state.get("Restarting"): stop(service+" is "+str(status))
        if health=="unhealthy": stop(service+" is unhealthy")
        if status=="running" and health in (None,"healthy"): ready.add(service)
        else: waiting.add(service)
    if pinned is not None and not expected<=ready|waiting: stop("a service has no container")
    if time.monotonic()>=end: stop("timed out")
    if ready>=expected and not waiting: break
    time.sleep(min(1,max(0,end-time.monotonic())))`
