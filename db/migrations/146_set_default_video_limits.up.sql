-- 動画の上限の初期値を入れる（133 は 0＝無制限で入れていた）。
-- 署名付きURLでは大きさを縛れないため、利用者ごと・全体の量をアプリの上限で抑える。
-- 0 のままの行だけを変える（管理画面で既に決めた値は上書きしない）。値は管理画面で変えられる。
--
--   1人1日の投稿本数   10 本
--   1人1日の投稿容量   250MB（上限 25MB の動画で 10 本ぶん）
--   動画全体の保存容量 50GB（保存期間 60 日で、平均 10MB なら約 5,000 本）
UPDATE system_settings
SET `value` = CASE `key`
        WHEN 'video_daily_upload_limit_per_user' THEN '10'
        WHEN 'video_daily_bytes_limit_per_user' THEN '250000000'
        WHEN 'video_total_bytes_limit' THEN '50000000000'
    END,
    updated_at = UNIX_TIMESTAMP()
WHERE `key` IN ('video_daily_upload_limit_per_user', 'video_daily_bytes_limit_per_user', 'video_total_bytes_limit')
  AND `value` = '0';
