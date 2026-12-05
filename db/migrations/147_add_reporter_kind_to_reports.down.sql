-- 管理者の通報は 148 の戻しで取り除いてある。
ALTER TABLE user_reports DROP COLUMN reporter_kind;
