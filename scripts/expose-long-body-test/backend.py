# SPDX-License-Identifier: AGPL-3.0-or-later
# Copyright (C) 2026 Harshal Gajjar
#
# The app behind the tunnel. /big.bin and /small.txt are files (with their
# Content-Length); /nolen sends big.bin with no length, ending at close;
# /cut promises big.bin's length and hangs up 40 MB in.
import http.server, os, shutil

BIG = "/srv/big.bin"

class H(http.server.SimpleHTTPRequestHandler):
    def __init__(self, *a, **k):
        super().__init__(*a, directory="/srv", **k)

    def do_GET(self):
        if self.path == "/nolen":
            self.send_response(200)
            self.send_header("Content-Type", "application/octet-stream")
            self.send_header("Connection", "close")
            self.end_headers()
            with open(BIG, "rb") as f:
                shutil.copyfileobj(f, self.wfile)
            self.close_connection = True
            return
        if self.path == "/cut":
            self.send_response(200)
            self.send_header("Content-Type", "application/octet-stream")
            self.send_header("Content-Length", str(os.path.getsize(BIG)))
            self.end_headers()
            with open(BIG, "rb") as f:
                self.wfile.write(f.read(40 * 1024 * 1024))
            self.wfile.flush()
            self.close_connection = True
            return
        super().do_GET()

    def log_message(self, *a):
        pass

class S(http.server.ThreadingHTTPServer):
    # A visitor that stops reading resets the copy; that is not news here.
    def handle_error(self, request, client_address):
        pass

S(("127.0.0.1", 9000), H).serve_forever()
