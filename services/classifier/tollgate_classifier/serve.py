"""Serve classifier versions over HTTP. Standard library server, onnxruntime for scoring.

    python -m tollgate_classifier.serve --models models --listen 127.0.0.1:8090

POST /v1/score   {"model": "tollgate-injection@v2", "text": "..."}  ->  {"score": 0.97, "model": "...", "version": "v2"}
GET  /v1/models  the versions that are loaded
GET  /v1/drift   score drift for each version since it was loaded (PSI against the training baseline)
GET  /healthz    200 when at least one model is loaded

A model name with no @version means the newest version. An unknown version is a 404, never a silent fallback,
because a rollout of "v2" must never quietly be served by "v1".

Set TG_CLASSIFIER_TOKEN to require a bearer token.
"""

from __future__ import annotations

import argparse
import hmac
import json
import os
import threading
from collections import deque
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

import numpy as np
import onnxruntime as ort

from .drift import drift_report
from .text import normalize

NAME = "tollgate-injection"
MAX_BODY = 256 * 1024
WINDOW = 5000  # recent scores kept per version for the drift check


class Loaded:
    def __init__(self, path: Path):
        self.meta = json.loads((path / "meta.json").read_text())
        opts = ort.SessionOptions()
        opts.intra_op_num_threads = 1
        opts.inter_op_num_threads = 1
        self.session = ort.InferenceSession(str(path / "model.onnx"), opts, providers=["CPUExecutionProvider"])
        self.input = self.session.get_inputs()[0].name
        self.lock = threading.Lock()
        self.recent: deque[float] = deque(maxlen=WINDOW)

    def score(self, text: str) -> float:
        x = np.array([[normalize(text)]], dtype=object)
        probs = self.session.run(None, {self.input: x})[1]
        s = float(probs[0][1])
        with self.lock:
            self.recent.append(s)
        return s


class Registry:
    def __init__(self, root: Path):
        self.versions: dict[str, Loaded] = {}
        for d in sorted(root.iterdir()) if root.exists() else []:
            if (d / "model.onnx").exists() and (d / "meta.json").exists():
                self.versions[d.name] = Loaded(d)

    def latest(self) -> str | None:
        if not self.versions:
            return None
        return max(self.versions, key=lambda v: self.versions[v].meta["trained_at"] + v)

    def resolve(self, model: str) -> tuple[str, Loaded] | None:
        name, _, ver = model.partition("@")
        if name != NAME:
            return None
        ver = ver or self.latest() or ""
        m = self.versions.get(ver)
        return (ver, m) if m else None


def make_handler(reg: Registry, token: str):
    class H(BaseHTTPRequestHandler):
        protocol_version = "HTTP/1.1"

        def log_message(self, *a):  # quiet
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

        def _authed(self) -> bool:
            if not token:
                return True
            got = self.headers.get("Authorization", "")
            return hmac.compare_digest(got.encode("utf-8", "replace"), ("Bearer " + token).encode())

        def do_GET(self):
            if self.path == "/healthz":
                return self._send(200 if reg.versions else 503, {"ok": bool(reg.versions)})
            if not self._authed():
                return self._send(401, {"error": "unauthorized"})
            if self.path == "/v1/models":
                return self._send(200, {"name": NAME, "latest": reg.latest(), "versions": {
                    v: {"threshold": m.meta["threshold"], "trained_at": m.meta["trained_at"], "parent": m.meta.get("parent")}
                    for v, m in reg.versions.items()}})
            if self.path == "/v1/drift":
                out = {}
                for v, m in reg.versions.items():
                    with m.lock:
                        cur = list(m.recent)
                    out[v] = drift_report(m.meta["reference_scores"], cur)
                return self._send(200, out)
            self._send(404, {"error": "not found"})

        def do_POST(self):
            if self.path != "/v1/score":
                return self._send(404, {"error": "not found"})
            if not self._authed():
                return self._send(401, {"error": "unauthorized"})
            try:
                n = int(self.headers.get("Content-Length", "0"))
            except ValueError:
                return self._send(400, {"error": "bad length"})
            if n <= 0 or n > MAX_BODY:
                return self._send(413 if n > MAX_BODY else 400, {"error": "body size"})
            try:
                req = json.loads(self.rfile.read(n))
                model, text = req["model"], req["text"]
                if not isinstance(model, str) or not isinstance(text, str):
                    raise TypeError
            except (ValueError, KeyError, TypeError):
                return self._send(400, {"error": "need model and text as strings"})
            hit = reg.resolve(model)
            if hit is None:
                return self._send(404, {"error": f"unknown model {model!r}"})
            ver, m = hit
            self._send(200, {"score": m.score(text), "model": NAME, "version": ver})

    return H


def serve(models: Path, listen: str, token: str = "") -> ThreadingHTTPServer:
    host, _, port = listen.rpartition(":")
    reg = Registry(models)
    srv = ThreadingHTTPServer((host or "127.0.0.1", int(port)), make_handler(reg, token))
    srv.daemon_threads = True
    srv.registry = reg  # type: ignore[attr-defined]
    return srv


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("--models", default="models")
    ap.add_argument("--listen", default="127.0.0.1:8090")
    a = ap.parse_args()
    srv = serve(Path(a.models), a.listen, os.environ.get("TG_CLASSIFIER_TOKEN", ""))
    print(f"classifier serving {list(srv.registry.versions)} on {a.listen}", flush=True)  # type: ignore[attr-defined]
    srv.serve_forever()


if __name__ == "__main__":
    main()
