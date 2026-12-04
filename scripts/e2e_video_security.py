"""動画の権限まわり（SEC-021・SEC-023・SEC-027）を、ローカルのサーバーに対して通しで確かめる。

使い方（ローカルのサーバーが http://localhost:8080 で動いている状態で）:

    DISABLE_USER_VALIDATION=true docker compose up -d app   # テスト用ユーザーをメール認証なしで作るため
    python3 scripts/e2e_video_security.py
    docker compose up -d app                                # 終わったら通常の設定に戻す

確かめること:
- SEC-021 見られない動画（他人の授業チャット）と、存在しない動画（DB から消した正しい形式のID）が
  同じ「動画が見つかりません」になる。
- SEC-023 一般ユーザーが管理者の操作を呼ぶと、ID が不正でも有効でも forbidden。有効な動画も消えない。
- SEC-027 凍結したユーザーは、凍結前に取ったトークンでも動画の URL 発行・投稿・送信ができない。
最後に "ALL OK" が出れば成功。

注意:
- ローカル開発用 DB にテスト用ユーザー（@example.test）と投稿・メッセージが残る。
- 「存在しない動画」を作るため、テスト用に作った動画の行をローカル DB から直接消す
  （docker compose exec mysql を使う）。
- 管理者の認証情報は .env（SPACE_ENV_FILE で変更可）の INIT_ADMIN_* を読む。
"""
import json, os, secrets, subprocess, urllib.error, urllib.request

from e2e_common import err, gql, ok, read_env

HERE = os.path.dirname(os.path.abspath(__file__))
VIDEO = open(os.path.join(HERE, "..", "internal", "upload", "testdata", "video", "noaudio.mp4"), "rb").read()


def via_localhost(url, headers=None):
    # 署名やURLの host は host.docker.internal だが、Mac からは名前が引けないことがある。
    from urllib.parse import urlsplit
    host = urlsplit(url).netloc
    return url.replace(host, "localhost:" + host.split(":")[-1], 1), {**(headers or {}), "Host": host}


def thumbnail_jpeg():
    out = subprocess.run(["ffmpeg", "-v", "error", "-f", "lavfi", "-i", "color=c=gray:s=64x36", "-frames:v", "1",
                          "-f", "image2", "-c:v", "mjpeg", "pipe:1"], capture_output=True, check=True)
    return out.stdout


THUMB = thumbnail_jpeg()


def put(target, body, content_type):
    headers = {h["name"]: h["value"] for h in target.get("headers") or []}
    headers.setdefault("Content-Type", content_type)
    u, h = via_localhost(target["uploadUrl"], headers)
    urllib.request.urlopen(urllib.request.Request(u, data=body, method="PUT", headers=h), timeout=30).read()


def upload_video(token):
    q = """query{
      presignedVideoUploadUrl{uploadUrl objectKey headers{name value}}
      presignedVideoThumbnailUploadUrl{uploadUrl objectKey headers{name value}}}"""
    d = ok(gql(q, token=token))
    put(d["presignedVideoUploadUrl"], VIDEO, "video/mp4")
    put(d["presignedVideoThumbnailUploadUrl"], THUMB, "image/jpeg")
    return {"objectKey": d["presignedVideoUploadUrl"]["objectKey"],
            "thumbnailObjectKey": d["presignedVideoThumbnailUploadUrl"]["objectKey"]}


def send_video(token, room_id):
    m = ok(gql("mutation($r:ID!,$v:VideoUploadInput){sendMessage(roomID:$r,content:\"\",videoInput:$v){ID video{ID}}}",
               {"r": room_id, "v": upload_video(token)}, token))["sendMessage"]
    assert m["video"], m
    return m["video"]["ID"]


def denied(query, variables, token):
    """拒否されたことを確かめ、理由（HTTP の状態かエラーの文言）を返す。"""
    try:
        d = gql(query, variables, token)
    except urllib.error.HTTPError as e:
        return f"HTTP {e.code}"
    return err(d)


def mysql(sql):
    return subprocess.run(["docker", "compose", "exec", "-T", "mysql", "sh", "-c",
                           'mysql -N -B --default-character-set=utf8mb4 -uroot -p"$MYSQL_ROOT_PASSWORD" "$MYSQL_DATABASE" 2>/dev/null'],
                          input=sql, capture_output=True, text=True, check=True,
                          cwd=os.path.join(HERE, "..")).stdout.strip()


# --- 準備 ---------------------------------------------------------------------
run = secrets.token_hex(3)
pw = "T" + secrets.token_urlsafe(12) + "1a"   # 使い捨て（出力しない）
users, ids = {}, {}
for name in ("a", "b", "c"):
    acct = f"vsec{run}{name}"
    ids[name] = ok(gql("mutation($i:CreateUserInput!){createUser(input:$i){ID}}",
                       {"i": {"accountID": acct, "name": f"動画権限試験{name}", "email": f"{acct}@example.test",
                              "password": pw, "otp": "000000"}}))["createUser"]["ID"]
    users[name] = ok(gql("mutation($i:LoginInput!){loginUser(input:$i){token}}",
                         {"i": {"email": f"{acct}@example.test", "password": pw}}))["loginUser"]["token"]
env = read_env()
adm = ok(gql("mutation($i:LoginInput!){loginAdministrator(input:$i){token}}",
             {"i": {"email": env["INIT_ADMIN_EMAIL"], "password": env["INIT_ADMIN_PASSWORD"]}}))["loginAdministrator"]["token"]
cur = ok(gql("query{currentSemester{year semester}}", token=adm))["currentSemester"]
course = ok(gql("query($y:Int,$s:String){adminListCourses(year:$y,semester:$s,dayOfWeek:\"月\",limit:1){items{ID roomID courseName}}}",
                {"y": cur["year"], "s": cur["semester"]}, adm))["adminListCourses"]["items"][0]
# 授業チャットは学生なら誰でも読める（usecase/chat/access.go）ので、「見られない動画」には
# a と c の DM（b は参加していない）を使う。
ok(gql("mutation($c:ID!){registerTimetableEntry(courseID:$c){ID}}", {"c": course["ID"]}, users["c"]))
dm = ok(gql("mutation($u:ID!){getOrCreateDMRoom(targetUserID:$u){ID}}", {"u": ids["c"]}, users["a"]))["getOrCreateDMRoom"]["ID"]
print("準備: テスト用ユーザー3人。a と c の DM を作成（b は参加していない）")

visible = send_video(users["a"], dm)
gone = send_video(users["a"], dm)
print("準備: a が DM に動画を2本送信")

# --- SEC-021 ------------------------------------------------------------------
PLAY = "mutation($v:ID!){requestVideoPlayback(videoID:$v){url}}"
not_member = denied(PLAY, {"v": visible}, users["b"])
# 2本目を DB から消し、「正しい形式だが存在しない ID」にする。
media_id = mysql(f"SELECT media_id FROM video_assets ORDER BY media_id DESC LIMIT 1;")
mysql(f"DELETE FROM message_videos WHERE media_id = {int(media_id)}; DELETE FROM video_assets WHERE media_id = {int(media_id)}; DELETE FROM media WHERE id = {int(media_id)};")
missing_for_member = denied(PLAY, {"v": gone}, users["a"])
missing_for_other = denied(PLAY, {"v": gone}, users["b"])
print(f"SEC-021 見られない動画: {not_member!r} / 存在しない動画（b）: {missing_for_other!r} / 存在しない動画（a）: {missing_for_member!r}")
assert not_member == missing_for_other == missing_for_member == "動画が見つかりません", (not_member, missing_for_other, missing_for_member)
print("SEC-021 OK")

# --- SEC-023 ------------------------------------------------------------------
admin_ops = [
    ("adminRemoveVideo（不正なID）", "mutation{adminRemoveVideo(videoID:\"not-an-id\")}", {}),
    ("adminRemoveVideo（有効なID）", "mutation($v:ID!){adminRemoveVideo(videoID:$v)}", {"v": visible}),
    ("adminUpdateVideoRetention", "mutation{adminUpdateVideoRetention(days:1,expectedNewlyExpiredCount:0){currentDays}}", {}),
    ("adminUpdateVideoLimits", "mutation{adminUpdateVideoLimits(input:{purgeGraceDays:0,purgeBatchSize:1,dailyUploadLimitPerUser:0,dailyBytesLimitPerUser:0,totalBytesLimit:0}){retentionDays}}", {}),
    ("adminRequestReportedVideoPlayback", "mutation{adminRequestReportedVideoPlayback(reportID:\"x\"){url}}", {}),
    ("adminVideoStorageStats", "query{adminVideoStorageStats{stored{count}}}", {}),
    ("adminPreviewVideoRetention", "query{adminPreviewVideoRetention(days:1){currentDays}}", {}),
]
settings_before = mysql("SELECT GROUP_CONCAT(CONCAT(`key`,'=',value) ORDER BY `key`) FROM system_settings WHERE `key` LIKE 'video%';")
for label, q, v in admin_ops:
    msg = denied(q, v, users["b"])
    print(f"SEC-023 {label}: {msg!r}")
    assert msg == "forbidden", (label, msg)
removed = mysql(f"SELECT COUNT(*) FROM video_assets va JOIN message_videos mv ON mv.media_id = va.media_id WHERE va.removed_at IS NULL;")
assert int(removed) >= 1
settings_after = mysql("SELECT GROUP_CONCAT(CONCAT(`key`,'=',value) ORDER BY `key`) FROM system_settings WHERE `key` LIKE 'video%';")
assert settings_before == settings_after, (settings_before, settings_after)
still = denied(PLAY, {"v": visible}, users["a"])  # 作り直しの前なので再生は「処理しています」になる（消えていれば「削除されました」）
assert "削除" not in still, still
print(f"SEC-023 有効な動画は消えていない（a の再生: {still!r}）、設定は変わっていない OK")

# --- SEC-027 ------------------------------------------------------------------
frozen = users["c"]   # 凍結の前に取ったトークン
ok(gql("mutation($u:ID!){freezeUser(id:$u)}", {"u": ids["c"]}, adm))
checks = [
    ("presignedVideoUploadUrl", "query{presignedVideoUploadUrl{objectKey}}", {}),
    ("createPost", "mutation{createPost(input:{content:\"凍結試験\"}){ID}}", {}),
    ("sendMessage（授業チャット）", "mutation($r:ID!){sendMessage(roomID:$r,content:\"凍結試験\"){ID}}", {"r": course["roomID"]}),
    ("sendMessage（DM）", "mutation($r:ID!){sendMessage(roomID:$r,content:\"凍結試験\"){ID}}", {"r": dm}),
]
for label, q, v in checks:
    msg = denied(q, v, frozen)
    print(f"SEC-027 {label}: {msg!r}")
    assert msg.startswith("HTTP 401") or "frozen" in msg or "unauthorized" in msg, (label, msg)
login = denied("mutation($i:LoginInput!){loginUser(input:$i){token}}",
               {"i": {"email": f"vsec{run}c@example.test", "password": pw}}, None)
print(f"SEC-027 loginUser: {login!r}")
ok(gql("mutation($u:ID!){unfreezeUser(id:$u)}", {"u": ids["c"]}, adm))
print("SEC-027 OK")

print("ALL OK")
