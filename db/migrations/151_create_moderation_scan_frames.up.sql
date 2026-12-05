-- 判定したコマ（画像は1枚、GIF は最大10コマ、動画はサムネイル＋最大40コマ）ごとの点数と特徴量。
--
-- frame_no は 0 がサムネイル（動画のとき）、1 から順にコマ。
-- pdq は PDQ（256 ビット）、pdq_quality は 0〜100（低いものは照合に使わない）。
-- embedding は CLIP の特徴量（float16 × 512 = 1024 バイト）。学習用。動画は点数の高い順に
-- 5コマぶんだけ入れ、ほかは NULL。元の画像・コマは保存しない。
CREATE TABLE moderation_scan_frames (
    scan_id     BIGINT         NOT NULL,
    frame_no    INT            NOT NULL,
    scores      JSON           NOT NULL,
    pdq         BINARY(32)     NOT NULL,
    pdq_quality TINYINT        NOT NULL,
    embedding   VARBINARY(1024) NULL,
    PRIMARY KEY (scan_id, frame_no),
    CONSTRAINT fk_moderation_scan_frames_scan FOREIGN KEY (scan_id) REFERENCES moderation_scans(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
