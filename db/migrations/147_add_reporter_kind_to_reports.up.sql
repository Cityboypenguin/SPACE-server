-- 通報した人の種類。reporter_id が users と administrators のどちらの ID かを表す。
-- 管理者も通報できるようにするため。番号が重なるので、種類なしでは区別できない。
ALTER TABLE user_reports
    ADD COLUMN reporter_kind VARCHAR(20) NOT NULL DEFAULT 'user' AFTER reporter_id;
