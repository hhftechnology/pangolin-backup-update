# Embedded in the controller. old, target, job and stack are supplied via stdin.
import fcntl
import hashlib
import json
import os
from pathlib import Path
import posixpath
import shutil
import sqlite3
import stat
import subprocess
import sys

os.umask(0o077)
root = Path(stack)
backup = root / ".pabu" / job
override = Path("docker-compose.override.yml")
marker = "# Managed by PABU\nservices:\n  pangolin:\n    image: fosrl/pangolin:"
db = Path("config/db/db.sqlite")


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


def config_tree():
    # Everything under config/, without following links.
    for top, dirs, files in os.walk("config"):
        for name in sorted(dirs) + sorted(files):
            yield Path(top, name)


def check(condition):
    if not condition:
        raise RuntimeError()


def docker(*args, timeout=20):
    return subprocess.run(["docker", *args], check=True, timeout=timeout,
                          stdout=subprocess.PIPE, stdin=subprocess.DEVNULL,
                          stderr=subprocess.DEVNULL, text=True).stdout.strip()


def compose(*args, timeout=20):
    return docker("compose", *args, timeout=timeout)


def current():
    cid = compose("ps", "-q", "pangolin")
    check(cid and "\n" not in cid)
    container = json.loads(docker("inspect", cid))[0]
    check(container["State"]["Health"]["Status"] == "healthy")
    check([m["Source"] for m in container["Mounts"]
           if m["Destination"] == "/app/config" or m["Destination"].startswith("/app/config/")]
          == [str(root / "config")])
    # Require the running process to actually have the local SQLite file open.
    docker("exec", cid, "sh", "-c",
           'for f in /proc/[0-9]*/fd/*; do [ "$f" -ef /app/config/db/db.sqlite ] && exit 0; done; exit 1')
    return container["Config"]["Image"], container["Image"]


def start(image, digest):
    compose("up", "-d", "--no-deps", "--no-build", "--pull", "never",
            "--wait", "--wait-timeout", "120", "pangolin", timeout=165)
    check(current() == (image, digest))


def checksum(path):
    # hashlib.file_digest needs Python 3.11. Read in chunks to support 3.8+.
    digest = hashlib.sha256()
    with path.open("rb") as f:
        for chunk in iter(lambda: f.read(1 << 20), b""):
            digest.update(chunk)
    return digest.hexdigest()


def snapshot_files():
    files = [Path("docker-compose.yml"), Path("config")]
    for path in (override, Path(".env")):
        if path.exists():
            files.append(path)
    return files


def inspect_tree():
    # Everything snapshot() copies must be a plain file or folder. Measure it
    # so a full disk or a symbolic link is caught before Pangolin stops.
    size = 0
    for path in [*snapshot_files(), *config_tree()]:
        if path.is_symlink():
            # Only CrowdSec's stock links, and only inside config/crowdsec.
            check(stock_link_ok(".", str(path)))
            continue
        if path.is_dir():
            continue
        check(path.is_file())
        size += path.stat().st_size
    return size


def prune(keep=3):
    # Keep the newest pre-update snapshots. Older ones only use disk space.
    jobs = [p for p in backup.parent.iterdir()
            if p.is_dir() and not p.is_symlink() and p.name.startswith("pabu-")]
    jobs.sort(key=lambda p: p.stat().st_mtime, reverse=True)
    for old in jobs[keep:]:
        if old != backup:
            shutil.rmtree(old, ignore_errors=True)


def snapshot():
    files = snapshot_files()
    manifest = {}
    owners = {}
    for path in files:
        if path.is_dir():
            shutil.copytree(path, backup / path, symlinks=True)
        else:
            shutil.copy2(path, backup / path)
    for path in [*files, *config_tree()]:
        if path.is_symlink():
            check(stock_link_ok(".", str(path)))
            target = os.readlink(path)
            check(os.readlink(backup / path) == target)
            manifest[str(path)] = "link:" + target
            continue
        info = path.stat()
        owners[str(path)] = [info.st_uid, info.st_gid, info.st_mode & 0o7777]
        if path.is_dir():
            continue
        check(path.is_file())
        manifest[str(path)] = checksum(path)
        check(manifest[str(path)] == checksum(backup / path))
    check(str(db) in manifest and "config/config.yml" in manifest)
    # Check a disposable copy so SQLite cannot change the recovery files.
    scratch = backup / "check"
    shutil.copytree(backup / "config/db", scratch)
    conn = sqlite3.connect(scratch / "db.sqlite")
    try:
        check(conn.execute("PRAGMA quick_check").fetchall() == [("ok",)])
        check(conn.execute("SELECT count(*) FROM sqlite_master").fetchone()[0] > 0)
    finally:
        conn.close()
    shutil.rmtree(scratch)
    (backup / "manifest.json").write_text(json.dumps(manifest))
    (backup / "owners.json").write_text(json.dumps(owners))
    os.sync()


def restore(previous):
    # Put the exact pre-update files back. The candidate's config, which may
    # hold a migrated database, is kept beside the snapshot for inspection.
    manifest = json.loads((backup / "manifest.json").read_text())
    owners = json.loads((backup / "owners.json").read_text())
    failed = backup / "failed"
    failed.mkdir(mode=0o700)
    os.rename("config", failed / "config")
    shutil.copytree(backup / "config", "config", symlinks=True)
    for path in (Path("docker-compose.yml"), Path(".env")):
        if (backup / path).is_file():
            shutil.copy2(backup / path, path)
    if previous is None:
        if override.exists():
            override.unlink()
    else:
        override.write_text(previous)
    restored = {str(p) for p in config_tree() if p.is_symlink() or not p.is_dir()}
    check(restored == {name for name in manifest if name.startswith("config/")})
    for name, (uid, gid, mode) in owners.items():
        path = Path(name)
        if path == override:
            continue
        check(path.exists() and not path.is_symlink())
        os.chown(path, uid, gid)
        os.chmod(path, mode)
    for name, digest in manifest.items():
        if digest.startswith("link:"):
            check(Path(name).is_symlink() and os.readlink(name) == digest[5:])
        elif Path(name) != override:
            check(checksum(Path(name)) == digest)
    os.sync()


def upgrade():
    try:
        check(sys.version_info >= (3, 8))
        os.chdir(root)
        check(Path.cwd() == root and not os.getenv("COMPOSE_FILE"))
        lock = os.open(".", os.O_RDONLY)
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        check(Path("docker-compose.yml").is_file() and db.is_file())
        for path in Path(".").iterdir():
            if path.name.startswith(("compose.", "docker-compose.")) and path.suffix in (".yml", ".yaml"):
                check(path in (Path("docker-compose.yml"), override))
        for path in (Path("config"), db.parent, db, override, Path(".env"), Path("docker-compose.yml"), backup.parent):
            check(not path.is_symlink())
        backup.parent.mkdir(mode=0o700, exist_ok=True)
        check(backup.parent.stat().st_uid == os.geteuid() and backup.parent.stat().st_mode & 0o077 == 0)
        # The snapshot and its scratch check copy need twice the tree plus margin.
        needed = inspect_tree() * 2 + (512 << 20)
        disk = os.statvfs(backup.parent)
        check(disk.f_bavail * disk.f_frsize > needed)
        backup.mkdir(mode=0o700)
        image, digest = current()
        check(image in ("fosrl/pangolin:" + old, "fosrl/pangolin:v" + old))
        check(compose("config", "--images", "pangolin") == image)
        check(docker("image", "inspect", "--format", "{{.Id}}", image) == digest)
        previous = override.read_text() if override.exists() else None
        check(previous is None or previous == marker + old + "\n")
        new = "fosrl/pangolin:" + target
        docker("pull", new, timeout=210)
        wanted = docker("image", "inspect", "--format", "{{.Id}}", new)
        check(current() == (image, digest))
    except Exception:
        return 20

    replaced = False
    attempted = False
    temp = backup / "override.tmp"
    try:
        compose("stop", "pangolin", timeout=60)
        check(not compose("ps", "-q", "pangolin"))
        snapshot()
        temp.write_text(marker + target + "\n")
        temp.replace(override)
        replaced = True
        check(compose("config", "--images", "pangolin") == new)
        attempted = True
        start(new, wanted)
        try:
            prune()
        except Exception:
            pass
        return 0
    except Exception:
        try:
            # Even a failed compose up can have committed a schema migration.
            # Never boot the old image on those bytes: stop the candidate, put
            # the verified pre-update files back, then start the old image.
            if attempted:
                compose("stop", "pangolin", timeout=60)
                check(not compose("ps", "-q", "pangolin"))
                try:
                    restore(previous)
                    start(image, digest)
                    return 22
                except Exception:
                    pass
                compose("stop", "pangolin", timeout=60)
                for cid in compose("ps", "-aq", "pangolin").splitlines():
                    docker("update", "--restart=no", cid)
                    check(docker("inspect", "--format", "{{.State.Status}}", cid)
                          in ("created", "exited"))
                check(not compose("ps", "-q", "pangolin"))
                return 24
            if replaced:
                if previous is None:
                    override.unlink()
                else:
                    temp.write_text(previous)
                    temp.replace(override)
            # Nothing changed the data. Free the partial copy before restarting,
            # in case the copy itself filled the disk.
            shutil.rmtree(backup, ignore_errors=True)
            backup.mkdir(mode=0o700, exist_ok=True)
            start(image, digest)
            return 21
        except Exception:
            return 23


code = upgrade()
if backup.is_dir() and not backup.is_symlink() and not backup.parent.is_symlink():
    with (backup / "outcome").open("x") as result:
        result.write(f"{old} {target} {code}\n")
print(job)
sys.exit(code)
