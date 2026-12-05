-- 判定の点数をどう扱うか（動画・画像 × カテゴリ）。管理画面で変える（段階 1.5）。
--
-- mode: off（判定しない）/ shadow（記録だけ）/ review（管理者に回す）/ auto（自動で処分）
-- 点数が notify_threshold 以上で通知、hold_threshold 以上で保留、auto のとき auto_threshold
-- 以上で自動の処分。動画は notify_threshold 以上のコマが min_frames 以上のときだけ扱う。
-- daily_notify_limit は1日（JST）に管理者へ回す件数の上限（保留は数えない）。
CREATE TABLE moderation_policies (
    media_kind         VARCHAR(10)  NOT NULL,
    category           VARCHAR(32)  NOT NULL,
    mode               VARCHAR(16)  NOT NULL,
    notify_threshold   DECIMAL(5,4) NOT NULL,
    hold_threshold     DECIMAL(5,4) NOT NULL,
    auto_threshold     DECIMAL(5,4) NULL,
    min_frames         INT          NOT NULL DEFAULT 1,
    daily_notify_limit INT          NOT NULL,
    updated_at         BIGINT       NOT NULL,
    PRIMARY KEY (media_kind, category)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
