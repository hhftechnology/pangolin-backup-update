"""Test double for the controller API the guided installer calls.

It checks the operator credential and Origin header like the real controller,
answers with the version of the image that Compose last started, and reports
the backup prerequisites as ready only when the installed pabu-host is the
helper of that same release. Runs only inside the disposable fixture.
"""
import base64, hashlib, http.server, json, os, sys

state = sys.argv[1]


def read(name, default=None):
    try:
        with open(os.path.join(state, name), encoding="utf-8") as f:
            return f.read()
    except FileNotFoundError:
        return default


def compose():
    return json.loads(read("compose.json"))


def running_version():
    image = read("running-image").strip()
    return read("images/" + image.replace("/", "_").replace(":", "_").replace("@", "_")).strip()


class Handler(http.server.BaseHTTPRequestHandler):
    def answer(self, status, body):
        data = json.dumps(body).encode()
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def allowed(self):
        c = compose()
        token = next(v.split(":")[0] for v in c["volumes"] if v.endswith(":/run/secrets/operator_token:ro"))
        expected = "Basic " + base64.b64encode(("operator:" + open(token).read().strip()).encode()).decode()
        if self.headers.get("Authorization") != expected:
            self.answer(401, {"error": "Sign in"})
            return False
        if self.headers.get("Origin") != c["environment"]["PABU_PUBLIC_ORIGIN"]:
            self.answer(403, {"error": "Origin does not match"})
            return False
        return True

    def body(self):
        return json.loads(self.rfile.read(int(self.headers.get("Content-Length", "0"))) or b"{}")

    def do_GET(self):
        if not self.allowed():
            return
        if self.path == "/api/v1/overview":
            self.answer(200, {"version": running_version()})
        elif self.path == "/api/v1/hosts":
            hosts = json.loads(read("hosts.json", "[]"))
            mounted = [h["id"] for h in hosts if h.get("credentialRef") == "quickstart"]
            self.answer(200, {"hosts": hosts, "credentialRefs": ["quickstart"], "mountedKeyHosts": mounted})
        else:
            self.answer(404, {"error": "Not found"})

    def do_POST(self):
        if not self.allowed():
            return
        if self.path == "/api/v1/hosts":
            host = self.body()
            host.update(id=1, revision=1)
            open(os.path.join(state, "hosts.json"), "w").write(json.dumps([host]))
            self.answer(201, host)
        elif self.path == "/api/v1/hosts/1/prerequisites":
            if self.body().get("revision") != 1:
                self.answer(409, {"error": "The VPS changed. Refresh and check again"})
                return
            sums = read("helpers/" + running_version())
            with open("/usr/local/libexec/pabu-host", "rb") as f:
                same = hashlib.sha256(f.read()).hexdigest() == (sums or "").strip()
            check = {"id": "helper", "label": "pabu-host from this release", "ok": same, "fix": "Reinstall pabu-host"}
            self.answer(200, {"result": {"features": {"backups": {"ready": same, "checks": [check]}}}})
        else:
            self.answer(404, {"error": "Not found"})

    def log_message(self, *args):
        pass


port = int(compose()["ports"][0].split(":")[1])
http.server.HTTPServer(("127.0.0.1", port), Handler).serve_forever()
