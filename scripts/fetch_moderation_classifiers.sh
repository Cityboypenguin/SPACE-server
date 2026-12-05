#!/usr/bin/env bash
# 学習した分類器（重み）を、非公開のリポジトリから取ってくる（docs/content-moderation.md）。
#
#   scripts/fetch_moderation_classifiers.sh <置き場>      例: .moderation-classifiers
#
# 置き場に <カテゴリ>.json を書く。アプリは MODERATION_CLASSIFIERS_DIR のファイルが変わったら
# 読み直すので、再起動は要らない。重みは公開しないので、このリポジトリ（公開）には入れない
# （.moderation-classifiers/ は .gitignore 済み）。
#
# 要るもの: gh（リポジトリを読める人でログイン済み）、python3。
set -euo pipefail

LABELS_REPO="${LABELS_REPO:-ne241099c/SPACE-moderation-labels}"
CATEGORIES=(sexual violence)

dir="${1:?使い方: $0 <置き場>}"
mkdir -p "$dir"
tmp=$(mktemp -d "$dir/.fetch.XXXXXX")  # 同じディスクに置き、mv を一瞬で終わらせる
trap 'rm -rf "$tmp"' EXIT

raw() { gh api -H "Accept: application/vnd.github.raw+json" "repos/$LABELS_REPO/contents/$1"; }

model_version=$(raw MODEL_VERSION | tr -d '[:space:]')
echo "リポジトリの moderator の版: $model_version"

for cat in "${CATEGORIES[@]}"; do
  raw "classifiers/$cat/current.json" >"$tmp/$cat.json"
  # 形と版を確かめる（アプリも読むときに確かめる。ここでは取り違えを早く知るため）
  python3 -I - "$tmp/$cat.json" "$cat" "$model_version" <<'PY'
import json, math, sys
path, cat, mv = sys.argv[1:]
d = json.load(open(path))
dim = sum(512 if f == "clip" else 1 for f in d["features"])
assert d["format"] == 1, "format"
assert d["category"] == cat, f"category {d['category']}"
assert len(d["weights"]) == dim, "weights"
assert all(math.isfinite(w) for w in d["weights"] + [d["bias"]]), "finite"
note = "" if d["model_version"] == mv else f"（moderator の版 {d['model_version']} 用。今の版 {mv} とは違うので使われない）"
print(f"  {cat}: {d['version']}{note}")
PY
done

# 全部取れてから置き換える（途中で失敗したら前のまま）
for cat in "${CATEGORIES[@]}"; do
  mv -f "$tmp/$cat.json" "$dir/$cat.json"
done
echo "書きました: $dir"
