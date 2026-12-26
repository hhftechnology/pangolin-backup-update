package hostops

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
const ProveServiceAddress = `python3 -I -c '
import re,socket,sys,time
nonce=sys.stdin.read(65).strip()
if not re.fullmatch("[0-9a-f]{64}",nonce): sys.exit(2)
s=socket.socket(socket.AF_INET,socket.SOCK_STREAM)
s.setsockopt(socket.SOL_SOCKET,socket.SO_REUSEADDR,1)
s.bind(("0.0.0.0",443))
s.listen(8)
end=time.monotonic()+20
while True:
    left=end-time.monotonic()
    if left<=0: break
    s.settimeout(left)
    try: c,_=s.accept()
    except socket.timeout: break
    with c:
        c.settimeout(2)
        try: c.sendall(("pabu-proof "+nonce+"\n").encode("ascii"))
        except OSError: pass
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
special=$(find . ! -type d ! -type f -print -quit)
test -z "$special"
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
	InstallBackup = `cd "$P/.pabu-stage"
tar --numeric-owner --acls --xattrs -xf stack.tar
tar --numeric-owner --acls --xattrs -df stack.tar
test ! -L "$N"
test -d "$N"
mv -nT "$N" "$S"
test ! -e "$N"
cd "$S"
docker compose config -q`
	StartDestination = `cd "$S"
docker compose up -d --wait --wait-timeout 180`
	RestartSource = `cd "$S"
docker compose start --wait --wait-timeout 180`
)
