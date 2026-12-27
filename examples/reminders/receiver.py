"""Print Entitybase webhooks after checking their signature. Standard library only."""

import hashlib
import hmac
import json
import os
import time
from http.server import BaseHTTPRequestHandler, HTTPServer

SECRET = os.environ["ENTITYBASE_WEBHOOK_SECRET"].encode()
MAX_BODY = 1024 * 1024
MAX_AGE = 300  # seconds


def valid(headers, body):
    timestamp = headers.get("X-Entitybase-Timestamp", "")
    if not (timestamp.isascii() and timestamp.isdigit()):
        return False
    if abs(time.time() - int(timestamp)) > MAX_AGE:
        return False
    digest = hmac.new(SECRET, timestamp.encode() + b"." + body, hashlib.sha256)
    expected = "v1=" + digest.hexdigest()
    supplied = headers.get("X-Entitybase-Signature", "")
    return hmac.compare_digest(supplied.encode(), expected.encode())


class Receiver(BaseHTTPRequestHandler):
    def do_POST(self):
        length = self.headers.get("Content-Length", "")
        if not (length.isascii() and length.isdigit()) or int(length) > MAX_BODY:
            self.answer(400)
            return
        body = self.rfile.read(int(length))
        if not valid(self.headers, body):
            self.answer(401)
            return
        event = json.loads(body)
        # A delivery can arrive more than once: use event["id"] to ignore repeats.
        print(event["event"], event["record_id"], event["record"], flush=True)
        self.answer(204)

    def answer(self, status):
        self.send_response(status)
        self.end_headers()


if __name__ == "__main__":
    HTTPServer(("127.0.0.1", 9000), Receiver).serve_forever()
