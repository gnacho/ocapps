"""A stand-in for the pieces install.sh probes through the public URL.

One mode per scenario of #176. It binds to loopback on a port the OS picks and
prints that port on the first line of stdout, so the test never has to guess a
free one. Used by install_proxy_probe_test.sh.

    python3 fake_opencloud.py <html|json|gw|mixed>
"""

import sys
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

MODE = sys.argv[1]

# What the OpenCloud web UI answers to a path it does not know: its own SPA
# shell. The browser then parses the leading '<' as JSON and reports
# "Unexpected token '<'", which is ocphotos#163.
WEB_UI = (200, "text/html; charset=utf-8", b"<!DOCTYPE html><html></html>")
# What ocapps answers to a request with no session: a refusal, in JSON.
OCAPPS = (401, "application/json", b'{"error":"unauthenticated"}')
# What a proxy answers when the route is published and the upstream is not
# reachable from it, the container case.
BAD_GATEWAY = (502, "text/html", b"<html><body>502 Bad Gateway</body></html>")


class Handler(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def do_GET(self):
        if MODE == "html":
            status, ctype, body = WEB_UI
        elif MODE == "json":
            status, ctype, body = OCAPPS
        elif MODE == "gw":
            status, ctype, body = BAD_GATEWAY
        elif MODE == "mixed":
            # Only the photos namespace is published.
            published = self.path.startswith("/ocphotos-api/")
            status, ctype, body = OCAPPS if published else WEB_UI
        else:
            raise SystemExit("unknown mode: " + MODE)
        self.send_response(status)
        self.send_header("Content-Type", ctype)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)


server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
print(server.server_address[1], flush=True)
server.serve_forever()
