"""Local-only semantic failure rehearsal. Never installs or modifies a business service."""

import argparse
import json
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path


def before(rows):
    return sum(rows)


def buggy(rows):
    return sum(rows[:-1])


def serve(marker, port=0, lifetime=1800, response=None):
    class Handler(BaseHTTPRequestHandler):
        def do_GET(self):
            if self.path != "/receipts/smoke":
                self.send_error(404)
                return
            try:
                phase = marker.read_text().strip()
            except OSError:
                phase = "normal"
            body = json.dumps(
                {
                    "status": "ok",
                    "total": (buggy if phase == "bad" else before)([22, 14, 10]),
                }
            ).encode()
            # A JSON dictionary literal doubles as an isolated Python release fixture.
            # Never import or execute the supplied file.
            if response:
                body = json.dumps(json.loads(response.read_text())).encode()
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

        def log_message(self, *args):
            pass

    with ThreadingHTTPServer(("127.0.0.1", port), Handler) as server:
        server.timeout = 1
        print(
            json.dumps(dict(port=server.server_port, path="/receipts/smoke")),
            flush=True,
        )
        stop = time.monotonic() + lifetime
        while time.monotonic() < stop:
            server.handle_request()
            if marker.exists() and marker.read_text().strip() == "stop":
                break


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("--marker", type=Path, required=True)
    parser.add_argument("--port", type=int, default=0)
    parser.add_argument("--lifetime", type=int, default=1800)
    parser.add_argument("--response", type=Path)
    args = parser.parse_args()
    serve(args.marker, args.port, args.lifetime, args.response)
