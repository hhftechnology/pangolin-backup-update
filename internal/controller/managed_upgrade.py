# Embedded in the controller. old, target and job are supplied via stdin.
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
root = Path("/opt/pangolin")
backup = root / ".pabu" / job
override = Path("docker-compose.override.yml")
marker = "# Managed by PABU\nservices:\n  pangolin:\n    image: fosrl/pangolin:"
db = Path("config/db/db.sqlite")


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
    with path.open("rb") as f:
        return hashlib.file_digest(f, "sha256").hexdigest()


def snapshot():
    files = [Path("docker-compose.yml"), Path("config")]
    for path in (override, Path(".env")):
        if path.exists():
            files.append(path)
    manifest = {}
    for path in files:
        if path.is_dir():
            shutil.copytree(path, backup / path, symlinks=True)
        else:
            shutil.copy2(path, backup / path)
    for path in [*files, *Path("config").rglob("*")]:
        check(not path.is_symlink())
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
    os.sync()


def upgrade():
    try:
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
        return 0
    except Exception:
        try:
            # Even a failed compose up can have committed a schema migration.
            # Preserve both copies and never boot the old image on these bytes.
            if attempted:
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
