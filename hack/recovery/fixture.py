"""Project lookup, authenticated HTTP origin and route probe for the Kind cluster."""
import hashlib
import hmac
import http.client
import http.server
import json
import os
from pathlib import Path
import secrets
import socket
import socketserver
import ssl
import sys
import time
from base64 import urlsafe_b64encode

ENGINE = "abc12345.default.svc.cluster.local"
ROUTE = "web.t." + ENGINE


def write_credentials(directory):
    secret = secrets.token_hex(32)
    def encode(value):
        return urlsafe_b64encode(value).rstrip(b"=")
    header = encode(b'{"alg":"HS256","typ":"JWT"}')
    payload = encode(json.dumps({"exp": int(time.time()) + 3600}).encode())
    data = header + b"." + payload
    (directory / "token").write_bytes(data + b"." + encode(hmac.digest(secret.encode(), data, hashlib.sha256)))
    (directory / "signing").write_text(secret)
    (directory / "origin").write_text(secrets.token_hex(32))


class Fixture(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        if self.path.startswith("/api/projects/tunnels/"):
            if self.headers.get("Authorization") != "Bearer " + os.environ["PROJECT_TOKEN"]:
                return self.send_error(403)
            if not Path("/tmp/online").exists():
                # send_error emits HTML, which the SDK treats as an access gateway.
                self.send_response(503)
                self.send_header("Content-Type", "application/json")
                self.end_headers()
                self.wfile.write(b'{"error":"project lookup unavailable"}')
                return
            body = json.dumps({"id": "fixture", "endpoint": "abc12345", "routing": "global",
                               "domain": "default.svc.cluster.local", "enginePort": 443}).encode()
        elif self.path == "/origin" and hmac.compare_digest(self.headers.get("X-Origin", ""), os.environ["ORIGIN"]):
            body = b"kind origin"
        else:
            return self.send_error(401)
        self.send_response(200)
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *_args):
        pass


class SilentHandshake(socketserver.BaseRequestHandler):
    def handle(self):
        # Accept the real ClientHello but leave the deadline with the agent.
        if not self.request.recv(4096):
            return
        start = time.monotonic()
        while self.request.recv(4096):
            pass
        if time.monotonic() - start >= 1:
            print("client ended an unanswered handshake", flush=True)


def probe(token, expected):
    context = ssl.create_default_context(cafile="/trust/ca.pem")
    with socket.create_connection((ENGINE, 443), timeout=4) as raw:
        with context.wrap_socket(raw, server_hostname=ROUTE) as stream:
            stream.sendall(f"GET /origin HTTP/1.1\r\nHost: {ROUTE}\r\nX-Origin: {token}\r\nConnection: close\r\n\r\n".encode())
            response = http.client.HTTPResponse(stream)
            response.begin()
            body = response.read()
            if response.status not in expected or (response.status == 200 and body != b"kind origin"):
                raise ValueError(f"origin status {response.status}, expected {expected}")


if __name__ == "__main__":
    if sys.argv[1] == "credentials":
        write_credentials(Path(sys.argv[2]))
    elif sys.argv[1] == "check-backoff":
        attempts = [json.loads(line) for line in sys.stdin if line.strip()]
        after_online = False
        checked = 0
        for event in attempts:
            if event.get("msg") == "Tunnel online":
                after_online = True
            elif after_online and event.get("msg") == "Tunnel disconnected; retrying":
                if event.get("retry_in") != "1s":
                    raise ValueError("a recovered tunnel retained its previous backoff")
                after_online = False
                checked += 1
        if checked < 2:
            sys.exit(1)
    elif sys.argv[1] == "check-outage":
        conn = http.client.HTTPConnection("127.0.0.1", 8080, timeout=4)
        try:
            conn.request("GET", "/api/projects/tunnels/fixture",
                         headers={"Authorization": "Bearer " + os.environ["PROJECT_TOKEN"]})
            response = conn.getresponse()
            if response.status != 503 or response.headers.get_content_type() != "application/json":
                raise ValueError("expected a JSON 503 from the project fixture")
            if not json.load(response).get("error"):
                raise ValueError("missing project lookup error")
        finally:
            conn.close()
    elif sys.argv[1] == "probe":
        probe("anonymous", (401,))
        probe(os.environ["ORIGIN"], (200,))
    elif sys.argv[1] == "timeout":
        with socketserver.ThreadingTCPServer(("", 443), SilentHandshake) as server:
            server.serve_forever()
    elif sys.argv[1] == "offline":
        trust = ssl.create_default_context(cafile="/trust/ca.pem")
        with socket.create_connection((ENGINE, 443), timeout=4) as raw:
            with trust.wrap_socket(raw, server_hostname=ENGINE):
                pass
        try:
            probe(os.environ["ORIGIN"], (404, 503))
        except (ssl.SSLEOFError, ConnectionResetError, http.client.RemoteDisconnected):
            pass
    else:
        http.server.ThreadingHTTPServer(("", 8080), Fixture).serve_forever()
