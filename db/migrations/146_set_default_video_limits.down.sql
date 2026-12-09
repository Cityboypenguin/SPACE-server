-- 146 が入れた値のままの行だけを 0（無制限）に戻す。
UPDATE system_settings
SET `value` = '0', updated_at = UNIX_TIMESTAMP()
WHERE (`key` = 'video_daily_upload_limit_per_user' AND `value` = '10')
   OR (`key` = 'video_daily_bytes_limit_per_user' AND `value` = '250000000')
   OR (`key` = 'video_total_bytes_limit' AND `value` = '50000000000');
