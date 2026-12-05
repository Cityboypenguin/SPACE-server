-- 暴力（violence）の点数を記録する（docs/content-moderation.md）。点数は学習した分類器だけが出す
-- （MODERATION_CLASSIFIERS_DIR に violence.json が無ければ点数が無く、何も記録しない）。
-- 初期値は記録だけ（shadow）。しきい値は仮で、lab の成績と本番の記録を見て決め直す。
INSERT INTO moderation_policies
    (media_kind, category, mode, notify_threshold, hold_threshold, auto_threshold, min_frames, daily_notify_limit, updated_at)
VALUES
    ('VIDEO', 'violence', 'shadow', 0.8000, 0.9500, NULL, 1, 30, UNIX_TIMESTAMP()),
    ('IMAGE', 'violence', 'shadow', 0.8000, 0.9500, NULL, 1, 30, UNIX_TIMESTAMP());
