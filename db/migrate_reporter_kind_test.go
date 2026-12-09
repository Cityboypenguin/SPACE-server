package db

import "testing"

// 147 は既存の通報を利用者の通報として残す。戻すときは、種類の列が無いと別の利用者の
// 通報に見えてしまう管理者の通報だけを 148 の down で消し、利用者の通報は残す。
func TestReporterKindMigrations(t *testing.T) {
	db := throwawayDB(t)
	m := newMigrator(t, db)
	if err := m.Migrate(146); err != nil {
		t.Fatalf("migrate to 146: %v", err)
	}
	mustExec(t, db, `INSERT INTO user_reports (id, target_type, target_id, reporter_id, reason, status, created_at, updated_at)
		VALUES ('before', 'POST', '4', 1, 'SPAM', 'PENDING', 0, 0)`)

	if err := m.Migrate(148); err != nil {
		t.Fatalf("migrate to 148: %v", err)
	}
	var kind string
	if err := db.QueryRow(`SELECT reporter_kind FROM user_reports WHERE id = 'before'`).Scan(&kind); err != nil {
		t.Fatalf("read kind: %v", err)
	}
	if kind != "user" {
		t.Fatalf("an existing report must become a user's, got %q", kind)
	}
	mustExec(t, db, `INSERT INTO user_reports (id, target_type, target_id, reporter_id, reporter_kind, reason, status, created_at, updated_at)
		VALUES ('byAdmin', 'POST', '4', 1, 'administrator', 'SPAM', 'PENDING', 0, 0)`)

	if err := m.Migrate(146); err != nil {
		t.Fatalf("migrate down to 146: %v", err)
	}
	var ids []string
	rows, err := db.Query(`SELECT id FROM user_reports ORDER BY id`)
	if err != nil {
		t.Fatalf("list reports: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if len(ids) != 1 || ids[0] != "before" {
		t.Fatalf("reports after rollback = %v, want only the user's report", ids)
	}
}
