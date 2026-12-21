#!/usr/bin/env python3
"""Exercise the actual CLI over two trusted local TLS endpoints; no DNS lookups."""
import hashlib
import http.server
import json
import pathlib
import ssl
import subprocess
import sys
import tempfile
import threading


def check(condition, message):
    if not condition:
        raise AssertionError(message)


def main():
    binary = str(pathlib.Path(sys.argv[1]).resolve())
    with tempfile.TemporaryDirectory(prefix="pabu-route-parity-") as temp:
        root = pathlib.Path(temp)
        key, certificate = root / "fixture.key", root / "fixture.pem"
        subprocess.run(
            [
                "openssl", "req", "-x509", "-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:P-256",
                "-nodes", "-days", "1", "-subj", "/CN=app.fixture.test",
                "-addext", "subjectAltName=DNS:app.fixture.test,DNS:route.fixture.test",
                "-keyout", str(key), "-out", str(certificate),
            ],
            check=True, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
        )
        tls = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
        tls.load_cert_chain(certificate, key)
        marker = b"owned test deployment marker"
        digest = hashlib.sha256(marker).hexdigest()
        server_names = []
        requests = []
        target_changed = threading.Event()

        def observe_name(_socket, name, _context):
            server_names.append(name)

        tls.set_servername_callback(observe_name)

        class MarkerHandler(http.server.BaseHTTPRequestHandler):
            def log_message(self, _format, *_args):
                pass

            def do_GET(self):
                requests.append((self.server.fixture_side, self.headers["Host"], self.path))
                if self.path != "/marker" or "Authorization" in self.headers or "Cookie" in self.headers:
                    self.send_error(400)
                    return
                body = marker
                if self.server.fixture_side == "target" and self.headers["Host"].startswith("route.") and target_changed.is_set():
                    body = b"different test marker"
                self.send_response(200)
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)

        servers = []
        try:
            for side in ("source", "target"):
                server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), MarkerHandler)
                server.fixture_side = side
                server.socket = tls.wrap_socket(server.socket, server_side=True)
                servers.append(server)
                threading.Thread(target=server.serve_forever, daemon=True).start()

            roster = root / "routes.json"
            markers = [{"hostname": name, "path": "/marker", "sha256": digest}
                       for name in ("app.fixture.test", "route.fixture.test")]
            roster.write_text(json.dumps({"routes": markers}))
            roster.chmod(0o600)
            args = [binary, "verify-route-parity",
                    "--source", f"127.0.0.1:{servers[0].server_port}",
                    "--destination", f"127.0.0.1:{servers[1].server_port}",
                    "--scope-domain", "fixture.test", "--roster", str(roster), "--ca-file", str(certificate)]

            good = subprocess.run(args, check=True, capture_output=True, text=True, timeout=12)
            passed = json.loads(good.stdout)
            check(passed["allListedMarkersVerified"] and not passed["canCutOver"], "expected verified markers and canCutOver=false")
            check(len(requests) == 4, f"expected 4 requests, got {len(requests)}")
            check(set(server_names) == {"app.fixture.test", "route.fixture.test"}, "unexpected SNI names")
            check(all(path == "/marker" for _, _, path in requests), "unexpected request path")
            print("PASS: exact markers verified on both live TLS listeners using the original SNI names. No traffic moved.")

            target_changed.set()
            bad = subprocess.run(args, capture_output=True, text=True, timeout=12)
            check(bad.returncode == 1, f"expected exit 1 when target differs, got {bad.returncode}")
            blocked = json.loads(bad.stdout)
            check(not blocked["allListedMarkersVerified"] and not blocked["canCutOver"], "expected blocked parity")
            check(blocked["results"][1]["source"] == "verified", "expected source verified")
            check(blocked["results"][1]["destination"] == "not_verified", "expected destination not_verified")
            print("PASS: changed destination marker was blocked; the matching source was still reported separately.")

            count = len(requests)
            markers[-1]["hostname"] = "*.fixture.test"
            roster.write_text(json.dumps({"routes": markers}))
            rejected = subprocess.run(args, capture_output=True, text=True, timeout=12)
            check(rejected.returncode == 1 and not rejected.stdout and len(requests) == count, "expected wildcard rejection before TLS")
            print("PASS: a wildcard in the roster rejected the entire request before any HTTPS connection.")
        finally:
            for server in servers:
                server.shutdown()
                server.server_close()


if __name__ == "__main__":
    main()
