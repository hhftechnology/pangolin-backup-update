package hostcheck

// StackLinksProgram classifies every entry of a Pangolin folder that is not
// a plain file or folder (F12). CrowdSec's stock image puts links into the
// folders a stack bind-mounts at /etc/crowdsec and /var/lib/crowdsec/data,
// so a stock CrowdSec folder has links that a move must keep. Exactly two
// kinds are supported, and only inside a folder that a crowdsecurity/crowdsec
// service bind-mounts there from inside the Pangolin folder:
//
//   - hub links: a link whose target, read as the container sees it, stays
//     inside the same mount and names a plain file or folder there, with no
//     link anywhere on its path (cscli enables hub items this way). The
//     target is walked one part at a time, as the kernel reads it, without
//     climbing out of the mount, so a ".." after a link cannot hide an
//     escape that cleaning the target as text would miss;
//   - data links: a link directly in the data mount whose target is
//     /staging/var/lib/crowdsec/data/ followed by its own name, which the
//     image's start script makes for files it ships (never the database).
//
// The managed updater keeps each pre-update snapshot in .pabu/<job>/config,
// and a rolled-back candidate's files in .pabu/<job>/failed/config. It now
// copies only Pangolin's config.yml and database folder there, but updaters
// before this one copied the whole config/, CrowdSec's links included, and
// those copies stay until pruned. A move copies the whole folder, so for each
// such copy (job named as the updater names it) the mounts under config/ are
// mirrored into it and its links are judged by the same two rules against the
// copy's own folders, never the live ones.
//
// Every other link (dangling, outside its mount, through another link,
// into another mount, or anywhere else in the folder) and every device,
// pipe or socket is unsupported, so the move refuses it. It reads docker
// compose config JSON on stdin and takes the folder and a mode, probe or
// move, and optionally the folder the stack will live in, for a staged copy
// whose Compose file names its final path. A probe prints stack_links=none, crowdsec, other or unknown. A move
// exits 3 when it found an unsupported entry, and otherwise 4 when it could
// not read every entry (an unreadable folder, or an entry that changed while
// it looked), so the owner gets the right advice for each. It only reads, and
// holds no single quote, so scripts can quote it.
const StackLinksProgram = `
import json,os,stat,sys
d=os.path.realpath(sys.argv[1]);mode=sys.argv[2]
alias=sys.argv[3] if len(sys.argv)>3 else ""
p=json.load(sys.stdin)
roots=[]
for name,s in (p.get("services") or {}).items():
  ref=(s.get("image") or "").split("@")[0].rsplit("/",1)
  repo=ref[0]+"/"+ref[-1].split(":")[0] if len(ref)==2 else ""
  if repo!="crowdsecurity/crowdsec" and not repo.endswith("/crowdsecurity/crowdsec"): continue
  for m in s.get("volumes") or []:
    if isinstance(m,dict) and m.get("type")=="bind" and m.get("target") in ("/etc/crowdsec","/var/lib/crowdsec/data"):
      src=m.get("source") or "/"
      if alias and (src==alias or src.startswith(alias+"/")): src=d+src[len(alias):]
      src=os.path.realpath(src)
      if src.startswith(d+"/") and os.path.isdir(src): roots.append((src,m["target"]))
def inside(path,root): return path==root or path.startswith(root+"/")
def plain_dir(path):
  try: return stat.S_ISDIR(os.lstat(path).st_mode)
  except OSError: return False
def job(name): return len(name)==31 and name.startswith("pabu-") and all(c in "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567" for c in name[5:])
errors=[]
live=list(roots)
pabu=d+"/.pabu"
if plain_dir(pabu):
  try: jobs=[n for n in os.listdir(pabu) if job(n)]
  except OSError as e: jobs=[];errors.append(e)
  for n in jobs:
    for base in (pabu+"/"+n,pabu+"/"+n+"/failed"):
      for src,target in live:
        if not inside(src,d+"/config"): continue
        copy=base+src[len(d):]
        if plain_dir(copy) and os.path.realpath(copy)==copy: roots.append((copy,target))
roots.sort(key=lambda r:-len(r[0]))
def supported(path,top):
  root=next((r for r in roots if inside(path,r[0])),None)
  if root is None: return False
  target=os.readlink(path)
  name=os.path.basename(path)
  if root[1]=="/var/lib/crowdsec/data" and top==root[0] and target=="/staging/var/lib/crowdsec/data/"+name and not name.startswith("crowdsec.db"): return True
  parts=target.split("/");host=top
  if os.path.isabs(target):
    want=root[1].split("/")[1:]
    while want and parts:
      part=parts.pop(0)
      if part in ("","."): continue
      if part!=want.pop(0): return False
    if want: return False
    host=root[0]
  for i,part in enumerate(parts):
    if part in ("","."): continue
    if part=="..":
      if host==root[0]: return False
      host=os.path.dirname(host); continue
    host=host+"/"+part
    if i<len(parts)-1 and not plain_dir(host): return False
  if not inside(host,root[0]) or os.path.realpath(host)!=host: return False
  try: st=os.lstat(host)
  except OSError: return False
  return stat.S_ISREG(st.st_mode) or stat.S_ISDIR(st.st_mode)
links=other=0
for top,dirs,files in os.walk(d,onerror=errors.append):
  for name in dirs+files:
    path=os.path.join(top,name)
    try:
      st=os.lstat(path)
      if stat.S_ISDIR(st.st_mode) or stat.S_ISREG(st.st_mode): continue
      ok=stat.S_ISLNK(st.st_mode) and supported(path,top)
    except OSError as e:
      errors.append(e); continue
    if ok: links+=1
    else: other+=1
if mode=="probe":
  print("stack_links="+("unknown" if errors else "other" if other else "crowdsec" if links else "none"))
elif other: sys.exit(3)
elif errors: sys.exit(4)
`
