-- AI による判定（docs/content-moderation.md）。画像・動画1件をモデルの版ごとに1行。
--
-- モデルの版（moderator の model_version）を変えたら、同じ media を判定し直して行を足す。
-- status:
--   done    判定できた。scores は全コマの最大値（{"sexual":0.93,"detail":{...}}）。
--   failed  判定できなかった。attempts が上限に届くまで next_attempt_at の後にやり直す。
-- action は、その時点のポリシーで決まった扱い（none/notify/hold/auto_remove）。
-- effective_mode が shadow のときは記録するだけで、何も起こさない（試作の計測用）。
-- media の行が消えたら（退会・管理者が画像を外した）判定も消える。
CREATE TABLE moderation_scans (
    id              BIGINT       NOT NULL AUTO_INCREMENT,
    media_id        BIGINT       NOT NULL,
    media_kind      VARCHAR(10)  NOT NULL,
    placement       VARCHAR(32)  NOT NULL,
    target_id       BIGINT       NOT NULL,
    model_version   VARCHAR(64)  NOT NULL,
    status          VARCHAR(16)  NOT NULL,
    attempts        INT          NOT NULL DEFAULT 0,
    next_attempt_at BIGINT       NULL,
    last_error      VARCHAR(255) NULL,
    scores          JSON         NULL,
    frames_over     JSON         NULL,
    top_frame       JSON         NULL,
    frame_count     INT          NOT NULL DEFAULT 0,
    action          VARCHAR(16)  NULL,
    action_category VARCHAR(32)  NULL,
    effective_mode  VARCHAR(16)  NULL,
    took_ms         INT          NULL,
    created_at      BIGINT       NOT NULL,
    updated_at      BIGINT       NOT NULL,
    PRIMARY KEY (id),
    UNIQUE KEY uq_moderation_scans_media_version (media_id, model_version),
    INDEX idx_moderation_scans_status (status, next_attempt_at),
    INDEX idx_moderation_scans_action (media_kind, action, created_at),
    CONSTRAINT fk_moderation_scans_media FOREIGN KEY (media_id) REFERENCES media(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
