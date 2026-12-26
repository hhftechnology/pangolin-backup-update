package hostcheck

// StockConfigLinksProgram reports the links in a Pangolin folder's config/
// that a backup or the pre-update snapshot can keep (F12). It walks config/
// without following links and prints one word: "no" for no link or special
// file, "crowdsec" when every one is a CrowdSec stock link that
// backup.stockLink accepts, and "yes" otherwise. Its stock-links block is the
// same text as the one in hostops/upgrade.py, which a test checks. It holds
// no single quote, so the probe can quote it.
const StockConfigLinksProgram = `
import os,posixpath,stat,sys
# stock-links:begin
def stock_link(rel, target):
    # Mirrors backup.stockLink (F12). It returns the stack path a CrowdSec
    # hub link must point at, "" for a data link to a file the image ships,
    # or None for any other link.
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
        return ""
    if target.startswith("/"):
        clean = "/" + posixpath.normpath(target).lstrip("/")
        if not clean.startswith("/etc/crowdsec/"):
            return None
        resolved = "config/crowdsec" + clean[len("/etc/crowdsec"):]
    else:
        resolved = posixpath.normpath(posixpath.join(parent, target))
    if not resolved.startswith("config/crowdsec/") or resolved == rel:
        return None
    return resolved


def stock_link_ok(top, rel):
    # A hub link must point at a plain file or folder of the same stack, with
    # no link on the way. top is the stack folder, rel a path inside it.
    resolved = stock_link(rel, os.readlink(os.path.join(top, rel)))
    if resolved is None:
        return False
    if resolved == "":
        return True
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
