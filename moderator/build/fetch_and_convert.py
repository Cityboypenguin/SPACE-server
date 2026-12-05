"""イメージを作るときだけ動かす。モデルを入手して SHA-256 を確かめ、ONNX にして出力先に置く。

入手するファイルは sources.json に版（コミット・リリース）と SHA-256 を固定してある。
一致しなければ止める（配布元のファイルが差し替えられても気付けるように）。
出力した ONNX の SHA-256 は models.lock.json に書き、実行時に moderator が確かめる。

PyTorch と TensorFlow は numpy の版がぶつかるので、Dockerfile の別の段階で呼び分ける。

  python fetch_and_convert.py falconsai /out   # PyTorch の段階
  python fetch_and_convert.py opennsfw2 /out   # TensorFlow の段階
  python fetch_and_convert.py clip /out        # どこでも（ダウンロードだけ）
  python fetch_and_convert.py lock /out        # 全部そろった後で models.lock.json を書く
"""

from __future__ import annotations

import hashlib
import json
import shutil
import sys
import urllib.request
from pathlib import Path

HERE = Path(__file__).parent


def sha256_of(path: Path) -> str:
    h = hashlib.sha256()
    with path.open("rb") as f:
        for chunk in iter(lambda: f.read(1 << 20), b""):
            h.update(chunk)
    return h.hexdigest()


def fetch(url: str, sha256: str, dest: Path) -> Path:
    dest.parent.mkdir(parents=True, exist_ok=True)
    print(f"fetch {url}", flush=True)
    with urllib.request.urlopen(url) as r, dest.open("wb") as f:
        shutil.copyfileobj(r, f)
    actual = sha256_of(dest)
    if actual != sha256:
        raise SystemExit(f"sha256 mismatch for {url}: {actual} != {sha256}")
    return dest


def convert_falconsai(src_dir: Path, out: Path) -> None:
    import torch
    from transformers import ViTForImageClassification

    model = ViTForImageClassification.from_pretrained(src_dir)
    model.eval()
    dummy = torch.zeros(1, 3, 224, 224)
    torch.onnx.export(
        model,
        (dummy,),
        str(out),
        input_names=["pixel_values"],
        output_names=["logits"],
        dynamic_axes={"pixel_values": {0: "batch"}, "logits": {0: "batch"}},
        opset_version=17,
        dynamo=False,
    )


def convert_opennsfw2(weights: Path, out: Path) -> None:
    import opennsfw2
    import tensorflow as tf
    import tf2onnx

    model = opennsfw2.make_open_nsfw_model(weights_path=str(weights))
    spec = (tf.TensorSpec((None, 224, 224, 3), tf.float32, name="input"),)

    @tf.function(input_signature=spec)
    def serve(x):
        return model(x, training=False)

    tf2onnx.convert.from_function(serve, input_signature=spec, opset=17, output_path=str(out))


MODEL_NAMES = ("falconsai_nsfw", "clip_vit_b32_vision", "opennsfw2")


def main() -> None:
    step, out = sys.argv[1], Path(sys.argv[2])
    out.mkdir(parents=True, exist_ok=True)
    work = Path("/tmp/models-src")
    sources = json.loads((HERE / "sources.json").read_text())

    if step == "falconsai":
        # Falconsai（Apache-2.0）: Hugging Face の固定したコミットから。
        fs = sources["falconsai_nsfw"]
        src_dir = work / "falconsai"
        for name, sha in fs["files"].items():
            fetch(f"{fs['base_url']}/{name}", sha, src_dir / name)
        convert_falconsai(src_dir, out / "falconsai_nsfw.onnx")
    elif step == "clip":
        # CLIP ViT-B/32 の画像側（MIT）: 配布されている ONNX をそのまま使う。
        cs = sources["clip_vit_b32_vision"]
        fetch(cs["url"], cs["sha256"], out / "clip_vit_b32_vision.onnx")
    elif step == "opennsfw2":
        # OpenNSFW2（MIT。元の Yahoo open_nsfw は BSD-2-Clause）: 比べるためだけに入れる。
        os_ = sources["opennsfw2"]
        weights = fetch(os_["url"], os_["sha256"], work / "open_nsfw_weights.h5")
        convert_opennsfw2(weights, out / "opennsfw2.onnx")
    elif step == "quantize":
        # Falconsai（ViT-B/16）は 32 ビット小数のままだと CPU 1つで1枚数秒かかる。重みを 8 ビット
        # 整数にして速くする（点数のずれは build/compare_quantized.py で確かめる）。
        # 元のファイルは比べるために falconsai_nsfw_fp32.onnx として残す（イメージには入れない）。
        from onnxruntime.quantization import QuantType, quantize_dynamic

        fp32 = out / "falconsai_nsfw_fp32.onnx"
        (out / "falconsai_nsfw.onnx").rename(fp32)
        quantize_dynamic(str(fp32), str(out / "falconsai_nsfw.onnx"), weight_type=QuantType.QInt8)
    elif step == "lock":
        lock = {
            name: {
                "file": f"{name}.onnx",
                "sha256": sha256_of(out / f"{name}.onnx"),
                "license": sources[name]["license"],
                "source": sources[name]["source"],
            }
            for name in MODEL_NAMES
        }
        (out / "models.lock.json").write_text(json.dumps(lock, indent=2) + "\n")
        print(json.dumps(lock, indent=2))
    else:
        raise SystemExit(f"unknown step: {step}")


if __name__ == "__main__":
    main()
