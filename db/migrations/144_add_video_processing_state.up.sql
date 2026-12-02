-- 受け入れた動画をサーバーで作り直す（デコードして H.264/AAC で書き直す）ための状態。
--
-- 利用者が置いたファイルは、検査を通っても映像のデータの中に別のデータを
-- 仕込める（docs/video-posts.md の「作り直し」）。作り直せば、デコードした
-- 絵と音だけから新しいファイルができるので、仕込まれたものは残らない。
--
-- processing_state:
--   pending  作り直す前。元のファイルは誰にも配らない（管理者にも）。
--   ready    作り直し済み（または、この列を足す前からあった動画）。
--   failed   やり直しても作り直せなかった。再生させない。
-- process_attempts / process_next_attempt_at / process_last_error は失敗したときのやり直しの記録。
ALTER TABLE video_assets
    ADD COLUMN processing_state        VARCHAR(20)  NOT NULL DEFAULT 'ready',
    ADD COLUMN process_attempts        INT          NOT NULL DEFAULT 0,
    ADD COLUMN process_next_attempt_at BIGINT       NULL,
    ADD COLUMN process_last_error      VARCHAR(255) NULL,
    ADD INDEX idx_video_assets_processing (processing_state, process_next_attempt_at);
