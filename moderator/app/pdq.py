"""PDQ（Meta の知覚ハッシュ、ThreatExchange・BSD）。pdqhash（MIT）で計算する。

256 ビットのハッシュを 64 桁の16進で返す。似た画像ほどハミング距離が小さい
（ThreatExchange の推奨は 31 以下で「同じ」）。quality は 0〜100 で、のっぺりした画像など
ハッシュが当てにならないものは低い（app の側で照合に使うかを決める）。
"""

from __future__ import annotations

import numpy as np
import pdqhash
from PIL import Image


def hash_image(img: Image.Image) -> tuple[str, int]:
    bits, quality = pdqhash.compute(np.asarray(img.convert("RGB")))
    packed = np.packbits(np.asarray(bits, dtype=np.uint8))
    return packed.tobytes().hex(), int(quality)
