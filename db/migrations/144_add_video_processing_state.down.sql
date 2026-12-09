ALTER TABLE video_assets
    DROP INDEX idx_video_assets_processing,
    DROP COLUMN processing_state,
    DROP COLUMN process_attempts,
    DROP COLUMN process_next_attempt_at,
    DROP COLUMN process_last_error;
