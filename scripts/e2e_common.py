"""e2e スクリプトの共通処理。

接続先は SPACE_E2E_URL（既定は http://localhost:8080/query）、管理者の認証情報は
SPACE_ENV_FILE（既定は .env）の INIT_ADMIN_* から読む。
"""
import json, os, subprocess, time, urllib.error, urllib.request
from urllib.parse import urlsplit

URL = os.environ.get("SPACE_E2E_URL", "http://localhost:8080/query")
WS_URL = URL.replace("http", "ws", 1)


def gql(query, variables=None, token=None):
    req = urllib.request.Request(URL, data=json.dumps({"query": query, "variables": variables or {}}).encode(),
                                 headers={"Content-Type": "application/json", **({"Authorization": f"Bearer {token}"} if token else {})})
    # サーバーのレート制限(429)に当たったら、少し待って最大5回やり直す。
    for attempt in range(6):
        try:
            with urllib.request.urlopen(req, timeout=30) as r:
                return json.load(r)
        except urllib.error.HTTPError as e:
            if e.code != 429 or attempt == 5:
                raise
            time.sleep(2 + attempt * 2)


def ok(d):
    assert "errors" not in d, d["errors"]
    return d["data"]


def err(d):
    assert "errors" in d, f"expected an error, got {d}"
    return d["errors"][0]["message"]


def read_env():
    path = os.environ.get("SPACE_ENV_FILE", ".env")
    with open(path, encoding="utf-8") as f:
        return dict(l.strip().split("=", 1) for l in f if "=" in l and not l.lstrip().startswith("#"))


# --- 動画の e2e で使う処理 -------------------------------------------------------
ROOT = os.path.join(os.path.dirname(os.path.abspath(__file__)), "..")


def denied(query, variables, token):
    """拒否されたことを確かめ、理由（HTTP の状態かエラーの文言）を返す。"""
    try:
        d = gql(query, variables, token)
    except urllib.error.HTTPError as e:
        return f"HTTP {e.code}"
    return err(d)


def via_localhost(url, headers=None):
    # 署名やURLの host は host.docker.internal だが、Mac からは名前が引けないことがある。
    host = urlsplit(url).netloc
    return url.replace(host, "localhost:" + host.split(":")[-1], 1), {**(headers or {}), "Host": host}


def fetch_status(url):
    """署名付きURLを GET し、HTTP の状態を返す（本文は読み捨てる）。"""
    u, h = via_localhost(url)
    try:
        with urllib.request.urlopen(urllib.request.Request(u, headers=h), timeout=30) as r:
            r.read()
            return r.status
    except urllib.error.HTTPError as e:
        return e.code


def test_video_bytes():
    with open(os.path.join(ROOT, "internal", "upload", "testdata", "video", "noaudio.mp4"), "rb") as f:
        return f.read()


def test_jpeg(size="64x36"):
    return subprocess.run(["ffmpeg", "-v", "error", "-f", "lavfi", "-i", f"color=c=gray:s={size}", "-frames:v", "1",
                           "-f", "image2", "-c:v", "mjpeg", "pipe:1"], capture_output=True, check=True).stdout


def put(target, body, content_type):
    headers = {h["name"]: h["value"] for h in target.get("headers") or []}
    headers.setdefault("Content-Type", content_type)
    u, h = via_localhost(target["uploadUrl"], headers)
    urllib.request.urlopen(urllib.request.Request(u, data=body, method="PUT", headers=h), timeout=30).read()


def upload_video(token, video=None, thumb=None):
    """動画とサムネイルを staging に置き、送信に渡す VideoUploadInput を返す。"""
    q = """query{
      presignedVideoUploadUrl{uploadUrl objectKey headers{name value}}
      presignedVideoThumbnailUploadUrl{uploadUrl objectKey headers{name value}}}"""
    d = ok(gql(q, token=token))
    put(d["presignedVideoUploadUrl"], video or test_video_bytes(), "video/mp4")
    put(d["presignedVideoThumbnailUploadUrl"], thumb or test_jpeg(), "image/jpeg")
    return {"objectKey": d["presignedVideoUploadUrl"]["objectKey"],
            "thumbnailObjectKey": d["presignedVideoThumbnailUploadUrl"]["objectKey"]}


def upload_image(token, query="presignedMediaUploadUrl"):
    """画像を staging に置き、MediaUploadInput を返す。既定は投稿用。メッセージの添付（DM・チャット）は
    presignedMessageMediaUploadUrl（非公開の置き場）を渡す。"""
    t = ok(gql(f"query{{{query}(contentType:\"image/jpeg\"){{uploadUrl objectKey headers{{name value}}}}}}",
               token=token))[query]
    put(t, test_jpeg("320x180"), "image/jpeg")
    return {"objectKey": t["objectKey"], "contentType": "image/jpeg", "width": 320, "height": 180}


def mysql(sql):
    """ローカル開発用 DB に SQL を流す（docker compose の mysql）。"""
    return subprocess.run(["docker", "compose", "exec", "-T", "mysql", "sh", "-c",
                           'mysql -N -B --default-character-set=utf8mb4 -uroot -p"$MYSQL_ROOT_PASSWORD" "$MYSQL_DATABASE" 2>/dev/null'],
                          input=sql, capture_output=True, text=True, check=True, cwd=ROOT).stdout.strip()


def new_users(prefix, names, display):
    """使い捨てのテスト用ユーザーを作ってログインし、(ID, トークン, パスワード) を返す。"""
    import secrets
    run = secrets.token_hex(3)
    pw = "T" + secrets.token_urlsafe(12) + "1a"   # 使い捨て（出力しない）
    ids, tokens, emails = {}, {}, {}
    for name in names:
        acct = f"{prefix}{run}{name}"
        emails[name] = f"{acct}@example.test"
        ids[name] = ok(gql("mutation($i:CreateUserInput!){createUser(input:$i){ID}}",
                           {"i": {"accountID": acct, "name": f"{display}{name}", "email": emails[name],
                                  "password": pw, "otp": "000000"}}))["createUser"]["ID"]
        tokens[name] = ok(gql("mutation($i:LoginInput!){loginUser(input:$i){token}}",
                              {"i": {"email": emails[name], "password": pw}}))["loginUser"]["token"]
    return ids, tokens, emails, pw


def admin_token():
    env = read_env()
    return ok(gql("mutation($i:LoginInput!){loginAdministrator(input:$i){token}}",
                  {"i": {"email": env["INIT_ADMIN_EMAIL"], "password": env["INIT_ADMIN_PASSWORD"]}}))["loginAdministrator"]["token"]
