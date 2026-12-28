package hostcheck

// StockConfigLinksProgram reports the links in a Pangolin folder's config/
// that a backup can keep (F12). It walks config/ without following links and
// prints one word: "no" for no link or special file, "crowdsec" when every
// one is a CrowdSec stock link that backup.stockLink accepts, and "yes"
// otherwise, including for a config/ that is itself a link. A test in internal/backup checks that its stock-links block
// agrees with backup.stockLink. It holds no single quote, so the probe can
// quote it.
const StockConfigLinksProgram = `
import os,posixpath,stat,sys
# stock-links:begin
def stock_link(rel, target):
    # Mirrors backup.stockLink (F12). It returns the stack path a CrowdSec
    # hub link must point at and the folders on the way, ("", []) for a data
    # link to a file the image ships, or None for any other link.
    try:
        size = len(target.encode("utf-8"))
    except UnicodeEncodeError:
        return None
    if not 0 < size <= 100 or any(ord(c) < 32 or 127 <= ord(c) < 160 for c in target):
        return None
    if not rel.startswith("config/crowdsec/"):
        return None
    parent, base = rel.rsplit("/", 1)
    if parent == "config/crowdsec/db" and target == "/staging/var/lib/crowdsec/data/" + base and not base.startswith("crowdsec.db"):
        return "", []
    # Walk the target as the kernel does, never out of config/crowdsec. Each
    # folder passed on the way goes in via, which must hold plain folders: a
    # ".." after a link climbs from where the link points, so cleaning the
    # target as text first could hide an escape.
    parts = target.split("/")
    cur = parent
    if target.startswith("/"):
        want = ["etc", "crowdsec"]
        while want and parts:
            part = parts.pop(0)
            if part in ("", "."):
                continue
            if part != want.pop(0):
                return None
        if want:
            return None
        cur = "config/crowdsec"
    via = [cur]
    for i, part in enumerate(parts):
        if part in ("", "."):
            continue
        if part == "..":
            if cur == "config/crowdsec":
                return None
            cur = cur.rsplit("/", 1)[0]
            continue
        cur += "/" + part
        if i < len(parts) - 1:
            via.append(cur)
    if not cur.startswith("config/crowdsec/") or cur == rel:
        return None
    return cur, via


def stock_link_ok(top, rel):
    # A hub link must point at a plain file or folder of the same stack, with
    # no link on the way. top is the stack folder, rel a path inside it.
    link = stock_link(rel, os.readlink(os.path.join(top, rel)))
    if link is None:
        return False
    resolved, via = link
    if resolved == "":
        return True
    for folder in via:
        try:
            if not stat.S_ISDIR(os.lstat(os.path.join(top, folder)).st_mode):
                return False
        except OSError:
            return False
    target = os.path.join(top, resolved)
    if os.path.realpath(target) != os.path.join(os.path.realpath(top), resolved):
        return False
    try:
        mode = os.lstat(target).st_mode
    except OSError:
        return False
    return stat.S_ISREG(mode) or stat.S_ISDIR(mode)
# stock-links:end
top=sys.argv[1]
links=other=0
def fail(e): raise e
# os.walk follows a linked root, so check config itself first: a backup
# refuses a linked config/ whatever it points at.
if stat.S_ISLNK(os.lstat(os.path.join(top,"config")).st_mode):
  print("yes")
  sys.exit()
for base,dirs,files in os.walk(os.path.join(top,"config"),onerror=fail):
  for name in dirs+files:
    path=os.path.join(base,name)
    mode=os.lstat(path).st_mode
    if stat.S_ISDIR(mode) or stat.S_ISREG(mode): continue
    rel=os.path.relpath(path,top).replace(os.sep,"/")
    if stat.S_ISLNK(mode) and stock_link_ok(top,rel): links+=1
    else: other+=1
print("yes" if other else "crowdsec" if links else "no")
`
