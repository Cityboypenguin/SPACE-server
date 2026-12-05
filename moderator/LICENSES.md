# 判定サービスが使うモデル・ライブラリのライセンス

2026-12-05 に配布元で確認した（docs/content-moderation.md の「判定するもの」）。

| 名前 | 何に使う | ライセンス | 入手元 |
|---|---|---|---|
| Falconsai/nsfw_image_detection | 性的な画像の判定（`sexual` の点数） | Apache-2.0 | https://huggingface.co/Falconsai/nsfw_image_detection |
| OpenNSFW2 | 性的な画像の判定（比べるためだけ） | MIT（重みの元の Yahoo open_nsfw は BSD-2-Clause） | https://github.com/bhky/opennsfw2 / https://github.com/yahoo/open_nsfw |
| OpenAI CLIP ViT-B/32（画像側、Xenova による ONNX） | 学習用の特徴量 | MIT | https://github.com/openai/CLIP / https://huggingface.co/Xenova/clip-vit-base-patch32 |
| pdqhash | PDQ（知覚ハッシュ） | MIT | https://pypi.org/project/pdqhash/ |
| PDQ（ThreatExchange） | 同上のアルゴリズム | BSD | https://github.com/facebook/ThreatExchange |
| ONNX Runtime | モデルの実行 | MIT | https://pypi.org/project/onnxruntime/ |
| NumPy / Pillow | 前処理 | BSD-3-Clause / MIT-CMU | |

使わないもの: NudeNet（AGPL-3.0）、OpenCLIP の LAION で学習した重み（重みのライセンスの記載が無い）。

OpenAI CLIP のモデルカードは実運用での利用を想定外としている（禁止ではない）。CLIP は特徴量に
だけ使い、CLIP の点数だけで処分しない。
