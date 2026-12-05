-- AI による判定を、動画・画像ごとに止める・動かすスイッチ（docs/content-moderation.md）。
-- 'true' で動かす。管理画面（画像・動画 → AI による判定）で切り替える。
-- 初めは止めておく。MODERATOR_URL を入れて判定サービスを置いてから、管理者が動かす。
-- 見回りは判定のたびに読み直すので、止めると判定中の1件が終わったところで止まる。
INSERT INTO system_settings (`key`, `value`, `updated_at`) VALUES
    ('moderation_video_enabled', 'false', UNIX_TIMESTAMP()),
    ('moderation_image_enabled', 'false', UNIX_TIMESTAMP());
