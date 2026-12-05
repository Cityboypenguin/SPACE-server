-- 種類の列が無くなると、管理者の通報は reporter_id が利用者の ID に見え、
-- 別の利用者が通報したことになってしまう。列を消す（147 の down）前に取り除く。
DELETE FROM user_reports WHERE reporter_kind = 'administrator';
