"""Serve the suspect ranker over HTTP.

    python -m tollgate_ranker.serve --model models/ranker/ranker.txt --listen 127.0.0.1:8095

POST /v1/rank  {"metric": "block_rate", "candidates": [evidence, ...]}  ->  {"suspects": [{"id","score","reason"}, ...]}
GET  /healthz

Evidence has the shape described in features.py. Set TG_RANKER_TOKEN to require a bearer token.
"""

from __future__ import annotations

import argparse
import hmac
import json
import math
import os
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

import lightgbm as lgb

from .features import KINDS
from .rank import rank_incident

MAX_BODY = 1024 * 1024
MAX_CANDIDATES = 200
_COUNTS = ("pre_total", "pre_bad", "post_total", "post_bad")


def validate(req: dict) -> list[dict]:
    """Return the candidate list or raise ValueError with a short reason."""
    cands = req.get("candidates")
    if req.get("metric") not in ("block_rate", "slow_calls"):
        raise ValueError("metric must be block_rate or slow_calls")
    if not isinstance(cands, list) or not 1 <= len(cands) <= MAX_CANDIDATES:
        raise ValueError(f"candidates must hold 1 to {MAX_CANDIDATES} items")
    for c in cands:
        if not isinstance(c, dict) or not isinstance(c.get("id"), str) or c.get("kind") not in KINDS:
            raise ValueError("each candidate needs a string id and a known kind")
        nums = [c.get("changed_minutes_before"), c.get("rollout_pct", 100), c.get("overlap", 0)]
        for part in ("slice", "rest"):
            p = c.get(part)
            if not isinstance(p, dict):
                raise ValueError(f"{part} is required")  # noqa: TRY004
            nums += [p.get(k) for k in _COUNTS]
        if any(not isinstance(v, (int, float)) or isinstance(v, bool) or not math.isfinite(v) or v < 0 for v in nums):
            raise ValueError("numbers must be finite and not negative")
        for part in ("slice", "rest"):
            if c[part]["pre_bad"] > c[part]["pre_total"] or c[part]["post_bad"] > c[part]["post_total"]:
                raise ValueError("bad calls cannot exceed total calls")
    return cands


def make_handler(model: lgb.Booster, token: str):
    class H(BaseHTTPRequestHandler):
        protocol_version = "HTTP/1.1"

        def log_message(self, *a):
            pass

        def _send(self, code: int, body: dict):
            raw = json.dumps(body).encode()
            self.send_response(code)
            if code >= 400:
                # The body may be unread, so the connection cannot be reused safely.
                self.send_header("Connection", "close")
                self.close_connection = True
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(raw)))
            self.end_headers()
            self.wfile.write(raw)

        def do_GET(self):
            if self.path == "/healthz":
                return self._send(200, {"ok": True})
            self._send(404, {"error": "not found"})

        def do_POST(self):
            if self.path != "/v1/rank":
                return self._send(404, {"error": "not found"})
            if token and not hmac.compare_digest(self.headers.get("Authorization", "").encode("utf-8", "replace"), ("Bearer " + token).encode()):
                return self._send(401, {"error": "unauthorized"})
            try:
                n = int(self.headers.get("Content-Length", "0"))
            except ValueError:
                return self._send(400, {"error": "bad length"})
            if n <= 0 or n > MAX_BODY:
                return self._send(413 if n > MAX_BODY else 400, {"error": "body size"})
            try:
                req = json.loads(self.rfile.read(n))
                cands = validate(req)
            except (ValueError, TypeError, AttributeError) as e:
                return self._send(400, {"error": str(e)})
            self._send(200, {"suspects": rank_incident(model, req["metric"], cands)})

    return H


def serve(model_path: Path, listen: str, token: str = "") -> ThreadingHTTPServer:
    host, _, port = listen.rpartition(":")
    srv = ThreadingHTTPServer((host or "127.0.0.1", int(port)), make_handler(lgb.Booster(model_file=str(model_path)), token))
    srv.daemon_threads = True
    return srv


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("--model", default="models/ranker/ranker.txt")
    ap.add_argument("--listen", default="127.0.0.1:8095")
    a = ap.parse_args()
    srv = serve(Path(a.model), a.listen, os.environ.get("TG_RANKER_TOKEN", ""))
    print(f"ranker serving on {a.listen}", flush=True)
    srv.serve_forever()


if __name__ == "__main__":
    main()
