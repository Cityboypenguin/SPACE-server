#!/usr/bin/env bash
# 学習した重みを、非公開リポジトリから取って、本番の VM に送る（docs/content-moderation.md）。
#
#   scripts/deploy_moderation_classifiers.sh            # 確かめて、聞いてから送る
#   scripts/deploy_moderation_classifiers.sh --dry-run  # 取って確かめるだけ（VM には何もしない）
#
# 取って確かめるところは fetch_moderation_classifiers.sh と同じ。VM には鍵を置かず、
# このスクリプトを動かす人が SSH で送る。アプリは置き場のファイルが変わると読み直す
# （再起動は要らない）。本番に書くので、送る前に今の版と新しい版を見せて確認する。
#
# 設定（環境変数で変えられる）:
#   VM_SSH=azureuser@20.243.81.35   VM_KEY=~/.ssh/azure_space
#   VM_DIR=/opt/space/moderation-classifiers
set -euo pipefail

VM_SSH="${VM_SSH:-azureuser@20.243.81.35}"
VM_KEY="${VM_KEY:-$HOME/.ssh/azure_space}"
VM_DIR="${VM_DIR:-/opt/space/moderation-classifiers}"
CATEGORIES=(sexual violence)
dry_run=0
[ "${1:-}" = "--dry-run" ] && dry_run=1

here=$(cd "$(dirname "$0")" && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

"$here/fetch_moderation_classifiers.sh" "$tmp/new"

ssh_opts=(-i "$VM_KEY" -o BatchMode=yes -o ConnectTimeout=10)
ver() { python3 -I -c 'import json,sys; print(json.load(open(sys.argv[1]))["version"])' "$1"; }

echo
echo "送り先: $VM_SSH:$VM_DIR"
for cat in "${CATEGORIES[@]}"; do
  new=$(ver "$tmp/new/$cat.json")
  if ssh "${ssh_opts[@]}" "$VM_SSH" "test -f '$VM_DIR/$cat.json'" 2>/dev/null; then
    old=$(ssh "${ssh_opts[@]}" "$VM_SSH" "python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))[\"version\"])' '$VM_DIR/$cat.json'" 2>/dev/null || echo "（読めない）")
  else
    old="（まだ無い）"
  fi
  mark=""; [ "$old" = "$new" ] && mark="  ← 変わらない"
  printf '  %-9s %s → %s%s\n' "$cat" "$old" "$new" "$mark"
done

if [ "$dry_run" = 1 ]; then echo "--dry-run なので、ここまで。"; exit 0; fi

read -r -p "本番の VM に送りますか？ [y/N] " ans
[ "$ans" = "y" ] || { echo "やめました。"; exit 1; }

# 全部送れてから置き換える（途中で失敗したら前のまま）
stage=".incoming.$$"
ssh "${ssh_opts[@]}" "$VM_SSH" "mkdir -p '$VM_DIR/$stage'"
scp "${ssh_opts[@]}" -q "$tmp"/new/*.json "$VM_SSH:$VM_DIR/$stage/"
ssh "${ssh_opts[@]}" "$VM_SSH" "cd '$VM_DIR' && chmod 640 '$stage'/*.json && mv -f '$stage'/*.json . && rmdir '$stage'"
echo "送りました。アプリは次の読み直しで新しい版を使います。"
