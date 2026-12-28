# Embedded in the controller. old, target, job and stack are supplied via stdin.
import fcntl
import hashlib
import json
import os
from pathlib import Path
import shutil
import sqlite3
import subprocess
import sys

os.umask(0o077)
root = Path(stack)
backup = root / ".pabu" / job
override = Path("docker-compose.override.yml")
marker = "# Managed by PABU\nservices:\n  pangolin:\n    image: fosrl/pangolin:"
db = Path("config/db/db.sqlite")
settings = Path("config/config.yml")


def tree(paths):
    # Each path and, for a folder, everything in it, without following links.
    for path in paths:
        yield path
        if path.is_dir() and not path.is_symlink():
            for top, dirs, files in os.walk(path):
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
    # Only the files a Pangolin update can change: the Compose files, .env,
    # Pangolin's config.yml and its database folder. CrowdSec, Traefik and
    # Gerbil keep their own files under config/, bind-mounted into containers
    # that keep running, so the snapshot and a rollback never touch them or
    # the config folder itself.
    files = [Path("docker-compose.yml"), settings, db.parent]
    for path in (override, Path(".env")):
        if path.exists():
            files.append(path)
    return files


def inspect_tree():
    # Everything snapshot() copies must be a plain file or folder. Measure it
    # so a full disk or a symbolic link is caught before Pangolin stops.
    size = 0
    for path in tree(snapshot_files()):
        check(not path.is_symlink())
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
    (backup / "config").mkdir(mode=0o700)
    for path in files:
        if path.is_dir():
            shutil.copytree(path, backup / path, symlinks=True)
        else:
            shutil.copy2(path, backup / path)
    for path in tree(files):
        check(not path.is_symlink())
        info = path.stat()
        owners[str(path)] = [info.st_uid, info.st_gid, info.st_mode & 0o7777]
        if path.is_dir():
            continue
        check(path.is_file())
        manifest[str(path)] = checksum(path)
        check(manifest[str(path)] == checksum(backup / path))
    check(str(db) in manifest and str(settings) in manifest)
    # Check a disposable copy so SQLite cannot change the recovery files.
    scratch = backup / "check"
    shutil.copytree(backup / db.parent, scratch)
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
    # Put Pangolin's exact pre-update files back, in place. The config folder
    # itself stays: Docker bind mounts follow a folder, so renaming it would
    # leave CrowdSec, Traefik and Gerbil writing to the displaced copy and
    # losing those writes at their next restart. Only Pangolin mounts its
    # database folder (current() checks its single /app/config mount), so
    # that folder is swapped whole. The candidate's database and config.yml,
    # which may hold a migration, are kept beside the snapshot for inspection.
    # Moving them aside, never writing through them, means a link the
    # candidate left there is not followed.
    manifest = json.loads((backup / "manifest.json").read_text())
    owners = json.loads((backup / "owners.json").read_text())
    failed = backup / "failed"
    failed.mkdir(mode=0o700)
    (failed / "config").mkdir(mode=0o700)
    for path in (settings, db.parent):
        if os.path.lexists(path):
            os.rename(path, failed / path)
    shutil.copytree(backup / db.parent, db.parent, symlinks=True)
    for path in (Path("docker-compose.yml"), Path(".env"), settings):
        if (backup / path).is_file():
            shutil.copy2(backup / path, path)
    if previous is None:
        if override.exists():
            override.unlink()
    else:
        override.write_text(previous)
    restored = {str(p) for p in tree([db.parent]) if p.is_symlink() or not p.is_dir()}
    check(restored == {name for name in manifest if name.startswith(str(db.parent) + "/")})
    for name, (uid, gid, mode) in owners.items():
        path = Path(name)
        if path == override:
            continue
        check(path.exists() and not path.is_symlink())
        os.chown(path, uid, gid)
        os.chmod(path, mode)
    for name, digest in manifest.items():
        if Path(name) != override:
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
        for path in (Path("config"), db.parent, db, settings, override, Path(".env"), Path("docker-compose.yml"), backup.parent):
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
