-- 通報の写しに画像・動画が含まれるか。写しは暗号化して保存しているので、一覧を画像・動画で
-- 絞り込むために平文の印を持つ。NULL はまだ調べていない（この列より前の通報。起動時に埋める）。
ALTER TABLE user_reports
    ADD COLUMN snapshot_has_image BOOLEAN NULL AFTER message_snapshot,
    ADD COLUMN snapshot_has_video BOOLEAN NULL AFTER snapshot_has_image;
