package db

import (
	"database/sql"
	"testing"
)

// 146 は 0（無制限）のままの上限にだけ初期値を入れ、管理画面で決めた値は上書きしない。
// down は 146 が入れた値のままの行だけを 0 に戻す。
func TestDefaultVideoLimitsMigration(t *testing.T) {
	db := throwawayDB(t)
	m := newMigrator(t, db)
	if err := m.Migrate(145); err != nil {
		t.Fatalf("migrate to 145: %v", err)
	}
	// 1人1日の本数だけ、先に運用で決めてあった想定。
	mustExec(t, db, "UPDATE system_settings SET `value` = '3' WHERE `key` = 'video_daily_upload_limit_per_user'")

	if err := m.Migrate(146); err != nil {
		t.Fatalf("migrate to 146: %v", err)
	}
	want := map[string]string{
		"video_daily_upload_limit_per_user": "3",
		"video_daily_bytes_limit_per_user":  "250000000",
		"video_total_bytes_limit":           "50000000000",
	}
	assertSettings(t, db, want)

	if err := m.Migrate(145); err != nil {
		t.Fatalf("migrate down to 145: %v", err)
	}
	assertSettings(t, db, map[string]string{
		"video_daily_upload_limit_per_user": "3",
		"video_daily_bytes_limit_per_user":  "0",
		"video_total_bytes_limit":           "0",
	})
}

func assertSettings(t *testing.T, db *sql.DB, want map[string]string) {
	t.Helper()
	for key, v := range want {
		var got string
		if err := db.QueryRow("SELECT `value` FROM system_settings WHERE `key` = ?", key).Scan(&got); err != nil {
			t.Fatalf("read %s: %v", key, err)
		}
		if got != v {
			t.Errorf("%s = %q, want %q", key, got, v)
		}
	}
}
