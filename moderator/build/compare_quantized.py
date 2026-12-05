"""量子化の前後で Falconsai の点数がどれだけずれるかを確かめる（計測用、イメージには入れない）。

  python compare_quantized.py <models の出力先> <画像のフォルダー>

フォルダーの画像（JPEG・PNG・WebP）を moderator と同じ前処理にかけ、32 ビット小数と 8 ビット整数の
点数を並べる。ずれの最大・平均と、しきい値（0.5・0.8・0.95）の上下が入れ替わった枚数を出す。
画像そのものは出力しない（ファイル名も出さない）。
"""

import sys
import time
from pathlib import Path

import numpy as np
import onnxruntime as ort
from PIL import Image

sys.path.insert(0, str(Path(__file__).resolve().parent.parent))
from app.models import _softmax, preprocess_vit  # noqa: E402

ort.disable_telemetry_events()


def session(path: Path) -> ort.InferenceSession:
    o = ort.SessionOptions()
    o.intra_op_num_threads = 1
    return ort.InferenceSession(str(path), o, providers=["CPUExecutionProvider"])


def main() -> None:
    models, images = Path(sys.argv[1]), Path(sys.argv[2])
    fp32 = session(models / "falconsai_nsfw_fp32.onnx")
    int8 = session(models / "falconsai_nsfw.onnx")
    a, b, ta, tb = [], [], 0.0, 0.0
    for p in sorted(images.iterdir()):
        if p.suffix.lower() not in (".jpg", ".jpeg", ".png", ".webp"):
            continue
        img = Image.open(p).convert("RGB")
        img.thumbnail((512, 512))
        x = preprocess_vit(img)[None]
        t = time.perf_counter()
        a.append(float(_softmax(fp32.run(None, {"pixel_values": x})[0])[0, 1]))
        ta += time.perf_counter() - t
        t = time.perf_counter()
        b.append(float(_softmax(int8.run(None, {"pixel_values": x})[0])[0, 1]))
        tb += time.perf_counter() - t
    a, b = np.array(a), np.array(b)
    d = np.abs(a - b)
    print(f"images={len(a)}")
    print(f"time per image: fp32 {ta / len(a) * 1000:.0f}ms, int8 {tb / len(a) * 1000:.0f}ms")
    print(f"abs diff: max {d.max():.4f}, mean {d.mean():.4f}, p95 {np.percentile(d, 95):.4f}")
    print(f"fp32 scores: max {a.max():.4f}, p99 {np.percentile(a, 99):.4f}, mean {a.mean():.4f}")
    print(f"int8 scores: max {b.max():.4f}, p99 {np.percentile(b, 99):.4f}, mean {b.mean():.4f}")
    for th in (0.5, 0.8, 0.95):
        flips = int(((a >= th) != (b >= th)).sum())
        print(f"threshold {th}: fp32 over {int((a >= th).sum())}, int8 over {int((b >= th).sum())}, flipped {flips}")


if __name__ == "__main__":
    main()
