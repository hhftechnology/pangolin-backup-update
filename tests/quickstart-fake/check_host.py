"""Test double for the controller image's check-host command.

The fixture has no Docker, so this signs in with the real OpenSSH client to
the fixture's own sshd on 127.0.0.1 (the address's port is kept), pins the
host key by its SHA256 fingerprint, and asks pabu-host for its release, as
the Go command does. It prints the same JSON answer.
"""
import base64, hashlib, json, os, shutil, subprocess, sys, tempfile

key_path = sys.argv[1]
args = dict(zip(sys.argv[2::2], sys.argv[3::2]))
address, user, pin, want = args["--address"], args["--user"], args["--host-key"], args["--want-version"]
port = address.rsplit(":", 1)[1]


def done(ok, reason, message, version=""):
    print(json.dumps({"ok": ok, "reason": reason, "message": message, "helperVersion": version}))
    sys.exit(0 if ok else 1)


def crashed(kind, value, trace):
    # Name the fixture's own failure in the installer's output.
    done(False, "failed", f"fake check-host failed: {kind.__name__}: {value}")


sys.excepthook = crashed


# Newer OpenSSH also prints the server's banner as a "#" line.
lines = subprocess.run(["ssh-keyscan", "-T", "5", "-t", "ed25519", "-p", port, "127.0.0.1"],
                       capture_output=True, text=True).stdout.splitlines()
scan = next((l.split() for l in lines if not l.startswith("#") and len(l.split()) >= 3), [])
if not scan:
    done(False, "unreachable", f"The controller's network could not reach SSH at {address}.")
shown = "SHA256:" + base64.b64encode(hashlib.sha256(base64.b64decode(scan[2])).digest()).decode().rstrip("=")
if shown != pin:
    done(False, "host_key", f"The SSH server at {address} has a different host key than {pin}. Nothing was trusted.")
work = tempfile.mkdtemp()
try:
    known = os.path.join(work, "known_hosts")
    with open(known, "w") as f:
        f.write(" ".join(scan[:3]) + "\n")
    key = os.path.join(work, "key")
    shutil.copyfile(key_path, key)
    os.chmod(key, 0o600)
    try:
        r = subprocess.run(["ssh", "-i", key, "-o", "BatchMode=yes", "-o", "IdentitiesOnly=yes",
                            "-o", "StrictHostKeyChecking=yes", "-o", "UserKnownHostsFile=" + known,
                            "-p", port, user + "@127.0.0.1", "sudo -n /usr/local/libexec/pabu-host root version"],
                           capture_output=True, text=True, timeout=60)
    except subprocess.TimeoutExpired:
        done(False, "timeout", f"SSH at {address} did not finish answering in time.")
finally:
    shutil.rmtree(work)
if r.returncode == 255:
    done(False, "sign_in", f"SSH at {address} did not accept this controller's key for {user}.")
version = r.stdout.strip()
if r.returncode != 0 or not version or "\n" in version:
    done(False, "helper", f"Signed in, but pabu-host on that VPS did not report its release, so it is older than {want} or missing.")
if version != want:
    done(False, "helper", f"pabu-host on that VPS is {version}, not {want}.", version)
done(True, "", f"Signed in with the pinned host key; pabu-host is {version}.", version)
