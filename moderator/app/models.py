"""判定に使うモデル（ONNX Runtime で CPU だけで動かす）。

モデルのファイルはイメージを作るときに入れ、SHA-256 を固定してある（moderator/models.lock）。
実行中にダウンロードはしない。どのモデルを読んだかは model_version にまとめて返し、app の側で
判定ごとに記録する（モデルを変えたら判定し直せるように）。
"""

from __future__ import annotations

import hashlib
import io
import json
import os
from dataclasses import dataclass
from pathlib import Path

import numpy as np
import onnxruntime as ort
from PIL import Image

# 判定の書き方（前処理・点数のまとめ方）を変えたら上げる。model_version に入る。
SCORING_VERSION = "1"

# 1度にモデルへ通す枚数。大きいほど速いが、メモリの山が大きくなる。
BATCH = max(1, int(os.environ.get("MODERATOR_BATCH", "8") or "8"))


@dataclass(frozen=True)
class ModelFile:
    name: str
    path: Path
    sha256: str
    license: str
    source: str


def sha256_of(path: Path) -> str:
    h = hashlib.sha256()
    with path.open("rb") as f:
        for chunk in iter(lambda: f.read(1 << 20), b""):
            h.update(chunk)
    return h.hexdigest()


def load_lock(model_dir: Path) -> dict[str, ModelFile]:
    """models.lock.json を読み、ファイルの SHA-256 が一致することを確かめる。"""
    lock = json.loads((model_dir / "models.lock.json").read_text())
    files: dict[str, ModelFile] = {}
    for name, entry in lock.items():
        path = model_dir / entry["file"]
        actual = sha256_of(path)
        if actual != entry["sha256"]:
            raise RuntimeError(f"{name}: sha256 mismatch ({actual} != {entry['sha256']})")
        files[name] = ModelFile(name, path, actual, entry["license"], entry["source"])
    return files


# ONNX Runtime の利用状況の送信を止める（外へは何も出さない。コンテナーも外へ出られない
# ネットワークに置く）。
ort.disable_telemetry_events()


def _session(path: Path, threads: int) -> ort.InferenceSession:
    opts = ort.SessionOptions()
    opts.intra_op_num_threads = threads
    opts.inter_op_num_threads = 1
    opts.graph_optimization_level = ort.GraphOptimizationLevel.ORT_ENABLE_ALL
    return ort.InferenceSession(str(path), sess_options=opts, providers=["CPUExecutionProvider"])


def _softmax(x: np.ndarray) -> np.ndarray:
    e = np.exp(x - x.max(axis=-1, keepdims=True))
    return e / e.sum(axis=-1, keepdims=True)


# --- 前処理 -------------------------------------------------------------------------

VIT_MEAN = np.array([0.5, 0.5, 0.5], dtype=np.float32)
VIT_STD = np.array([0.5, 0.5, 0.5], dtype=np.float32)
CLIP_MEAN = np.array([0.48145466, 0.4578275, 0.40821073], dtype=np.float32)
CLIP_STD = np.array([0.26862954, 0.26130258, 0.27577711], dtype=np.float32)


def preprocess_vit(img: Image.Image) -> np.ndarray:
    """Falconsai（ViTImageProcessor）: 224×224 へ bilinear で縮め、0.5/0.5 で正規化。NCHW。"""
    x = np.asarray(img.resize((224, 224), Image.BILINEAR), dtype=np.float32) / 255.0
    x = (x - VIT_MEAN) / VIT_STD
    return x.transpose(2, 0, 1)


def preprocess_clip(img: Image.Image) -> np.ndarray:
    """CLIP: 短い辺を 224 へ bicubic で縮め、中央を 224×224 で切り抜き、CLIP の平均・分散で正規化。"""
    w, h = img.size
    scale = 224 / min(w, h)
    nw, nh = max(224, round(w * scale)), max(224, round(h * scale))
    img = img.resize((nw, nh), Image.BICUBIC)
    left, top = (nw - 224) // 2, (nh - 224) // 2
    img = img.crop((left, top, left + 224, top + 224))
    x = np.asarray(img, dtype=np.float32) / 255.0
    x = (x - CLIP_MEAN) / CLIP_STD
    return x.transpose(2, 0, 1)


def preprocess_opennsfw(img: Image.Image) -> np.ndarray:
    """OpenNSFW（Yahoo の前処理）: 256×256 へ縮めて JPEG を通し、中央 224×224、BGR、平均を引く。NHWC。"""
    resized = img.resize((256, 256), Image.BILINEAR)
    buf = io.BytesIO()
    resized.save(buf, format="JPEG")
    buf.seek(0)
    x = np.asarray(Image.open(buf).convert("RGB"), dtype=np.float32)
    x = x[16:240, 16:240, ::-1]
    return x - np.array([104, 117, 123], dtype=np.float32)


# --- 判定 ---------------------------------------------------------------------------


@dataclass
class FrameResult:
    scores: dict[str, float]  # カテゴリ（app の理由のコード）→ 0〜1
    detail: dict[str, float]  # モデルごとの生の点数（試作で比べるため）
    embedding: np.ndarray  # CLIP の埋め込み（L2 正規化済み、512 次元）


class Models:
    """読み込んだモデルの組。判定は1度に1件ずつ（呼ぶ側で直列にする）。"""

    def __init__(self, model_dir: Path, threads: int = 1):
        self.files = load_lock(model_dir)
        self.nsfw_vit = _session(self.files["falconsai_nsfw"].path, threads)
        self.clip = _session(self.files["clip_vit_b32_vision"].path, threads)
        # OpenNSFW2 は比べるためだけに入れる（試作）。無ければ飛ばす。
        self.opennsfw = (
            _session(self.files["opennsfw2"].path, threads) if "opennsfw2" in self.files else None
        )
        digest = hashlib.sha256(
            (SCORING_VERSION + "".join(f.sha256 for _, f in sorted(self.files.items()))).encode()
        ).hexdigest()
        self.version = f"s{SCORING_VERSION}-{digest[:12]}"

    def describe(self) -> dict:
        return {
            "model_version": self.version,
            "models": [
                {"name": f.name, "sha256": f.sha256, "license": f.license, "source": f.source}
                for _, f in sorted(self.files.items())
            ],
        }

    def run(self, images: list[Image.Image]) -> list[FrameResult]:
        """BATCH 枚ずつに分けて判定する（41 枚を一度に通すとメモリが 1.4GB を超えるため）。"""
        out: list[FrameResult] = []
        for i in range(0, len(images), BATCH):
            out.extend(self._run(images[i : i + BATCH]))
        return out

    def _run(self, images: list[Image.Image]) -> list[FrameResult]:
        vit_in = np.stack([preprocess_vit(i) for i in images])
        logits = self.nsfw_vit.run(None, {self.nsfw_vit.get_inputs()[0].name: vit_in})[0]
        nsfw = _softmax(logits)[:, 1]  # id2label: 0 normal, 1 nsfw

        clip_in = np.stack([preprocess_clip(i) for i in images])
        clip_out = self.clip.run(["image_embeds"], {"pixel_values": clip_in})[0]
        emb = clip_out / np.linalg.norm(clip_out, axis=-1, keepdims=True)

        open_scores = None
        if self.opennsfw is not None:
            on_in = np.stack([preprocess_opennsfw(i) for i in images])
            out = self.opennsfw.run(None, {self.opennsfw.get_inputs()[0].name: on_in})[0]
            open_scores = out[:, 1]

        results = []
        for k in range(len(images)):
            detail = {"falconsai_nsfw": float(nsfw[k])}
            if open_scores is not None:
                detail["opennsfw2"] = float(open_scores[k])
            # 試作では Falconsai を sexual の点数にする（計測の後に決め直す）。
            results.append(FrameResult({"sexual": float(nsfw[k])}, detail, emb[k].astype(np.float32)))
        return results


def threads_from_env() -> int:
    try:
        return max(1, int(os.environ.get("MODERATOR_THREADS", "1")))
    except ValueError:
        return 1
