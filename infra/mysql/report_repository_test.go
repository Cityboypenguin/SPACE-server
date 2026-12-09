package mysql

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/Cityboypenguin/SPACE-server/model"
	"github.com/Cityboypenguin/SPACE-server/repository"
)

// 通報時点のメッセージは DM の本文を含むので、平文で列に残らないことと、
// 暗号化したものが読み戻せることを実物の MySQL で確かめる。
func TestReportRepository_ReportedContentIsEncryptedAndRoundTrips(t *testing.T) {
	db, cleanup := throwawaySchemaDB(t, "space_report_test", []string{
		`CREATE TABLE user_reports (
			id VARCHAR(255) NOT NULL,
			target_type VARCHAR(50) NOT NULL,
			target_id VARCHAR(255) NOT NULL,
			reporter_id BIGINT NOT NULL,
			reporter_kind VARCHAR(20) NOT NULL DEFAULT 'user',
			reason VARCHAR(100) NOT NULL,
			custom_reason TEXT,
			content TEXT NULL,
			message_snapshot MEDIUMTEXT NULL,
			snapshot_has_image BOOLEAN NULL,
			snapshot_has_video BOOLEAN NULL,
			status VARCHAR(50) NOT NULL,
			created_at BIGINT NOT NULL,
			updated_at BIGINT NOT NULL,
			PRIMARY KEY (id)
		) DEFAULT CHARSET=utf8mb4`,
	})
	defer cleanup()

	t.Setenv("MESSAGE_ENCRYPTION_KEY", base64.StdEncoding.EncodeToString(make([]byte, 32)))
	repo, err := NewMySQLReportRepository(db)
	if err != nil {
		t.Fatalf("NewMySQLReportRepository: %v", err)
	}

	ctx := context.Background()
	now := time.Unix(1700000000, 0)
	authorID := int64(2)
	body := "通報時点の本文 " + strings.Repeat("長", 21000) // TEXT の上限 64KB に収まらない長さになる
	report := &model.Report{
		ID: "r1", ReporterID: 1, TargetType: model.TargetMessage, TargetID: "9",
		Reason: "SPAM", Status: model.StatusPending, CreatedAt: now, UpdatedAt: now,
		ReportedContent: &model.ReportedContent{
			ContentID: 9, RoomID: 5, RoomType: model.RoomTypeDM, AuthorID: &authorID, AuthorName: "実名",
			Content:   body,
			Media:     []model.ReportedContentMedia{{ID: 3, StorageKey: "media/a.png", ContentType: "image/png", CreatedAt: now}},
			CreatedAt: now, UpdatedAt: now,
		},
	}
	if err := repo.Save(ctx, report); err != nil {
		t.Fatalf("Save: %v", err)
	}

	var stored string
	if err := db.QueryRowContext(ctx, `SELECT message_snapshot FROM user_reports WHERE id = 'r1'`).Scan(&stored); err != nil {
		t.Fatalf("read the raw column: %v", err)
	}
	if strings.Contains(stored, "通報時点の本文") || strings.Contains(stored, "実名") {
		t.Fatal("message_snapshot must not hold plaintext")
	}

	got, err := repo.FindByID(ctx, "r1")
	if err != nil {
		t.Fatalf("FindByID: %v", err)
	}
	if got.ReportedContent == nil || got.ReportedContent.Content != body {
		t.Fatal("snapshot did not round-trip through FindByID")
	}
	if got.ReportedContent.AuthorID == nil || *got.ReportedContent.AuthorID != 2 || len(got.ReportedContent.Media) != 1 {
		t.Fatalf("snapshot = %+v", got.ReportedContent)
	}

	items, total, err := repo.Search(ctx, nil, repository.PageQuery{Limit: 10, WithTotal: true})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if total != 1 || len(items) != 1 || items[0].ReportedContent == nil {
		t.Fatalf("Search = %d items, total %d", len(items), total)
	}
	if items[0].ReporterKind != model.ReporterUser {
		t.Fatalf("a report saved without a kind must read back as a user's, got %q", items[0].ReporterKind)
	}

	// 管理者 1 の通報。利用者 1 の通報として絞り込みに混ざってはいけない。
	if err := repo.Save(ctx, &model.Report{
		ID: "admin1", ReporterID: 1, ReporterKind: model.ReporterAdministrator, TargetType: model.TargetPost, TargetID: "4",
		Reason: "SPAM", Status: model.StatusPending, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("Save admin report: %v", err)
	}
	adminReport, err := repo.FindByID(ctx, "admin1")
	if err != nil || adminReport == nil || adminReport.ReporterKind != model.ReporterAdministrator {
		t.Fatalf("admin report = %+v, err %v", adminReport, err)
	}
	userID := int64(1)
	items, total, err = repo.Search(ctx, &model.ReportSearchFilter{ReporterID: &userID}, repository.PageQuery{Limit: 10, WithTotal: true})
	if err != nil {
		t.Fatalf("Search by reporter: %v", err)
	}
	if total != 1 || len(items) != 1 || items[0].ID != "r1" {
		t.Fatalf("Search by user 1 = %d items (total %d); the administrator's report must not be included", len(items), total)
	}
}

func TestReportRepository_RepointReportedMedia(t *testing.T) {
	db, cleanup := throwawaySchemaDB(t, "space_report_media_test", []string{
		`CREATE TABLE user_reports (
			id VARCHAR(255) NOT NULL,
			target_type VARCHAR(50) NOT NULL,
			target_id VARCHAR(255) NOT NULL,
			reporter_id BIGINT NOT NULL,
			reporter_kind VARCHAR(20) NOT NULL DEFAULT 'user',
			reason VARCHAR(100) NOT NULL,
			custom_reason TEXT,
			content TEXT NULL,
			message_snapshot MEDIUMTEXT NULL,
			snapshot_has_image BOOLEAN NULL,
			snapshot_has_video BOOLEAN NULL,
			status VARCHAR(50) NOT NULL,
			created_at BIGINT NOT NULL,
			updated_at BIGINT NOT NULL,
			PRIMARY KEY (id)
		) DEFAULT CHARSET=utf8mb4`,
	})
	defer cleanup()

	t.Setenv("MESSAGE_ENCRYPTION_KEY", base64.StdEncoding.EncodeToString(make([]byte, 32)))
	repo, err := NewMySQLReportRepository(db)
	if err != nil {
		t.Fatalf("NewMySQLReportRepository: %v", err)
	}

	ctx := context.Background()
	now := time.Unix(1700000000, 0)
	save := func(id string, targetType model.ReportTargetType, targetID string, keys ...string) {
		t.Helper()
		media := []model.ReportedContentMedia{}
		for _, key := range keys {
			media = append(media, model.ReportedContentMedia{StorageKey: key, ContentType: "image/png", CreatedAt: now})
		}
		if err := repo.Save(ctx, &model.Report{
			ID: id, ReporterID: 1, TargetType: targetType, TargetID: targetID,
			Reason: "SPAM", Status: model.StatusPending, CreatedAt: now, UpdatedAt: now,
			ReportedContent: &model.ReportedContent{Media: media, CreatedAt: now, UpdatedAt: now},
		}); err != nil {
			t.Fatalf("Save %s: %v", id, err)
		}
	}
	save("same1", model.TargetQuestion, "9", "media/a.png", "media/b.png")
	save("same2", model.TargetQuestion, "9", "media/a.png")
	save("otherTarget", model.TargetAnswer, "9", "media/a.png")
	// 通報の対象が投稿やユーザーのときは写しが無い。
	if err := repo.Save(ctx, &model.Report{
		ID: "none", ReporterID: 1, TargetType: model.TargetQuestion, TargetID: "9",
		Reason: "SPAM", Status: model.StatusPending, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatalf("Save none: %v", err)
	}

	has := func(key string) bool {
		t.Helper()
		found, err := repo.HasReportedMedia(ctx, model.TargetQuestion, "9", key)
		if err != nil {
			t.Fatalf("HasReportedMedia: %v", err)
		}
		return found
	}
	if !has("media/a.png") || has("media/none.png") {
		t.Fatal("HasReportedMedia looked at the wrong snapshots")
	}

	if err := repo.RepointReportedMedia(ctx, model.TargetQuestion, "9", "media/a.png", "media/new.png"); err != nil {
		t.Fatalf("RepointReportedMedia: %v", err)
	}
	same1, err := repo.FindByID(ctx, "same1")
	if err != nil {
		t.Fatalf("FindByID same1: %v", err)
	}
	if same1.ReportedContent.Media[1].StorageKey != "media/b.png" {
		t.Errorf("only the old key should have moved: %+v", same1.ReportedContent.Media)
	}
	for id, want := range map[string]string{"same1": "media/new.png", "same2": "media/new.png", "otherTarget": "media/a.png"} {
		got, err := repo.FindByID(ctx, id)
		if err != nil {
			t.Fatalf("FindByID %s: %v", id, err)
		}
		if got.ReportedContent.Media[0].StorageKey != want {
			t.Errorf("%s: key = %s, want %s", id, got.ReportedContent.Media[0].StorageKey, want)
		}
		if !got.UpdatedAt.Equal(now) {
			t.Errorf("%s: updated_at moved", id)
		}
	}
}

// 画像・動画を含む通報での絞り込み。メッセージなどは写しの中身で、投稿は投稿の添付で見る。
// 印を持つ前の通報（NULL）は、起動時の埋め直しで写しを読んで埋まる。
func TestReportRepository_SearchByContainedMedia(t *testing.T) {
	db, cleanup := throwawaySchemaDB(t, "space_report_contains_test", []string{
		`CREATE TABLE user_reports (
			id VARCHAR(255) NOT NULL,
			target_type VARCHAR(50) NOT NULL,
			target_id VARCHAR(255) NOT NULL,
			reporter_id BIGINT NOT NULL,
			reporter_kind VARCHAR(20) NOT NULL DEFAULT 'user',
			reason VARCHAR(100) NOT NULL,
			custom_reason TEXT,
			content TEXT NULL,
			message_snapshot MEDIUMTEXT NULL,
			snapshot_has_image BOOLEAN NULL,
			snapshot_has_video BOOLEAN NULL,
			status VARCHAR(50) NOT NULL,
			created_at BIGINT NOT NULL,
			updated_at BIGINT NOT NULL,
			PRIMARY KEY (id)
		) DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`,
		`CREATE TABLE post_media (id BIGINT AUTO_INCREMENT PRIMARY KEY, post_id BIGINT NOT NULL, media_id BIGINT NOT NULL)`,
		`CREATE TABLE post_videos (post_id BIGINT PRIMARY KEY, media_id BIGINT NOT NULL)`,
		`INSERT INTO post_media (post_id, media_id) VALUES (10, 1)`,
		`INSERT INTO post_videos VALUES (11, 2)`,
	})
	defer cleanup()

	t.Setenv("MESSAGE_ENCRYPTION_KEY", base64.StdEncoding.EncodeToString(make([]byte, 32)))
	repo, err := NewMySQLReportRepository(db)
	if err != nil {
		t.Fatalf("NewMySQLReportRepository: %v", err)
	}
	ctx := context.Background()
	now := time.Unix(1700000000, 0)
	created := 0
	save := func(id string, targetType model.ReportTargetType, targetID string, content *model.ReportedContent) {
		t.Helper()
		created++
		at := now.Add(time.Duration(created) * time.Second)
		if err := repo.Save(ctx, &model.Report{
			ID: id, ReporterID: 1, TargetType: targetType, TargetID: targetID,
			Reason: "SPAM", Status: model.StatusPending, CreatedAt: at, UpdatedAt: at, ReportedContent: content,
		}); err != nil {
			t.Fatalf("Save %s: %v", id, err)
		}
	}
	image := []model.ReportedContentMedia{{ID: 3, StorageKey: "message-media/a.png", ContentType: "image/png", CreatedAt: now}}
	save("msgImage", model.TargetMessage, "1", &model.ReportedContent{Media: image, CreatedAt: now, UpdatedAt: now})
	save("msgVideo", model.TargetMessage, "2", &model.ReportedContent{Video: &model.ReportedContentVideo{}, CreatedAt: now, UpdatedAt: now})
	save("msgText", model.TargetMessage, "3", &model.ReportedContent{Content: "文字だけ", CreatedAt: now, UpdatedAt: now})
	save("postImage", model.TargetPost, "10", nil)
	save("postVideo", model.TargetPost, "11", nil)
	save("postText", model.TargetPost, "12", nil)
	save("user", model.TargetUser, "10", nil) // 投稿 10 と番号が同じでも、投稿の通報ではない
	save("oldImage", model.TargetQuestion, "4", &model.ReportedContent{Media: image, CreatedAt: now, UpdatedAt: now})
	// 印を持つ前に保存された通報にする。
	if _, err := db.ExecContext(ctx, `UPDATE user_reports SET snapshot_has_image = NULL, snapshot_has_video = NULL WHERE id = 'oldImage'`); err != nil {
		t.Fatalf("clear the flags: %v", err)
	}

	search := func(contains model.ReportContains) []string {
		t.Helper()
		items, total, err := repo.Search(ctx, &model.ReportSearchFilter{Contains: &contains}, repository.PageQuery{Limit: 20, WithTotal: true})
		if err != nil {
			t.Fatalf("Search %s: %v", contains, err)
		}
		ids := []string{}
		for _, item := range items {
			ids = append(ids, item.ID)
		}
		if total != len(ids) {
			t.Fatalf("Search %s: total %d, items %v", contains, total, ids)
		}
		return ids
	}
	if got := strings.Join(search(model.ReportContainsImage), ","); got != "postImage,msgImage" {
		t.Fatalf("image reports before the backfill = %s", got)
	}
	if got := strings.Join(search(model.ReportContainsVideo), ","); got != "postVideo,msgVideo" {
		t.Fatalf("video reports = %s", got)
	}

	filled, err := repo.(*MySQLReportRepository).BackfillSnapshotMediaFlags(ctx)
	if err != nil || filled != 1 {
		t.Fatalf("BackfillSnapshotMediaFlags = %d, %v", filled, err)
	}
	if got := strings.Join(search(model.ReportContainsImage), ","); got != "oldImage,postImage,msgImage" {
		t.Fatalf("image reports after the backfill = %s", got)
	}
	if filled, err := repo.(*MySQLReportRepository).BackfillSnapshotMediaFlags(ctx); err != nil || filled != 0 {
		t.Fatalf("a second backfill = %d, %v", filled, err)
	}

	mysqlRepo := repo.(*MySQLReportRepository)
	for _, c := range []struct {
		targetType model.ReportTargetType
		targetID   string
		want       bool
	}{{model.TargetPost, "10", true}, {model.TargetUser, "10", true}, {model.TargetCommunity, "10", false}, {model.TargetPost, "99", false}} {
		if got, err := mysqlRepo.HasReports(ctx, c.targetType, c.targetID); err != nil || got != c.want {
			t.Errorf("HasReports(%s, %s) = %v, %v", c.targetType, c.targetID, got, err)
		}
	}
}
