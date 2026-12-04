-- 動画の投稿と再生だけを止める緊急スイッチ（'true' で停止）。サーバー全体は止めない。
-- 切り替えは system_settings の更新だけ。反映は最大30秒（設定の読み直し間隔）。
-- 手順は docs/video-posts.md の「緊急停止」。
INSERT INTO system_settings (`key`, `value`, `updated_at`) VALUES ('video_suspended', 'false', UNIX_TIMESTAMP());
