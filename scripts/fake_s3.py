#!/usr/bin/env python3
"""A tiny stand-in for S3 storage, so picture uploads can be tried without any account.

    python scripts/fake_s3.py            # listens on http://127.0.0.1:9400

then start catalog with these set (PowerShell: $env:NAME='value'):

    S3_ENDPOINT=http://127.0.0.1:9400/s3   S3_REGION=local
    S3_ACCESS_KEY_ID=local                 S3_SECRET_ACCESS_KEY=local
    S3_PUBLIC_URL=http://127.0.0.1:9400/s3/event-images

DEVELOPMENT ONLY. It checks no signature and keeps files in memory, so it proves the flow
works, not that real storage will accept the requests. It listens on this machine only.
"""

import sys
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import urlsplit

FILES: dict[str, tuple[bytes, str]] = {}
MAX_BYTES = 10 * 1024 * 1024
UPLOAD_LIMIT = 3 * 1024 * 1024


class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def reply(self, status: int, body: bytes = b"", content_type: str = "application/xml") -> None:
        self.send_response(status)
        # The browser uploads from the web app's origin, so storage has to allow it.
        self.send_header("Access-Control-Allow-Origin", "*")
        self.send_header("Access-Control-Allow-Methods", "GET, PUT, OPTIONS")
        self.send_header("Access-Control-Allow-Headers", "content-type")
        if status != 204:
            self.send_header("Content-Type", content_type)
            self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        if self.command != "HEAD" and status != 204:
            self.wfile.write(body)

    def do_OPTIONS(self) -> None:
        self.reply(204)

    def do_PUT(self) -> None:
        size = int(self.headers.get("Content-Length", "0"))
        # Like the real buckets: uploads have a 3 MB limit.
        limit = UPLOAD_LIMIT if "/event-uploads/" in self.path else MAX_BYTES
        if size > limit:
            if size <= MAX_BYTES:
                self.rfile.read(size)  # let the sender finish, so it receives the answer
            self.close_connection = True
            return self.reply(413)
        FILES[urlsplit(self.path).path] = (self.rfile.read(size), self.headers.get("Content-Type", "application/octet-stream"))
        self.reply(200)

    def do_GET(self) -> None:
        url = urlsplit(self.path)
        signed = "Authorization" in self.headers or "X-Amz-Signature" in url.query
        if "/event-uploads/" in url.path and not signed:
            return self.reply(403)  # like a private bucket: no anonymous reading
        found = FILES.get(url.path)
        if not found:
            return self.reply(404, b'<?xml version="1.0"?><Error><Code>NoSuchKey</Code></Error>')
        self.reply(200, found[0], found[1])

    def do_DELETE(self) -> None:
        FILES.pop(urlsplit(self.path).path, None)
        self.reply(204)


if __name__ == "__main__":
    port = int(sys.argv[1]) if len(sys.argv) > 1 else 9400
    print(f"fake S3 on http://127.0.0.1:{port} (development only, files are kept in memory)", flush=True)
    ThreadingHTTPServer(("127.0.0.1", port), Handler).serve_forever()
