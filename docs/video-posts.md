# 動画の投稿

投稿・返信・メッセージ（DM・コミュニティ・授業内チャット）に動画を1本付けられる。
質問・回答には付けられない。大学の Azure Blob Storage の容量・通信量と、1 vCPU の API
サーバーの負荷を抑えることを優先した作りになっている。

## 仕様

| 項目 | 値 | どこで守るか |
|---|---|---|
| 容器・映像・音声 | MP4・H.264・AAC（音声なしも可） | 端末で変換、サーバーで中身を検査 |
| 解像度 | 横 1280×720 / 縦 720×1280 以内（拡大しない） | 同上 |
| 長さ | 60秒以内（サーバーは音声の先頭の無音ぶん 0.1 秒の幅を持つ） | 同上 |
| フレームレート | 30fps 以内（30 を超えるときだけ 30 にする） | 同上 |
| 容量 | 圧縮後 25,000,000 バイト以内 | 端末で再圧縮（最大3回）、サーバーで実物を測る |
| 圧縮前の容量 | 300MB 以内、元の解像度は 4K（4096×2160）以内 | 端末 |
| 1件に付けられる数 | 動画1本。画像・スタンプとは同時に付けない | サーバー |
| 編集 | 動画を外すことだけできる（後から足せない） | サーバー |
| 保存期間 | 60 日（`system_settings.video_retention_days`、管理画面で変更可） | アプリと Azure の2段 |

## 流れ

```
端末  選ぶ → 事前チェック → Worker で圧縮（WebCodecs / Mediabunny）→ サムネイル → プレビュー
      投稿 → presignedVideoUploadUrl / presignedVideoThumbnailUploadUrl
           → staging/videos/… と staging/video-thumbnails/… へ PUT（XHR で進み具合を表示・中止可）
           → createPost / sendMessage（videoInput）
API   上限の確認 → AcceptVideo（実物を測る → 全体を読んで InspectMP4Full → 最終キーへコピー）
      → サムネイルを受け入れ（既存の画像の検査）→ DB に保存（失敗したら両方のファイルを消す）
      → 動画は「処理中」（processing_state = pending）で保存される
裏    保存が確定したら作り直しの列へ → ffmpeg でデコードして H.264/AAC で書き直す
      → 書き直したものも InspectMP4Full に通す → 新しいキーへ置く → DB を差し替える → 元のファイルを消す
再生  再生ボタン → requestVideoPlayback（作り直し済みのときだけ）→ 期限付きの読み取り SAS → <video src>
期限  読み出しのたびに「登録時刻 + 現在の保存期間」で判定 → 日次の処理（04:00 JST）で実体を削除
```

## 受け入れ（internal/upload）

既存の受け入れ（`docs/user-content-serving.md`）にそのまま乗せてある。署名付きURLが
書けるのは `staging/` だけで、受け入れのたびに引き直した最終キーへサーバー内でコピーする
（検査後の差し替えを防ぐ）。動画で足したのは次のもの。

- **`InspectMP4`**（`internal/upload/mp4.go`）。先頭 1MB に収まる moov を自前で読み、
  コンテナー・コーデック・長さ・解像度・fps・表の整合（全サンプルが mdat の範囲内か）を
  確かめる。拡張子・Content-Type・クライアントの申告は判断に使わない。
- **映像・音声以外のデータを運ばせない**。ファイル全体から「どれかのサンプルが指している
  バイト」を引いた残り（ftyp・moov・free・mdat の隙間）が 256KiB を超えるものは断る。
  1秒の動画に ZIP などを抱き合わせて、動画の置き場を任意のファイルの配布に使わせないため。
  正しく書き出した60秒の動画でも残りは 20KB 弱（テスト用の動画で実測）なので、正規の投稿は落ちない。
- **サンプルの中身も確かめる**（`internal/upload/mp4_samples.go`）。受け入れではファイル全体
  （25MB まで）を読み、映像の各サンプルを H.264 の NAL に分けて次のものを断る。
  - 何を入れてもよい入れ物: 未定義・拡張用の NAL 型、4KB を超える SEI（合計 64KB まで）、
    0xFF 以外を含む filler data
  - そのまま貼り込んだデータ: NAL の中に 00 00 00〜00 00 02 の並びがあるもの（エンコーダーは
    必ず 03 を挟むので正しい映像には現れない。ZIP や画像を貼るとほぼ確実に現れる）
  - 映像のふりをしただけのもの: スライスの先頭（開始マクロブロック・スライスの種類・PPS）が
    映像の大きさや設定と噛み合わないもの、最初のフレームが IDR でないもの
  - 音声で運ぶもの: AAC の1フレームが規格の上限（1チャンネル 768 バイト）を超えるもの、
    3チャンネル以上、ビットレートが 384kbps を超えるもの（端末の書き出しは 128kbps）
- **ここでの限界**: スライスの先頭を正しく書き、中身を 00 00 0x が出ないよう加工して埋め込んだ
  データは、受け入れの検査では見分けられない。これは次の「作り直し」で消す。
- サムネイルが本当にその動画の1コマかは確かめない。

moov を先頭に置くこと（faststart）を必須にしている。端末の圧縮は必ずそう書き出すので、
正しく作られた投稿は落ちない。末尾にあるもの・断片化したものは断る。

## 作り直し（usecase/video/process.go・infra/ffmpeg）

受け入れの検査を通った動画を、サーバーで一度デコードして H.264/AAC で書き直す。書き直した
ファイルはデコードした絵と音だけから作られるので、元のファイルの映像・音声のデータの中に
何を仕込んでいても残らない（テスト: `TestTranscode_RemovesDataHiddenInSamples`）。
メタデータ（撮影場所・書き出しの道具の名前など）も捨てる。

- **裏で行う**。60秒・720p で十数秒〜数十秒かかり、要求の打ち切り（30秒）に収まらないことが
  あるため。投稿・メッセージはすぐ保存し、動画は `PROCESSING`（処理中）として返す。処理中は
  サムネイルだけ見せ、再生ボタンを押した時点で済んでいれば再生、まだなら「準備しています」と出す
  （状態を見に行く問い合わせは繰り返さない）。
- **作り直す前のファイルは誰にも配らない**（管理者にも。`model.Video.Playable`）。
  作り直せなかった動画（`FAILED`）も再生させない。
- **順番に1本ずつ**（`VIDEO_TRANSCODE_WORKERS`、既定 1）。保存の直後に列へ積み、1分ごとの見回りで
  積み損ね・再起動で途中になったもの・やり直しの時刻が来たものを拾う。サーバーの停止で打ち切った
  ものは失敗として数えない。
- **失敗**は記録して2分×回数の後にやり直し、3回失敗したら `FAILED` にする。元のファイルは
  日次の削除が期限の決まりで消す。
- **差し替えの順**: 新しいキー（`internal/upload.ReencodedVideoKeyFor`）へ置く → DB を
  「元のキーのまま・処理中のまま・実体を消していない」ときだけ書き換える → 元のファイルを消す。
  書き換えられなかった（その間に外された・退会した）ら、作ったファイルの方を消す。
- **画質**: crf 20・veryfast。ビットレートの上限は元のファイルの平均ビットレート（400kbps〜3Mbps）に
  するので、書き直しで大きくならない。合成した映像で測ると、普通の映像では見た目の差は
  分からない程度（VMAF 98.8 → 97.6）、細かい模様が動き続ける映像では差が出る（74.2 → 67.9）。
- **時間とメモリ**: 60秒・720p の作り直しは、Docker で CPU を絞って測ると、CPU 1つで約110秒、
  2つで約50秒かかった。メモリは 200MB 弱。CPU が1つの VM では、作り直しの間 CPU を使い切る
  （優先度を下げてあるので API の応答が先に回る）。
- **ffmpeg を絞る**。利用者のファイルを読むので、それ自体が攻撃の入口になりうる。
  - 受け入れの検査を通ったファイルだけを渡す。形式を MP4、デコーダーを H.264・AAC に固定し、
    読み先をファイルだけにする（`-protocol_whitelist file`、MP4 の外部参照も辿らない）。
  - 一時ディレクトリの中で、環境変数を空にして動かす。時間（5分）・メモリ（2GiB）・CPU 時間・
    書けるファイルの大きさ（40MB）に上限を付ける（`prlimit`。Docker のイメージに入れてある）。
    優先度を下げ（nice 10）、API の応答を先にする。
  - 書き出したファイルも `InspectMP4Full` に通す。
- 本番では ffmpeg が無い・libx264 で書き出せないと起動しない（気付かないまま全部の動画が
  処理中で止まるのを防ぐ）。開発環境ではログに残して起動し、動画は処理中のままになる。
- 通報の写しは通報した時点のキーを持つので、管理者の再生では media の行の今のキーを引き直す。
  退会で media の行が消えた動画は、残した記録のキーを使う（退会の時点で作り直す前だった動画は、
  元のファイルがそのまま残る）。

## 置き場と配信

- 動画とサムネイルは専用のコンテナー **`space-videos`**（`VIDEO_CONTAINER`）に入れる。
  **匿名読み取りを許さない。** 公開のコンテナーに入れると、保存期間が過ぎた後も URL を
  知っている人は実体が消えるまで見られる。
- 表示は期限付きの読み取り SAS だけで配る。再生用は「5分」と「保存期間の期限」の早い方、
  サムネイルは1時間の窓で丸めた期限（同じく保存期間の期限を越えない）。期限が過ぎたら、
  実体がまだ残っていても新しい URL は出ず、出した URL も期限で切れる。
- Range リクエスト（シーク）は Blob がもともと対応している。`Content-Disposition: attachment`
  は付いたままで、`<video>` の再生には影響しない。
- 動画は `Post.media` には入れず `Post.video` / `Message.video` として返す。動画を知らない
  古いクライアントに渡さない（`<img>` で描こうとしない）ため。

## 保存期間

- 値は `system_settings` にだけ持つ（マイグレーション 133 が 90 を入れ、136 が 60 に変える）。コードには書かない。
  行が欠けていたら動画の投稿・再生・削除をすべて止める（既定値で消していかない）。
- 期限は列に持たず、`media.created_at`（動画の登録＝投稿成立）と現在の設定から毎回計算する。
  保存期間を変えると、まだ消していない既存の動画にもそのまま効く。
- 管理画面（`/admin/videos`）で変えるときは、先に影響（すぐ見えなくなる本数と容量、
  7日以内に期限が来る本数）を表示し、確認した本数と変更時の本数が違えば変更しない。
- 期限が来たらすぐ再生できなくなり、**猶予**（`video_purge_grace_days`、初期値 3 日）の後に
  日次の処理が実体を消す。猶予は、保存期間を誤って短くしたときに戻せるようにするため。
  1回に消す本数は `video_purge_batch_size`（初期値 200）で抑える。
- 消せなかった動画は `video_assets.purge_*` に記録し、1時間後にやり直す。
- 投稿者が外した動画、管理者が外した動画、削除された投稿・メッセージの動画も、猶予の後に消す。
- **未対応・確認中の通報が付いている投稿・メッセージの動画は消さない**（通報への対応が終わるまで）。

### 通報と動画

- メッセージの通報の写し（`ReportedContent`）には、動画のキーと実測値を入れる（`ReportedContent.video`）。
  画像と違ってファイルは写し取らない（大きく、保存期間の決まりもあるため）。
- 管理者は通報の詳細から再生できる（`adminRequestReportedVideoPlayback(reportID)`）。
  チャット詳細（コミュニティ・授業・DM の管理画面）にも動画を出し、そこから外せる。
- **退会**: 退会で media の行は消えるが、未対応・確認中の通報が付いたメッセージの動画は
  ファイルを消さずに `reported_video_retentions` に記録し、通報の詳細から再生できるようにする。
- **対応が終わったら**（解決・却下）:
  - 退会で残した動画は、次の日次の処理（04:00 JST）で消す。
  - それ以外は通常の決まりに戻る（期限・外した・投稿の削除から猶予の後に消える）。
    例えば対応として投稿を消せば、猶予（初期値3日）の後に消える。
- 投稿の通報には写しが無い（既存の設計）ので、投稿者が退会すると投稿の動画は他の添付と同じく消える。

### 期限後の表示

本文・コメント・いいね・投稿者・日時はそのまま残り、動画の位置に
「動画の保存期間（60日間）が終了しました。」と出す（日数は設定に従う）。通信の失敗は
「動画を読み込めませんでした」と再試行のボタンで、期限切れとは別に出す。
作り直しの途中はサムネイルに「準備中」を添え、作り直せなかった動画は
「この動画は処理できなかったため再生できません。」と出す。

## Azure Blob Storage の設定（2026-11-20 適用済み）

以下を実環境に適用した。適用後、アプリのコードで「staging への PUT → 受け入れ（検査）→
署名付きURLで Range の読み取り（206）→ 匿名の読み取りは拒否」を確かめ、確認用のファイルは消した。

1. コンテナー `space-videos` を作った（匿名アクセスなし）。

   ```sh
   az storage container create --account-name 20261024project202609su \
     --name space-videos --public-access off --auth-mode login
   ```

   本番 VM のマネージド ID はストレージアカウント単位で「ストレージ BLOB データ共同作成者」を
   持っているので、このコンテナーにも追加の割り当ては要らない（確認済み）。
   CORS はアカウント単位で、既存の PUT の設定（`Content-Type`・`x-ms-blob-type`）がそのまま効く。

2. ライフサイクル管理の規則を足した（既存の `delete-old-db-backups` は残してある）。

   ```json
   { "rules": [
     { "name": "video-staging-cleanup", "enabled": true, "type": "Lifecycle",
       "definition": {
         "filters": { "blobTypes": ["blockBlob"], "prefixMatch": ["space-videos/staging/"] },
         "actions": { "baseBlob": { "delete": { "daysAfterCreationGreaterThan": 1 } } } } },
     { "name": "video-backstop", "enabled": true, "type": "Lifecycle",
       "definition": {
         "filters": { "blobTypes": ["blockBlob"],
                      "prefixMatch": ["space-videos/videos/", "space-videos/video-thumbnails/"] },
         "actions": {
           "baseBlob": { "delete": { "daysAfterCreationGreaterThan": 120 } },
           "snapshot": { "delete": { "daysAfterCreationGreaterThan": 1 } } } } }
   ] }
   ```

   - 1つめは、アップロードしたまま投稿されなかった動画（staging）を1日で消す。
   - `version` の削除は入れていない（バージョニングが無効のため。有効にするなら足す）。
   - 2つめは**安全網**。アプリの日次の処理が止まっていても、作られてから 120 日で消える。
     保存期間を変えられるので、アプリより先に消さないよう「保存期間の上限より長く」してある。
     アプリには同じ日数を `VIDEO_LIFECYCLE_BACKSTOP_DAYS` で渡し、管理画面で設定できる
     保存期間は「この日数 − 猶予 − 7日」まで（初期値なら 110 日）に制限する。
   - 対象はコンテナー名を含むプレフィックスだけなので、画像・アバター・DM の添付には効かない。
   - 2026-12-04 に、画像の staging（`space-avatars/staging/`・`space-message-media/staging/`）を
     作成から1日で消す `image-staging-cleanup` も足した。投稿されなかった画像が残り続けていたため。
   - Azure のライフサイクル管理は1日1回程度で、時刻は厳密ではない。期限後の再生はアプリ側で
     止めているので、ここが遅れても見えることはない。

3. 論理削除・バージョニング

   - Blob の論理削除は **14 日間**（2026-11-20 に 30 日から変更）。アカウント単位の設定で、
     コンテナーごとには変えられない。アプリが消した動画も 14 日間は論理削除の状態で残り
     （利用者からは見えない。復元できるのはストレージの権限を持つ人だけ）、容量に数えられる。
     保存期間 60 日 + 猶予 3 日 + 14 日で、最長およそ 77 日ぶんの容量を使う。
     画像・DM の添付・DB バックアップの論理削除も同じく 14 日になっている。
   - Azure の「完全削除」（`deletetype=permanent`）は論理削除されたスナップショット・バージョンにしか
     使えず、通常の Blob を論理削除を飛ばして消す手段は無い。短くするには、論理削除の日数を
     アカウントごと縮めるか、動画だけ論理削除の無い別のストレージアカウントに置くかになる
     （2026-11-20 にアカウントごと 14 日へ縮めた）。
   - バージョニングは無効、コンテナーの論理削除は 30 日のまま（2026-11-20 確認）。確認のコマンド:

     ```sh
     az storage account blob-service-properties show \
       --account-name 20261024project202609su \
       --query "{softDelete:deleteRetentionPolicy, versioning:isVersioningEnabled, containerSoftDelete:containerDeleteRetentionPolicy}"
     ```

## 量の把握

管理画面の「動画」に、保存中の本数と容量、今日・今月の投稿数とアップロード容量、
検査で断った件数、自動削除の件数と失敗、日ごとの集計を出す（`video_daily_stats`）。

ダウンロード量は「再生用 URL を出した回数 × 動画の大きさ」の**上限の目安**しか出せない
（途中で止めた・シークした・キャッシュから出た分を区別できない）。実際の転送量は
Azure Monitor のストレージアカウントの「Egress」で見る（コンテナー単位では出ない）。

上限（1人1日の本数・容量、全体の容量）は `system_settings` にある。初期値は
1人1日 10 本・250MB、全体 50GB（マイグレーション 146。0＝無制限のままだった行だけに入れる）。
値は利用状況と予算を見て管理画面で変える。上限の確かめは受け入れ時と、投稿・メッセージの保存の
トランザクションの中（利用者の行、全体の上限があれば設定の行をロックしてから数え直す）の
2回行う。同時に送って1日の上限をすり抜けることはできない。

別に、署名付きURLの発行は動画本体が1人1時間20回まで、画像（サムネイル・添付・アバター・
アイコン・スタンプ）が1人1時間120回まで（Redis）。Azure の署名付きURLでは大きさを縛れない
ので、URL の数が staging に置ける量の上限になる。

### 使用量の見張り（scripts/storage_watch.sh）

Azure Monitor のアラートはこのプロジェクトの権限では作れないので、VM の cron で見張る
（1時間ごと、`deploy/azure/cron.d-space-storage-watch`）。次のどれかがしきい値を超えると、
死活監視と同じ宛先（`ALERT_EMAIL`）へメールが出る。問題の組み合わせが変わったときだけ送る。

| 見るもの | どこから | しきい値（`.env` で上書き） |
|---|---|---|
| staging に置かれた量（`space-videos`・`space-avatars`・`space-message-media`） | Blob の一覧（VM のマネージド ID、読み取りのみ） | `STORAGE_WATCH_STAGING_BYTES` 2GB |
| 今日（JST）の動画アップロード量 | `video_daily_stats` | `STORAGE_WATCH_DAILY_UPLOAD_BYTES` 2GB |
| 保存中の動画の量 | `video_assets`・`reported_video_retentions` | 全体の上限の 80%。上限が 0 なら `STORAGE_WATCH_STORED_BYTES` 40GB |

- staging は DB に載らない（受け入れで断ったもの・投稿されなかったもの）ので、Blob を直接数える。
  staging は Azure の規則で1日で消える。動画は `video-staging-cleanup`、画像
  （`space-avatars`・`space-message-media`）は `image-staging-cleanup`（2026-12-04 に追加）。
- 数えられなかったこと（トークンが取れない・DB に届かない）も通知する。
- 送信は `space-healthcheck.sh --send` を使う（SMTP の扱いを1か所にまとめる）。
- 試すときは `space-storage-watch.sh --dry-run`（送らない・状態を書かない）。

VM への設置（本番への書き込みなので承認を得てから）:

```sh
sudo install -m 755 scripts/healthcheck.sh /usr/local/bin/space-healthcheck.sh
sudo install -m 755 scripts/storage_watch.sh /usr/local/bin/space-storage-watch.sh
sudo install -m 644 deploy/azure/cron.d-space-storage-watch /etc/cron.d/space-storage-watch
sudo install -m 644 deploy/azure/logrotate.d-space-storage-watch /etc/logrotate.d/space-storage-watch
sudo /usr/local/bin/space-storage-watch.sh --dry-run
```

再生用URLを出すたびに、監査ログ（`event=video_playback_issued`）に利用者・動画・投稿か
メッセージか・IP・URL の期限を残す。URL が外へ流されたときに、取った人を絞り込むため。

## 緊急停止（動画だけを止める）

重大な問題が起きたときに、サーバー全体（メンテナンスモード）を止めずに、動画の投稿と再生だけを
止めるスイッチ。`system_settings.video_suspended`（マイグレーション 145。初期値 `false`）。

| | 停止中 |
|---|---|
| 止まる | 署名付きURLの発行・動画の受け入れ（投稿）、利用者への再生URL、利用者へのサムネイル |
| 止まらない | 画像・本文など他の機能、管理者の再生（通報の確認）、作り直し・削除・期限の処理 |

- 切り替えは管理画面の `/admin/videos` の先頭の「動画の投稿・再生」から行う（API は
  `adminSetVideoSuspended`。管理者だけ）。このAPIで切り替えると**その場で**効く。DB を直接書き換えた
  ときは最大30秒（設定を読み直す間隔）。すでに出した再生URLは最長5分、サムネイルのURLは最長1時間は使える。
- 管理画面が開けないときの予備として、下の SQL でも切り替えられる（行が無いと API は失敗する。145 が必要）。
- 行が無い・壊れているときは「止めない」（他の設定は、欠けると止まる）。止めるのは `true` と書いたときだけ。
- 本番での実行は、内容を示して承認を得てから（読み取り以外の操作）。

```sql
-- 止める
UPDATE system_settings SET `value` = 'true',  updated_at = UNIX_TIMESTAMP() WHERE `key` = 'video_suspended';
-- 戻す
UPDATE system_settings SET `value` = 'false', updated_at = UNIX_TIMESTAMP() WHERE `key` = 'video_suspended';
```

特定の動画だけなら、管理画面の `/admin/videos` や、チャット詳細から外す（`adminRemoveVideo`）。

## 環境変数

| 名前 | 既定 | 意味 |
|---|---|---|
| `VIDEO_CONTAINER` | `space-videos` | 動画とサムネイルのコンテナー（MinIO ではバケット） |
| `VIDEO_LIFECYCLE_BACKSTOP_DAYS` | 未設定＝0（`compose.azure.yaml` は 120） | Azure の安全網の日数。Azure の規則と同じ値にする |
| `VIDEO_TRANSCODE_WORKERS` | 1 | 同時に作り直す本数。4コア以上なら 2 にしてよい |
| `VIDEO_TRANSCODE_THREADS` | 2 | 1本の作り直しに使うスレッド数 |

## マイグレーション

| 番号 | 内容 |
|---|---|
| 130 | `video_assets`（実測値・外した記録・削除のやり直し） |
| 131 | `post_videos`（投稿 1 : 動画 1） |
| 132 | `message_videos`（メッセージ 1 : 動画 1） |
| 133 | `system_settings` に動画の設定の初期値 |
| 134 | `video_daily_stats`（日ごとの集計） |
| 135 | `reported_video_retentions`（退会のあと通報のために残した動画） |
| 136 | 保存期間を 90 日から 60 日へ（90 のままの行だけ） |
| 144 | `video_assets` に作り直しの状態（`processing_state` など）。既存の行は `ready` |
| 145 | `system_settings` に緊急停止 `video_suspended`（初期値 `false`） |
| 146 | 動画の上限の初期値（1人1日 10 本・250MB、全体 50GB。0 のままの行だけ） |

145 は設定の行を1つ足すだけ。146 は 0 のままの上限の行だけを書き換える。
130〜135 は表と行の追加だけ。136 は 133 が入れた設定の行（値が 90 のとき）だけを書き換える。
144 は列の追加だけで、既にある動画は作り直さずに再生できるまま（`ready`）。新しく保存する動画は
アプリが `pending` を明示して入れる。戻すときは down を 144 から順に。

## 未対応・今後

- 投稿の通報には写しが無いので、通報中の投稿でも投稿者が退会すると動画は消える（画像と同じ）。
- Azure の安全網（120 日）は通報中でも消す。作られてから 120 日を超えて対応が続く通報では、
  動画が先に消える。
- HLS・複数画質の配信はしない（単一の MP4）。
