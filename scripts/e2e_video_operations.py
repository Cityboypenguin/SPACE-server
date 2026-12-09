"""動画の運用の機能（緊急停止・通報・公開の停止と再開・画像と動画の一覧）を、ローカルのサーバーに
対して通しで確かめる。

使い方（ローカルのサーバーが http://localhost:8080 で動いている状態で、リポジトリの直下から）:

    DISABLE_USER_VALIDATION=true docker compose up -d app   # テスト用ユーザーをメール認証なしで作るため
    python3 scripts/e2e_video_operations.py
    docker compose up -d app                                # 終わったら通常の設定に戻す

確かめること:
- 緊急停止: 一般ユーザーは切り替えられない。停止中は API を直接呼んでも動画の投稿（URL の発行・
  受け入れ）と再生ができない。停止前に出た再生用URL・アップロード用URLの扱い。他の機能（文章・画像の投稿、メッセージ、
  通報、ログイン）は止まらない。管理者の確認は続けられる。再開すると元に戻る。
- 通報と公開の停止: 利用者・管理者の通報、通報の一覧（動画を含むもの）、通報の写しの動画の再生、
  動画を外す・元に戻す、画像を外す・元に戻す、画像・動画の一覧（DM の画像・動画を含まない・新しい順）。
- 管理者用の操作は、一般ユーザーが呼ぶと forbidden。
最後に "ALL OK" が出れば成功。

注意:
- ローカル開発用 DB にテスト用ユーザー（@example.test）と投稿・メッセージ・通報が残る。
- 途中で失敗しても、緊急停止は必ず解除してから終わる。
"""
import time

from e2e_common import (admin_token, denied, err, fetch_status, gql, mysql, new_users, ok, put, test_jpeg,
                        test_video_bytes, upload_image, upload_video)

results = []


def check(area, what, passed, detail=""):
    results.append((area, what, "OK" if passed else "NG", detail))
    print(f"[{'OK' if passed else 'NG'}] {area} | {what} | {detail}")
    assert passed, (area, what, detail)


STOPPED = "停止しています"
POST_Q = "query($p:ID!){getPostByID(id:$p){ID media{ID} video{ID status thumbnailUrl restorableUntil}}}"
PLAY = "mutation($v:ID!){requestVideoPlayback(videoID:$v){url expiresAt}}"
SET = "mutation($s:Boolean!){adminSetVideoSuspended(suspended:$s){suspended}}"


def post_video(token, content, video_input):
    return ok(gql("mutation($i:CreatePostInput!){createPost(input:$i){ID video{ID}}}",
                  {"i": {"content": content, "videoInput": video_input}}, token))["createPost"]


def wait_available(post_id, token, timeout=180):
    """サーバーでの作り直しが済み、再生できるようになるのを待つ。"""
    deadline = time.time() + timeout
    while time.time() < deadline:
        v = ok(gql(POST_Q, {"p": post_id}, token))["getPostByID"]["video"]
        if v and v["status"] == "AVAILABLE":
            return v
        time.sleep(3)
    raise AssertionError(f"video of post {post_id} did not become AVAILABLE")


def video_count():
    # ローカル DB の動画の行の数。同時に他から投稿されない前提（ローカルで1人で流す）。
    return int(mysql("SELECT COUNT(*) FROM video_assets;") or 0)


# --- 準備 ---------------------------------------------------------------------
ids, users, emails, pw = new_users("vops", ("a", "b"), "動画運用試験")
adm = admin_token()
ok(gql(SET, {"s": False}, adm))   # 前の実行が途中で止まっていても、動いている状態から始める
cur = ok(gql("query{currentSemester{year semester}}", token=adm))["currentSemester"]
course = ok(gql("query($y:Int,$s:String){adminListCourses(year:$y,semester:$s,dayOfWeek:\"月\",limit:1){items{ID roomID}}}",
                {"y": cur["year"], "s": cur["semester"]}, adm))["adminListCourses"]["items"][0]
for n in ("a", "b"):
    ok(gql("mutation($c:ID!){registerTimetableEntry(courseID:$c){ID}}", {"c": course["ID"]}, users[n]))
dm = ok(gql("mutation($u:ID!){getOrCreateDMRoom(targetUserID:$u){ID}}", {"u": ids["b"]}, users["a"]))["getOrCreateDMRoom"]["ID"]

# a の投稿（動画つき）を1本作り、再生できるまで待つ。
p1 = post_video(users["a"], "動画運用試験の投稿", upload_video(users["a"]))
v1 = p1["video"]["ID"]
wait_available(p1["ID"], users["a"])
# 授業チャットに動画を送り、b が通報しておく（停止中に管理者が通報の写しを再生できるかを見るため）。
m1 = ok(gql("mutation($r:ID!,$v:VideoUploadInput){sendMessage(roomID:$r,content:\"\",videoInput:$v){ID}}",
            {"r": course["roomID"], "v": upload_video(users["a"])}, users["a"]))["sendMessage"]["ID"]
msg_report = ok(gql("mutation($i:CreateReportInput!){createReport(input:$i){ID}}",
                    {"i": {"targetType": "MESSAGE", "targetID": m1, "reason": "inappropriate"}}, users["b"]))["createReport"]["ID"]
# 停止中に受け入れを試すため、動画を先に staging へ置いておく。
staged = upload_video(users["a"])
# 停止の前に出た再生用URL。
before = ok(gql(PLAY, {"v": v1}, users["b"]))["requestVideoPlayback"]
# 停止の前に出たアップロード用URL（まだ PUT しない）。停止の後に使う。
issued = ok(gql("""query{
  presignedVideoUploadUrl{uploadUrl objectKey headers{name value}}
  presignedVideoThumbnailUploadUrl{uploadUrl objectKey headers{name value}}}""", token=users["a"]))
print("準備: テスト用ユーザー2人、動画つきの投稿、授業チャットの動画と通報、staging の動画、停止前の再生用URL")

try:
    # --- 緊急停止 ----------------------------------------------------------------
    A = "緊急停止"
    msg = denied(SET, {"s": True}, users["b"])
    check(A, "一般ユーザーは切り替えられない", msg == "forbidden", msg)
    check(A, "未ログインは切り替えられない", denied(SET, {"s": True}, None) in ("unauthorized", "HTTP 401"))
    t0 = time.time()
    check(A, "管理者が止める", ok(gql(SET, {"s": True}, adm))["adminSetVideoSuspended"]["suspended"] is True)

    # 停止中に API を直接呼ぶ。
    msg = denied("query{presignedVideoUploadUrl{objectKey}}", {}, users["a"])
    check(A, "停止中: 動画の投稿用URLは出ない（切り替えた直後から）", STOPPED in msg, f"{time.time() - t0:.1f}秒後 / {msg}")
    msg = denied("query{presignedVideoThumbnailUploadUrl{objectKey}}", {}, users["a"])
    check(A, "停止中: サムネイルの投稿用URLも出ない", STOPPED in msg, msg)
    n_before = video_count()
    msg = denied("mutation($i:CreatePostInput!){createPost(input:$i){ID}}",
                 {"i": {"content": "停止中の動画投稿", "videoInput": staged}}, users["a"])
    check(A, "停止中: 停止前に置いた動画でも投稿できない", STOPPED in msg, msg)
    msg = denied("mutation($r:ID!,$v:VideoUploadInput){sendMessage(roomID:$r,content:\"\",videoInput:$v){ID}}",
                 {"r": dm, "v": staged}, users["a"])
    check(A, "停止中: メッセージ（DM）にも動画を付けられない", STOPPED in msg, msg)
    check(A, "停止中: 拒否した投稿の動画は保存されていない", video_count() == n_before)
    # 停止の前に出たアップロード用URLは、停止の後も期限（15分）までは置き場へ PUT できる
    # （置き場は署名と期限だけで判定し、アプリに問い合わせない）。ただし受け入れで断られ、
    # 投稿にはならない。置かれたファイルは staging の規則で消える。期限で切れることは
    # infra/azure/upload_sas_azurite_test.go で確かめる。
    put(issued["presignedVideoUploadUrl"], test_video_bytes(), "video/mp4")
    put(issued["presignedVideoThumbnailUploadUrl"], test_jpeg(), "image/jpeg")
    check(A, "停止中: 停止前に出たアップロード用URLで PUT はできる（期限まで）", True)
    late = {"objectKey": issued["presignedVideoUploadUrl"]["objectKey"],
            "thumbnailObjectKey": issued["presignedVideoThumbnailUploadUrl"]["objectKey"]}
    msg = denied("mutation($i:CreatePostInput!){createPost(input:$i){ID}}",
                 {"i": {"content": "停止中の動画投稿（停止前のURLで置いた）", "videoInput": late}}, users["a"])
    check(A, "停止中: そのファイルでも投稿はできない", STOPPED in msg, msg)
    check(A, "停止中: そのファイルも動画として保存されていない", video_count() == n_before)
    msg = denied(PLAY, {"v": v1}, users["b"])
    check(A, "停止中: 他人の動画を再生できない", STOPPED in msg, msg)
    msg = denied(PLAY, {"v": v1}, users["a"])
    check(A, "停止中: 自分の動画も再生できない", STOPPED in msg, msg)
    v = ok(gql(POST_Q, {"p": p1["ID"]}, users["b"]))["getPostByID"]["video"]
    check(A, "停止中: 利用者にはサムネイルを出さない", v["thumbnailUrl"] is None, f"status={v['status']}")

    # 停止前に出た再生用URL。
    left = (time.mktime(time.strptime(before["expiresAt"][:19], "%Y-%m-%dT%H:%M:%S")) - time.mktime(time.gmtime()))
    code = fetch_status(before["url"])
    check(A, "停止前に出た再生用URLは、期限（最長5分）までは使える", code in (200, 206) and left <= 5 * 60 + 5,
          f"HTTP {code}・残り約{int(left)}秒")

    # 管理者の確認は続けられる。
    check(A, "停止中: 管理者は動画を再生できる", ok(gql(PLAY, {"v": v1}, adm))["requestVideoPlayback"]["url"] != "")
    r = ok(gql("mutation($r:ID!){adminRequestReportedVideoPlayback(reportID:$r){url}}", {"r": msg_report}, adm))
    check(A, "停止中: 管理者は通報の写しの動画を再生できる", r["adminRequestReportedVideoPlayback"]["url"] != "")
    v = ok(gql(POST_Q, {"p": p1["ID"]}, adm))["getPostByID"]["video"]
    check(A, "停止中: 管理者にはサムネイルを出す", bool(v["thumbnailUrl"]))
    lst = ok(gql("query($u:ID){adminListVideos(uploaderID:$u){total items{video{ID}}}}", {"u": ids["a"]}, adm))["adminListVideos"]
    check(A, "停止中: 画像・動画の一覧（管理画面）は使える", any(i["video"]["ID"] == v1 for i in lst["items"]))
    st = ok(gql("query{adminVideoStorageStats{settings{suspended}}}", token=adm))["adminVideoStorageStats"]
    check(A, "停止中: 管理画面の表示は「停止中」", st["settings"]["suspended"] is True)

    # 他の機能は止まらない。
    ok(gql("mutation($i:CreatePostInput!){createPost(input:$i){ID}}", {"i": {"content": "停止中の文章の投稿"}}, users["b"]))
    check(A, "停止中: 文章の投稿はできる", True)
    pi = ok(gql("mutation($i:CreatePostInput!){createPost(input:$i){ID media{ID}}}",
                {"i": {"content": "停止中の画像の投稿", "mediaInputs": [upload_image(users["b"])]}}, users["b"]))["createPost"]
    check(A, "停止中: 画像の投稿はできる", len(pi["media"]) == 1)
    ok(gql("mutation($r:ID!){sendMessage(roomID:$r,content:\"停止中のDM\"){ID}}", {"r": dm}, users["a"]))
    ok(gql("mutation($r:ID!){sendMessage(roomID:$r,content:\"停止中の授業チャット\"){ID}}", {"r": course["roomID"]}, users["a"]))
    check(A, "停止中: メッセージ（DM・授業チャット）は送れる", True)
    feed = ok(gql("query{topLevelPosts(limit:5){items{ID}}}", token=users["b"]))["topLevelPosts"]["items"]
    check(A, "停止中: 投稿の一覧は見られる", len(feed) > 0)
    post_report = ok(gql("mutation($i:CreateReportInput!){createReport(input:$i){ID}}",
                         {"i": {"targetType": "POST", "targetID": p1["ID"], "reason": "inappropriate"}}, users["b"]))["createReport"]["ID"]
    check(A, "停止中: 動画の投稿を通報できる", bool(post_report))
    ok(gql("mutation($i:LoginInput!){loginUser(input:$i){token}}", {"i": {"email": emails["b"], "password": pw}}))
    check(A, "停止中: ログインできる", True)
finally:
    gql(SET, {"s": False}, adm)   # 途中で失敗しても必ず戻す

# 再開した後。
A = "緊急停止"
st = ok(gql("query{adminVideoStorageStats{settings{suspended}}}", token=adm))["adminVideoStorageStats"]
check(A, "再開: 管理画面の表示が戻る", st["settings"]["suspended"] is False)
check(A, "再開: 再生できる", bool(ok(gql(PLAY, {"v": v1}, users["b"]))["requestVideoPlayback"]["url"]))
check(A, "再開: サムネイルが出る", bool(ok(gql(POST_Q, {"p": p1["ID"]}, users["b"]))["getPostByID"]["video"]["thumbnailUrl"]))
p2 = post_video(users["a"], "再開後の動画投稿（停止前に置いた動画）", staged)
check(A, "再開: 停止中に断った動画も、改めて投稿できる", bool(p2["video"]))
p3 = post_video(users["a"], "再開後の新しい動画投稿", upload_video(users["a"]))
check(A, "再開: 新しく動画を投稿できる", bool(p3["video"]))

# --- 通報と公開の停止 -------------------------------------------------------------
B = "通報・公開の停止"
reps = ok(gql("query{searchReports(filter:{contains:VIDEO,status:PENDING},limit:50){items{ID targetType targetID reporterKind}}}",
              token=adm))["searchReports"]["items"]
check(B, "利用者の通報が、動画を含む通報の一覧に出る", any(r["ID"] == post_report for r in reps))
adm_report = ok(gql("mutation($i:CreateReportInput!){createReport(input:$i){ID reporterKind}}",
                    {"i": {"targetType": "POST", "targetID": p3["ID"], "reason": "inappropriate",
                           "customReason": "巡回で発見"}}, adm))["createReport"]
check(B, "管理者が通報できる（記録が残る）", adm_report["reporterKind"] == "ADMINISTRATOR")

check(B, "管理者が動画を外す", ok(gql("mutation($v:ID!){adminRemoveVideo(videoID:$v)}", {"v": v1}, adm))["adminRemoveVideo"])
msg = denied(PLAY, {"v": v1}, users["b"])
check(B, "外した動画は利用者が再生できない", "動画" in msg, msg)
v = ok(gql(POST_Q, {"p": p1["ID"]}, users["b"]))["getPostByID"]["video"]
check(B, "外した動画は利用者に「外された」と出る", v is not None and v["status"] == "REMOVED", str(v and v["status"]))
v = ok(gql(POST_Q, {"p": p1["ID"]}, adm))["getPostByID"]["video"]
check(B, "管理者には元に戻せる期限が出る", bool(v["restorableUntil"]), v["restorableUntil"] or "")
check(B, "外した動画も管理者は再生できる", bool(ok(gql(PLAY, {"v": v1}, adm))["requestVideoPlayback"]["url"]))
ok(gql("mutation($r:ID!){updateReportStatus(id:$r,status:RESOLVED){status}}", {"r": post_report}, adm))
check(B, "通報を対応済みにできる", True)
check(B, "外した動画を元に戻す", ok(gql("mutation($v:ID!){adminRestoreVideo(videoID:$v)}", {"v": v1}, adm))["adminRestoreVideo"])
check(B, "元に戻した動画は再生できる", bool(ok(gql(PLAY, {"v": v1}, users["b"]))["requestVideoPlayback"]["url"]))

# 画像を外す・戻す。
imgs = ok(gql("query($u:ID){adminListImages(uploaderID:$u){items{ID place{placement postID}}}}", {"u": ids["b"]}, adm))["adminListImages"]["items"]
img = next(i for i in imgs if i["place"]["postID"] == pi["ID"])
check(B, "画像の一覧に投稿の画像が出る", img["place"]["placement"] == "POST")
check(B, "管理者が画像を外す", ok(gql("mutation($m:ID!){adminRemoveImage(mediaID:$m)}", {"m": img["ID"]}, adm))["adminRemoveImage"])
check(B, "外した画像は利用者に出ない", ok(gql(POST_Q, {"p": pi["ID"]}, users["a"]))["getPostByID"]["media"] == [])
rem = ok(gql("query($u:ID){adminListRemovedImages(uploaderID:$u){items{ID}}}", {"u": ids["b"]}, adm))["adminListRemovedImages"]["items"]
check(B, "外した画像の一覧に出る", any(i["ID"] == img["ID"] for i in rem))
check(B, "外した画像を元に戻す", ok(gql("mutation($m:ID!){adminRestoreImage(mediaID:$m)}", {"m": img["ID"]}, adm))["adminRestoreImage"])
check(B, "元に戻した画像は利用者に出る", len(ok(gql(POST_Q, {"p": pi["ID"]}, users["a"]))["getPostByID"]["media"]) == 1)

# --- 画像・動画の一覧（巡回用の画面） ------------------------------------------------
C = "画像・動画の一覧"
ok(gql("mutation($r:ID!,$v:VideoUploadInput){sendMessage(roomID:$r,content:\"\",videoInput:$v){ID}}",
       {"r": dm, "v": upload_video(users["a"])}, users["a"]))
lst = ok(gql("query($u:ID){adminListVideos(uploaderID:$u,limit:50){items{video{ID createdAt} place{placement reportTargetType reportTargetID reportCount}}}}",
             {"u": ids["a"]}, adm))["adminListVideos"]["items"]
places = [i["place"]["placement"] for i in lst]
check(C, "DM の動画は出ない（投稿と授業チャットだけ）", set(places) <= {"POST", "COURSE_CHAT", "COMMUNITY_CHAT"}, ",".join(places))
times = [i["video"]["createdAt"] for i in lst]
check(C, "新しい順に並ぶ", times == sorted(times, reverse=True))
row = next(i for i in lst if i["video"]["ID"] == v1)
check(C, "通報の対象（投稿）と件数が出る", row["place"]["reportTargetType"] == "POST"
      and row["place"]["reportTargetID"] == p1["ID"] and row["place"]["reportCount"] >= 1,
      f"{row['place']['reportTargetType']} / {row['place']['reportCount']}件")

# 画像も同じ。a が DM に1枚、授業チャットに2枚送り、授業チャットのものだけが出ることを見る
# （DM の画像が出ないのが「一覧が空だから」ではないと分かるように、出るべきものと並べる）。
MSG_IMG = "mutation($r:ID!,$m:[MediaUploadInput!]){sendMessage(roomID:$r,content:\"\",mediaInputs:$m){ID media{ID}}}"


def send_image(room):
    return ok(gql(MSG_IMG, {"r": room, "m": [upload_image(users["a"], "presignedMessageMediaUploadUrl")]},
                  users["a"]))["sendMessage"]["media"][0]["ID"]


course_old = send_image(course["roomID"])
time.sleep(1.1)   # 作成時刻（秒）が同じだと並びを確かめられない
dm_img = send_image(dm)
time.sleep(1.1)
course_new = send_image(course["roomID"])
ilst = ok(gql("query($u:ID){adminListImages(uploaderID:$u,limit:100){total items{ID createdAt place{placement}}}}",
              {"u": ids["a"]}, adm))["adminListImages"]
iids = [i["ID"] for i in ilst["items"]]
iplaces = [i["place"]["placement"] for i in ilst["items"]]
check(C, "授業チャットの画像は出る", course_old in iids and course_new in iids, ",".join(iplaces))
check(C, "DM の画像は出ない（DM の後に送った画像は出ている）", dm_img not in iids, f"一覧 {len(iids)} 件")
check(C, "件数にも DM の画像を含まない", ilst["total"] == len(iids), f"total {ilst['total']}")
itimes = [i["createdAt"] for i in ilst["items"]]
check(C, "画像も新しい順に並ぶ", itimes == sorted(itimes, reverse=True)
      and iids.index(course_new) < iids.index(course_old))

# --- 管理者用の操作は一般ユーザーには使えない ----------------------------------------
D = "権限"
for label, q, v in [
    ("adminSetVideoSuspended", SET, {"s": True}),
    ("adminListVideos", "query{adminListVideos{total}}", {}),
    ("adminListImages", "query{adminListImages{total}}", {}),
    ("adminListRemovedImages", "query{adminListRemovedImages{total}}", {}),
    ("adminRemoveImage", "mutation($m:ID!){adminRemoveImage(mediaID:$m)}", {"m": img["ID"]}),
    ("adminRestoreImage", "mutation($m:ID!){adminRestoreImage(mediaID:$m)}", {"m": img["ID"]}),
    ("adminRemoveVideo", "mutation($v:ID!){adminRemoveVideo(videoID:$v)}", {"v": v1}),
    ("adminRestoreVideo", "mutation($v:ID!){adminRestoreVideo(videoID:$v)}", {"v": v1}),
    ("searchReports", "query{searchReports{total}}", {}),
]:
    msg = denied(q, v, users["b"])
    check(D, f"一般ユーザーの {label} は拒否", msg == "forbidden", msg)
check(D, "拒否された操作で何も変わっていない", bool(ok(gql(PLAY, {"v": v1}, users["b"]))["requestVideoPlayback"]["url"])
      and len(ok(gql(POST_Q, {"p": pi["ID"]}, users["a"]))["getPostByID"]["media"]) == 1
      and ok(gql("query{adminVideoStorageStats{settings{suspended}}}", token=adm))["adminVideoStorageStats"]["settings"]["suspended"] is False)

print()
print("| 区分 | 確かめたこと | 結果 | 詳細 |")
print("|---|---|---|---|")
for r in results:
    print("| " + " | ".join(x.replace("|", "／") for x in r) + " |")
print(f"\n{len(results)} 件すべて OK")
print("ALL OK")
