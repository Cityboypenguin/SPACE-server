-- 初期値は記録だけ（shadow）。しきい値は仮で、試作の計測の後に決め直す。
INSERT INTO moderation_policies
    (media_kind, category, mode, notify_threshold, hold_threshold, auto_threshold, min_frames, daily_notify_limit, updated_at)
VALUES
    ('VIDEO', 'sexual', 'shadow', 0.8000, 0.9500, NULL, 1, 30, UNIX_TIMESTAMP()),
    ('IMAGE', 'sexual', 'shadow', 0.8000, 0.9500, NULL, 1, 30, UNIX_TIMESTAMP());
