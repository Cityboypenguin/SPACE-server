"""判定サービスの口の試験（モデルは偽物。docker の中で python -m unittest で走らせる）。

  docker run --rm --network none -v $PWD/moderator/tests:/srv/tests:ro --entrypoint python \
    space-moderator:dev -m unittest discover -s /srv/tests -v
"""

import base64
import io
import json
import threading
import unittest
import urllib.error
import urllib.request
from http.server import ThreadingHTTPServer

import numpy as np
from PIL import Image

from app import server
from app.models import FrameResult


def jpeg_b64(w=64, h=48, fmt="JPEG") -> str:
    img = Image.new("RGB", (w, h), (200, 30, 30))
    buf = io.BytesIO()
    img.save(buf, format=fmt)
    return base64.b64encode(buf.getvalue()).decode()


class FakeModels:
    version = "s1-test"

    def describe(self):
        return {"model_version": self.version, "models": []}

    def run(self, images):
        return [
            FrameResult({"sexual": 0.25}, {"falconsai_nsfw": 0.25}, np.ones(512, dtype=np.float32) / np.sqrt(512))
            for _ in images
        ]


class ServerTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.httpd = ThreadingHTTPServer(("127.0.0.1", 0), server.make_handler(FakeModels(), "secret"))
        cls.base = f"http://127.0.0.1:{cls.httpd.server_address[1]}"
        threading.Thread(target=cls.httpd.serve_forever, daemon=True).start()

    @classmethod
    def tearDownClass(cls):
        cls.httpd.shutdown()

    def post(self, body, token="secret"):
        data = json.dumps(body).encode()
        req = urllib.request.Request(
            self.base + "/v1/scan", data=data, headers={"Authorization": f"Bearer {token}", "Content-Type": "application/json"}
        )
        try:
            with urllib.request.urlopen(req, timeout=10) as r:
                return r.status, json.load(r)
        except urllib.error.HTTPError as e:
            return e.code, json.load(e)

    def test_scan(self):
        status, body = self.post({"images": [jpeg_b64(), jpeg_b64()]})
        self.assertEqual(status, 200)
        self.assertEqual(body["model_version"], "s1-test")
        self.assertEqual(len(body["frames"]), 2)
        f = body["frames"][0]
        self.assertEqual(f["scores"], {"sexual": 0.25})
        self.assertEqual(len(bytes.fromhex(f["pdq"])), 32)
        self.assertEqual(len(base64.b64decode(f["embedding"])), 1024)
        self.assertTrue(0 <= f["pdq_quality"] <= 100)

    def test_rejects_wrong_token(self):
        status, _ = self.post({"images": [jpeg_b64()]}, token="wrong")
        self.assertEqual(status, 401)

    def test_rejects_non_jpeg(self):
        status, body = self.post({"images": [jpeg_b64(fmt="PNG")]})
        self.assertEqual(status, 400)
        self.assertIn("JPEG", body["error"])

    def test_rejects_large_images(self):
        status, _ = self.post({"images": [jpeg_b64(w=2000, h=100)]})
        self.assertEqual(status, 400)

    def test_rejects_too_many_images(self):
        status, _ = self.post({"images": [jpeg_b64()] * (server.MAX_IMAGES + 1)})
        self.assertEqual(status, 400)

    def test_rejects_garbage(self):
        for body in ({"images": ["not base64!!"]}, {"images": []}, {"images": [1]}, ["x"]):
            status, _ = self.post(body)
            self.assertEqual(status, 400, body)

    def test_health_needs_no_token(self):
        with urllib.request.urlopen(self.base + "/healthz", timeout=5) as r:
            self.assertEqual(r.status, 200)


if __name__ == "__main__":
    unittest.main()
