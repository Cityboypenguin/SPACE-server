#!/usr/bin/env bash
# ストレージの使い方の急な増え方を見つけて、メールで知らせる。
# VM の root の cron から1時間ごとに呼ぶ（deploy/azure/cron.d-space-storage-watch）。
#
# 【なぜ要るか】
# 署名付きURL（アップロード先）では大きさを縛れない。アプリが縛れるのは URL を出す
# 回数（動画は1人1時間20回、画像は120回）だけで、1回に何 GB 置かれるかは止められない。
# 受け入れで断られたファイルや、投稿されずに残ったファイル（staging）は DB に載らない
# ので、管理画面の集計では見えない。ここで置き場そのものを数える。
# Azure Monitor のアラートは、このプロジェクトの権限では作れない。
#
# 【調べること】
#   1. staging/ に置かれている量（動画・画像の置き場の合計）。Blob を直接数える。
#   2. 今日（JST）の動画のアップロード量（video_daily_stats）。
#   3. 保存中の動画の量（video_assets ほか）。全体の上限を設定していればその 80%、
#      無ければ STORAGE_WATCH_STORED_BYTES を超えたら知らせる。
#   2・3 は動画の表がまだ無い DB（動画を出す前の本番）では調べない。
#
# 【しきい値】 /opt/space/.env に書けば上書きできる（バイト）。
#   STORAGE_WATCH_STAGING_BYTES        既定 2000000000（2GB）
#   STORAGE_WATCH_DAILY_UPLOAD_BYTES   既定 2000000000（2GB）
#   STORAGE_WATCH_STORED_BYTES         既定 40000000000（40GB。全体の上限が 0 のとき）
#   STORAGE_WATCH_CONTAINERS           既定 "space-videos space-avatars space-message-media"
#
# 【通知】 healthcheck.sh と同じ。宛先は ALERT_EMAIL（無ければ SMTP_FROM）。
# 問題の組み合わせが変わったときだけ送る（同じ状態が続く間は黙る）。
# 数えられなかったこと自体も問題として知らせる（黙って監視が止まるのを避ける）。
#
# 【試す】
#   storage_watch.sh --dry-run   メールを送らず、調べた値と送る内容を表示する。
#                                状態ファイルも書き換えない。
#
# Blob の読み取りは VM のマネージド ID（IMDS のトークン）で行う。読むのは一覧だけで、
# 書き込み・削除はしない。
set -u

ENV_FILE=${ENV_FILE:-/opt/space/.env}
STATE_FILE=${STATE_FILE:-/var/lib/space-storage-watch.state}
DEPLOY_DIR=${DEPLOY_DIR:-/opt/space}
HEALTHCHECK=${HEALTHCHECK:-/usr/local/bin/space-healthcheck.sh}

DRY_RUN=no
[ "${1:-}" = "--dry-run" ] && DRY_RUN=yes

log() { printf '%s %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$*"; }

read_env() {
  # 値に = を含む場合があるので最初の = だけで切る。値は表示しない。
  sed -n "s/^$1=//p" "$ENV_FILE" 2>/dev/null | tail -1
}

setting() { # setting 名前 既定値
  local v
  v=$(read_env "$1")
  printf '%s' "${v:-$2}"
}

STAGING_LIMIT=$(setting STORAGE_WATCH_STAGING_BYTES 2000000000)
DAILY_LIMIT=$(setting STORAGE_WATCH_DAILY_UPLOAD_BYTES 2000000000)
STORED_FALLBACK=$(setting STORAGE_WATCH_STORED_BYTES 40000000000)
CONTAINERS=$(setting STORAGE_WATCH_CONTAINERS "space-videos space-avatars space-message-media")
ACCOUNT=${STORAGE_WATCH_ACCOUNT:-$(read_env AZURE_STORAGE_ACCOUNT_NAME)}

human() { # バイトを読みやすく
  awk -v b="$1" 'BEGIN { if (b >= 1e9) printf "%.2f GB", b/1e9; else if (b >= 1e6) printf "%.1f MB", b/1e6; else printf "%d B", b }'
}

# --- 1. staging の量（Blob を数える） ----------------------------------------

# 出力: 「<container> <件数> <バイト>」を1行ずつ。失敗したら「<container> error <理由>」。
count_staging() {
  ACCOUNT="$ACCOUNT" CONTAINERS="$CONTAINERS" BEARER="${STORAGE_WATCH_BEARER:-}" python3 - <<'PYEOF'
import json, os, sys, urllib.parse, urllib.request
import xml.etree.ElementTree as ET

account = os.environ["ACCOUNT"]

def token():
    # 試すとき（VM の外）は STORAGE_WATCH_BEARER でトークンを渡せる。
    if os.environ.get("BEARER"):
        return os.environ["BEARER"]
    req = urllib.request.Request(
        "http://169.254.169.254/metadata/identity/oauth2/token?api-version=2018-02-01"
        "&resource=" + urllib.parse.quote("https://storage.azure.com/", safe=""),
        headers={"Metadata": "true"})
    with urllib.request.urlopen(req, timeout=10) as r:
        return json.load(r)["access_token"]

try:
    tok = token()
except Exception as exc:
    for c in os.environ["CONTAINERS"].split():
        print(c, "error", "トークンを取れない(%s)" % type(exc).__name__)
    sys.exit(0)

for c in os.environ["CONTAINERS"].split():
    count = size = 0
    marker = ""
    try:
        while True:
            q = {"restype": "container", "comp": "list", "prefix": "staging/", "maxresults": "5000"}
            if marker:
                q["marker"] = marker
            req = urllib.request.Request(
                "https://%s.blob.core.windows.net/%s?%s" % (account, c, urllib.parse.urlencode(q)),
                headers={"Authorization": "Bearer " + tok, "x-ms-version": "2021-08-06"})
            with urllib.request.urlopen(req, timeout=30) as r:
                root = ET.fromstring(r.read())
            for b in root.iter("Blob"):
                count += 1
                size += int(b.findtext("Properties/Content-Length") or 0)
            marker = root.findtext("NextMarker") or ""
            if not marker:
                break
        print(c, count, size)
    except urllib.error.HTTPError as exc:
        print(c, "error", "HTTP %d" % exc.code)
    except urllib.error.URLError as exc:
        print(c, "error", "URLError: %s" % type(exc.reason).__name__)
    except Exception as exc:
        print(c, "error", type(exc).__name__)
PYEOF
}

# --- 2・3. DB の数字 ---------------------------------------------------------

# 読み取りだけ。日本語は使わないので文字コードの指定は要らない。
db() {
  (cd "$DEPLOY_DIR" && docker compose exec -T mysql sh -c \
    'mysql -N -B -uroot -p"$MYSQL_ROOT_PASSWORD" "$MYSQL_DATABASE" 2>/dev/null' ) <<<"$1"
}

problems=()
facts=()

if [ -z "$ACCOUNT" ]; then
  problems+=("staging を数えられない（ストレージアカウント名が分からない）")
else
  staging_total=0
  staging_errors=0
  while read -r c n b; do
    [ -n "$c" ] || continue
    if [ "$n" = "error" ]; then
      problems+=("staging を数えられない: ${c}（${b}）")
      staging_errors=$((staging_errors + 1))
      continue
    fi
    facts+=("staging $c: ${n} 件 / $(human "$b")")
    staging_total=$((staging_total + b))
  done < <(count_staging)
  # 数えられなかった置き場があるときは、合計を出さない（少なく見せないため）。
  [ "$staging_errors" -eq 0 ] && facts+=("staging 合計: $(human "$staging_total")（しきい値 $(human "$STAGING_LIMIT")）")
  if [ "$staging_total" -ge "$STAGING_LIMIT" ]; then
    problems+=("staging に $(human "$staging_total") 置かれている（しきい値 $(human "$STAGING_LIMIT")）")
  fi
fi

has_tables=$(db "SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = DATABASE() AND table_name IN ('video_daily_stats', 'video_assets', 'reported_video_retentions');")
if [ -z "$has_tables" ]; then
  problems+=("DB に問い合わせられない")
elif [ "$has_tables" != "3" ]; then
  facts+=("動画の表がまだ無いので、動画の量は調べない")
else
  today=$(TZ=Asia/Tokyo date +%Y%m%d)
  daily=$(db "SELECT COALESCE(SUM(upload_bytes), 0) FROM video_daily_stats WHERE day = $today;")
  stored=$(db "SELECT COALESCE(SUM(size_bytes), 0) FROM (SELECT size_bytes FROM video_assets WHERE purged_at IS NULL UNION ALL SELECT size_bytes FROM reported_video_retentions WHERE purged_at IS NULL) s;")
  total_limit=$(db "SELECT value FROM system_settings WHERE \`key\` = 'video_total_bytes_limit';")
  if ! [[ "$daily" =~ ^[0-9]+$ && "$stored" =~ ^[0-9]+$ ]]; then
    problems+=("動画の量を DB から読めない")
  else
    # 全体の上限があればその 80% で知らせる（上限に当たると投稿が止まるので、その前に）。
    if [[ "${total_limit:-0}" =~ ^[0-9]+$ ]] && [ "${total_limit:-0}" -gt 0 ]; then
      stored_limit=$((total_limit / 5 * 4))
      stored_note="全体の上限 $(human "$total_limit") の 80%"
    else
      stored_limit=$STORED_FALLBACK
      stored_note="全体の上限なし。目安 $(human "$stored_limit")"
    fi
    facts+=("今日の動画アップロード: $(human "$daily")（しきい値 $(human "$DAILY_LIMIT")）")
    facts+=("保存中の動画: $(human "$stored")（しきい値 $(human "$stored_limit")、${stored_note}）")
    if [ "$daily" -ge "$DAILY_LIMIT" ]; then
      problems+=("今日の動画アップロードが $(human "$daily")（しきい値 $(human "$DAILY_LIMIT")）")
    fi
    if [ "$stored" -ge "$stored_limit" ]; then
      problems+=("保存中の動画が $(human "$stored")（しきい値 $(human "$stored_limit")）")
    fi
  fi
fi

# --- 通知 --------------------------------------------------------------------

# 状態は「どの種類の問題があるか」だけで覚える。数字まで含めると、増え続ける間
# 毎時メールが出て読まれなくなる。
state_of() {
  local p out=""
  for p in "${problems[@]+"${problems[@]}"}"; do
    case "$p" in
      staging\ に*) out+="staging " ;;
      今日の*) out+="daily " ;;
      保存中の*) out+="stored " ;;
      *) out+="unreadable " ;;
    esac
  done
  printf '%s' "${out:-ok}" | tr ' ' '\n' | sort -u | tr '\n' ' ' | sed 's/ $//'
}

now=$(state_of)
prev=$(cat "$STATE_FILE" 2>/dev/null || echo unknown)

body_facts() { printf '  %s\n' "${facts[@]+"${facts[@]}"}"; }
host_line() { printf '時刻:   %s (UTC)\nホスト: %s' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$(hostname)"; }

subject=""
body=""
if [ "$now" != "ok" ]; then
  subject="[SPACE] ストレージの使用量に注意が必要です"
  body="次のことを検知しました。

$(printf '  * %s\n' "${problems[@]}")

調べた値:
$(body_facts)

対応の例:
  * 管理画面の「動画」で、今日のアップロードと保存中の量を確かめる
  * 動画だけを止める（docs/video-posts.md の「緊急停止」）
  * staging が多いときは、置いた利用者を監査ログ（署名付きURLの発行）から絞り込む

$(host_line)"
elif [ "$prev" != "ok" ] && [ "$prev" != "unknown" ]; then
  subject="[SPACE] ストレージの使用量は元に戻りました"
  body="先の注意は解消しました。

調べた値:
$(body_facts)

$(host_line)"
fi

if [ "$DRY_RUN" = "yes" ]; then
  log "dry-run: 状態 $prev -> ${now}（状態ファイルは書かない）"
  body_facts
  if [ -n "$subject" ]; then
    printf '\n--- 送る内容 ---\n件名: %s\n\n%s\n' "$subject" "$body"
  fi
  exit 0
fi

printf '%s\n' "$now" > "$STATE_FILE"

if [ "$now" = "$prev" ] || [ -z "$subject" ]; then
  exit 0
fi
if [ "$prev" = "unknown" ] && [ "$now" = "ok" ]; then
  exit 0
fi

log "状態 $prev -> ${now}。通知する"
# 送信は healthcheck と同じものを使う（SMTP の設定・宛先の決め方を1か所にする）。
"$HEALTHCHECK" --send "$subject" "$body"
