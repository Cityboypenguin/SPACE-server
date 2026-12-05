# 判定サービス（docs/content-moderation.md）。
#
# モデルの入手と ONNX への変換は前の段階で行い、動かすイメージには ONNX Runtime と
# 前処理に要るものだけを入れる（PyTorch・TensorFlow は入れない）。
# 入手するファイルは build/sources.json で版と SHA-256 を固定してある。

# --- Falconsai（PyTorch → ONNX） --------------------------------------------------
FROM python:3.12-slim AS convert-torch
WORKDIR /build
RUN pip install --no-cache-dir --index-url https://download.pytorch.org/whl/cpu torch==2.15.0 \
 && pip install --no-cache-dir transformers==5.26.0 safetensors onnx==1.23.2 onnxscript
COPY build/ ./
RUN python fetch_and_convert.py falconsai /out

# --- OpenNSFW2（Keras → ONNX）。TensorFlow 2.15 は Python 3.11 まで -------------------
FROM python:3.11-slim AS convert-tf
WORKDIR /build
RUN pip install --no-cache-dir tensorflow==2.15.1 tf2onnx==1.16.1 numpy==1.26.4 \
    Pillow scikit-image opencv-python-headless gdown tqdm matplotlib \
 && pip install --no-cache-dir --no-deps opennsfw2==0.10.2
COPY build/ ./
RUN python fetch_and_convert.py opennsfw2 /out

# --- Falconsai の量子化、CLIP（配布の ONNX をそのまま）、全部の SHA-256 の記録 -----------
FROM python:3.12-slim AS models
WORKDIR /build
RUN pip install --no-cache-dir onnxruntime==1.32.0 onnx==1.23.2 numpy==2.5.5 pillow==13.0.0
COPY build/ ./
COPY --from=convert-torch /out/ /out/
COPY --from=convert-tf /out/ /out/
# 量子化の前のファイルは /extra へ移し、動かすイメージには入れない（比べる計測でだけ使う）。
RUN python fetch_and_convert.py quantize /out \
 && mkdir /extra && mv /out/falconsai_nsfw_fp32.onnx /extra/ \
 && python fetch_and_convert.py clip /out && python fetch_and_convert.py lock /out

# --- 量子化の前後の点数のずれを測る（docker build --target compare。動かすイメージとは別） ----
FROM models AS compare
COPY app/ /srv/app/
RUN cp /extra/falconsai_nsfw_fp32.onnx /out/ && mkdir -p /srv/build && cp compare_quantized.py /srv/build/
WORKDIR /srv
ENTRYPOINT ["python", "/srv/build/compare_quantized.py", "/out"]

# --- pdqhash は arm64 の配布物が無いので組み立てる -----------------------------------
FROM python:3.12-slim AS wheels
RUN apt-get update && apt-get install -y --no-install-recommends g++ && rm -rf /var/lib/apt/lists/*
COPY requirements.txt /tmp/requirements.txt
RUN pip wheel --no-cache-dir -w /wheels -r /tmp/requirements.txt

# --- 動かすイメージ -----------------------------------------------------------------
FROM python:3.12-slim
RUN useradd --system --uid 10001 --no-create-home moderator
COPY --from=wheels /wheels /wheels
RUN pip install --no-cache-dir --no-index /wheels/* && rm -rf /wheels
COPY --from=models /out/ /models/
COPY app/ /srv/app/
COPY LICENSES.md /srv/LICENSES.md
WORKDIR /srv
USER moderator
ENV MODERATOR_MODEL_DIR=/models PYTHONDONTWRITEBYTECODE=1 PYTHONUNBUFFERED=1
EXPOSE 8090
HEALTHCHECK --interval=30s --timeout=5s --start-period=60s \
  CMD python -c "import urllib.request,sys; sys.exit(0 if urllib.request.urlopen('http://127.0.0.1:8090/healthz', timeout=4).status == 200 else 1)"
CMD ["python", "-m", "app.server"]
