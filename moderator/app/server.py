"""判定サービスの HTTP の口。

app（Go）からだけ呼ばれる。Docker の内部ネットワークに置き、ポートは公開しない。
DB・Blob には触らず、受け取った JPEG を判定して点数を返すだけ。

  GET  /healthz     起動しているか（認証なし）
  GET  /v1/models   読み込んだモデルと版
  POST /v1/scan     {"images": ["<base64 の JPEG>", ...]} → 1枚ごとの点数・PDQ・埋め込み

受け取るのは JPEG だけ（動画や他の形式のパーサーを動かさない）。枚数・大きさ・画素数に
上限を付ける。判定は CPU を食うので、同時には1件ずつ行う。
"""

from __future__ import annotations

import base64
import binascii
import hmac
import io
import json
import logging
import os
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

import numpy as np
from PIL import Image

from . import pdq
from .models import Models, threads_from_env

# 1回に受け取る枚数（動画は最大40コマ＋サムネイル）。
MAX_IMAGES = 48
# 1枚の JPEG の大きさ（app は長辺 512px に縮めて送る）。
MAX_IMAGE_BYTES = 1 << 20
# 1枚の長辺の上限（縮め損ねたものを受けない）。
MAX_SIDE = 1024
# 要求の本文の上限（base64 で 4/3 倍になる）。
MAX_BODY = MAX_IMAGES * MAX_IMAGE_BYTES * 4 // 3 + 4096

# 解凍爆弾を防ぐ（MAX_SIDE の2乗より少し大きく）。
Image.MAX_IMAGE_PIXELS = MAX_SIDE * MAX_SIDE * 2

log = logging.getLogger("moderator")


class BadRequest(Exception):
    pass


def decode_jpeg(b64: str) -> Image.Image:
    try:
        raw = base64.b64decode(b64, validate=True)
    except (binascii.Error, ValueError) as e:
        raise BadRequest("image is not base64") from e
    if len(raw) > MAX_IMAGE_BYTES:
        raise BadRequest("image is too large")
    if not raw.startswith(b"\xff\xd8\xff"):
        raise BadRequest("image is not a JPEG")
    try:
        img = Image.open(io.BytesIO(raw))
        if img.format != "JPEG":
            raise BadRequest("image is not a JPEG")
        if max(img.size) > MAX_SIDE:
            raise BadRequest("image is too large")
        img.load()
    except (OSError, Image.DecompressionBombError) as e:
        raise BadRequest("image cannot be decoded") from e
    return img.convert("RGB")


def scan(models: Models, images: list[Image.Image]) -> dict:
    results = models.run(images)
    frames = []
    for img, r in zip(images, results):
        h, quality = pdq.hash_image(img)
        frames.append(
            {
                "scores": r.scores,
                "detail": r.detail,
                "pdq": h,
                "pdq_quality": quality,
                # float16 で返す（app はそのまま保存する。512 次元で 1KB）。
                "embedding": base64.b64encode(r.embedding.astype(np.float16).tobytes()).decode(),
            }
        )
    return {"model_version": models.version, "frames": frames}


def make_handler(models: Models, token: str):
    lock = threading.Lock()

    class Handler(BaseHTTPRequestHandler):
        server_version = "moderator"
        sys_version = ""

        def log_message(self, fmt, *args):  # 既定の標準エラーへの出力を使わない
            pass

        def _send(self, status: int, body: dict) -> None:
            data = json.dumps(body).encode()
            self.send_response(status)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(data)))
            self.end_headers()
            self.wfile.write(data)

        def _authorized(self) -> bool:
            got = self.headers.get("Authorization", "")
            return bool(token) and hmac.compare_digest(got, f"Bearer {token}")

        def do_GET(self):
            if self.path == "/healthz":
                return self._send(200, {"ok": True, "model_version": models.version})
            if not self._authorized():
                return self._send(401, {"error": "unauthorized"})
            if self.path == "/v1/models":
                return self._send(200, models.describe())
            return self._send(404, {"error": "not found"})

        def do_POST(self):
            if self.path != "/v1/scan":
                return self._send(404, {"error": "not found"})
            if not self._authorized():
                return self._send(401, {"error": "unauthorized"})
            try:
                length = int(self.headers.get("Content-Length", ""))
            except ValueError:
                return self._send(411, {"error": "length required"})
            if length <= 0 or length > MAX_BODY:
                return self._send(413, {"error": "body is too large"})
            try:
                body = json.loads(self.rfile.read(length))
                items = body.get("images") if isinstance(body, dict) else None
                if not isinstance(items, list) or not items or len(items) > MAX_IMAGES:
                    raise BadRequest(f"images must be a list of 1 to {MAX_IMAGES}")
                if not all(isinstance(s, str) for s in items):
                    raise BadRequest("images must be strings")
                images = [decode_jpeg(s) for s in items]
            except (BadRequest, json.JSONDecodeError) as e:
                return self._send(400, {"error": str(e)})
            start = time.monotonic()
            with lock:
                try:
                    result = scan(models, images)
                except Exception:  # noqa: BLE001  モデルの失敗は 500 で返し、落ちない
                    log.exception("scan failed")
                    return self._send(500, {"error": "scan failed"})
            result["took_ms"] = round((time.monotonic() - start) * 1000)
            return self._send(200, result)

    return Handler


def main() -> None:
    logging.basicConfig(level=logging.INFO, format="%(asctime)s %(levelname)s %(name)s %(message)s")
    token = os.environ.get("MODERATOR_TOKEN", "")
    if not token:
        raise SystemExit("MODERATOR_TOKEN must be set")
    model_dir = Path(os.environ.get("MODERATOR_MODEL_DIR", "/models"))
    models = Models(model_dir, threads_from_env())
    port = int(os.environ.get("MODERATOR_PORT", "8090"))
    httpd = ThreadingHTTPServer(("0.0.0.0", port), make_handler(models, token))
    log.info("moderator listening on :%d (model_version %s)", port, models.version)
    httpd.serve_forever()


if __name__ == "__main__":
    main()
