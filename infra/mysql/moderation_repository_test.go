package mysql

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Cityboypenguin/SPACE-server/model"
)

// moderationMigrations は判定の表を作るマイグレーション（実物を流して、SQL が通ることも確かめる）。
func moderationMigrations(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, name := range []string{
		"150_create_moderation_scans.up.sql",
		"151_create_moderation_scan_frames.up.sql",
		"152_create_moderation_policies.up.sql",
		"153_insert_default_moderation_policies.up.sql",
	} {
		b, err := os.ReadFile(filepath.Join("..", "..", "db", "migrations", name))
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, string(b))
	}
	return out
}

// 判定を待っているものに DM（スレッドを含む）・削除済みの投稿やメッセージ・作り直し前や
// 外された動画が混ざらないこと、判定済み・やり直し待ちのものが外れることを実物の MySQL で確かめる。
func TestModerationRepository_Candidates(t *testing.T) {
	ddl := []string{
		`CREATE TABLE media (id BIGINT PRIMARY KEY, uploader_user_id BIGINT NOT NULL, storage_key VARCHAR(255) NOT NULL,
			content_type VARCHAR(100) NOT NULL, created_at BIGINT NOT NULL, width INT NULL, height INT NULL)`,
		`CREATE TABLE rooms (id BIGINT PRIMARY KEY, name VARCHAR(255) NOT NULL, type VARCHAR(50) NOT NULL, parent_room_id BIGINT NULL)`,
		`CREATE TABLE messages (id BIGINT PRIMARY KEY, room_id BIGINT NOT NULL, deleted_at BIGINT NULL)`,
		`CREATE TABLE message_media (id BIGINT AUTO_INCREMENT PRIMARY KEY, message_id BIGINT NOT NULL, media_id BIGINT NOT NULL)`,
		`CREATE TABLE message_videos (message_id BIGINT PRIMARY KEY, media_id BIGINT NOT NULL)`,
		`CREATE TABLE posts (id BIGINT PRIMARY KEY, deleted_at BIGINT NULL)`,
		`CREATE TABLE post_media (id BIGINT AUTO_INCREMENT PRIMARY KEY, post_id BIGINT NOT NULL, media_id BIGINT NOT NULL)`,
		`CREATE TABLE post_videos (post_id BIGINT PRIMARY KEY, media_id BIGINT NOT NULL)`,
		`CREATE TABLE communities (id BIGINT PRIMARY KEY, room_id BIGINT NOT NULL, name VARCHAR(255) NOT NULL, avatar_media_id BIGINT NULL)`,
		`CREATE TABLE questions (id BIGINT PRIMARY KEY, room_id BIGINT NOT NULL)`,
		`CREATE TABLE question_media (id BIGINT AUTO_INCREMENT PRIMARY KEY, question_id BIGINT NOT NULL, media_id BIGINT NOT NULL)`,
		`CREATE TABLE answers (id BIGINT PRIMARY KEY, question_id BIGINT NOT NULL)`,
		`CREATE TABLE answer_media (id BIGINT AUTO_INCREMENT PRIMARY KEY, answer_id BIGINT NOT NULL, media_id BIGINT NOT NULL)`,
		`CREATE TABLE profiles (user_id BIGINT PRIMARY KEY, avatar_media_id BIGINT NULL)`,
		`CREATE TABLE video_assets (media_id BIGINT PRIMARY KEY, thumbnail_key VARCHAR(255) NOT NULL,
			removed_at BIGINT NULL, purged_at BIGINT NULL, processing_state VARCHAR(20) NOT NULL DEFAULT 'ready')`,
	}
	ddl = append(ddl, moderationMigrations(t)...)
	ddl = append(ddl,
		`INSERT INTO rooms VALUES (10, '数学', 'course', NULL), (11, '数学のスレッド', 'course', 10),
			(20, 'コミュ部屋', 'community', NULL), (30, 'dm', 'dm', NULL), (31, 'DMのスレッド', 'dm', 30)`,
		`INSERT INTO communities VALUES (200, 20, '写真部', 113)`,
		`INSERT INTO posts VALUES (1, NULL), (2, 99)`,
		`INSERT INTO messages VALUES (1, 10, NULL), (2, 11, NULL), (3, 20, NULL), (4, 20, 5), (5, 30, NULL), (6, 31, NULL)`,
		`INSERT INTO questions VALUES (1, 10)`,
		`INSERT INTO answers VALUES (1, 1)`,
		`INSERT INTO profiles VALUES (2, 112)`,
		`INSERT INTO media (id, uploader_user_id, storage_key, content_type, created_at) VALUES
			(101, 1, 'media/1/post.png', 'image/png', 101),
			(102, 2, 'media/2/deleted-post.png', 'image/png', 102),
			(103, 1, 'message-media/1/course.png', 'image/png', 103),
			(104, 1, 'message-media/1/course-thread.png', 'image/png', 104),
			(105, 2, 'message-media/2/community.png', 'image/png', 105),
			(106, 2, 'message-media/2/community-deleted.png', 'image/png', 106),
			(107, 1, 'message-media/1/dm.png', 'image/png', 107),
			(108, 1, 'message-media/1/dm-thread.png', 'image/png', 108),
			(109, 1, 'media/1/question.png', 'image/png', 109),
			(110, 2, 'media/2/answer.png', 'image/png', 110),
			(111, 1, 'avatars/1/unused.png', 'image/png', 111),
			(112, 2, 'avatars/2/now.png', 'image/png', 112),
			(113, 1, 'community-icons/1/icon.png', 'image/png', 113),
			(120, 1, 'videos/1/post.mp4', 'video/mp4', 120),
			(121, 2, 'videos/2/community.mp4', 'video/mp4', 121),
			(122, 1, 'videos/1/dm.mp4', 'video/mp4', 122),
			(123, 1, 'videos/1/pending.mp4', 'video/mp4', 123),
			(124, 2, 'videos/2/removed.mp4', 'video/mp4', 124),
			(125, 2, 'videos/2/course-thread.mp4', 'video/mp4', 125),
			(126, 1, 'media/1/drawing.svg', 'image/svg+xml', 126)`,
		`INSERT INTO post_media (post_id, media_id) VALUES (1, 101), (2, 102), (1, 126)`,
		`INSERT INTO message_media (message_id, media_id) VALUES (1, 103), (2, 104), (3, 105), (4, 106), (5, 107), (6, 108)`,
		`INSERT INTO question_media (question_id, media_id) VALUES (1, 109)`,
		`INSERT INTO answer_media (answer_id, media_id) VALUES (1, 110)`,
		`INSERT INTO post_videos VALUES (1, 120)`,
		`INSERT INTO message_videos VALUES (3, 121), (5, 122), (1, 123), (6, 124), (2, 125)`,
		`INSERT INTO video_assets (media_id, thumbnail_key, removed_at, processing_state) VALUES
			(120, 'video-thumbnails/1/a.jpg', NULL, 'ready'), (121, 'video-thumbnails/2/b.jpg', NULL, 'ready'),
			(122, 'video-thumbnails/1/c.jpg', NULL, 'ready'), (123, 'video-thumbnails/1/d.jpg', NULL, 'pending'),
			(124, 'video-thumbnails/2/e.jpg', 50, 'ready'), (125, 'video-thumbnails/2/f.jpg', NULL, 'ready')`,
	)
	db, cleanup := throwawaySchemaDB(t, "space_moderation_test", ddl)
	defer cleanup()
	repo := NewMySQLModerationRepository(db)
	ctx := context.Background()
	now := time.Unix(1_000_000, 0)

	ids := func(kind model.ModerationMediaKind, version string) []int64 {
		t.Helper()
		cs, err := repo.ListModerationCandidates(ctx, kind, version, now, 3, 100)
		if err != nil {
			t.Fatal(err)
		}
		var out []int64
		for _, c := range cs {
			out = append(out, c.MediaID)
		}
		return out
	}
	assertIDs := func(got, want []int64) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("got %v, want %v", got, want)
		}
		for i := range got {
			if got[i] != want[i] {
				t.Fatalf("got %v, want %v", got, want)
			}
		}
	}

	// 画像: DM・DM のスレッド・削除済みの投稿とメッセージ・どこにも付いていない画像・
	// 判定できない形式（SVG）を除いて新しい順。
	assertIDs(ids(model.ModerationImage, "v1"), []int64{113, 112, 110, 109, 105, 104, 103, 101})
	// 動画: DM・作り直し前・外されたものを除く。サムネイルのキーも返す。
	videos, err := repo.ListModerationCandidates(ctx, model.ModerationVideo, "v1", now, 3, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(videos) != 3 || videos[0].MediaID != 125 || videos[0].Placement != model.MediaPlacementCourseChat ||
		videos[0].ThumbnailKey != "video-thumbnails/2/f.jpg" || videos[2].MediaID != 120 {
		t.Fatalf("videos = %+v", videos)
	}

	// 判定済みは外れ、別の版では再び候補になる。
	policies, err := repo.ListModerationPolicies(ctx)
	if err != nil || len(policies) != 2 || policies[0].Mode != model.ModerationShadow {
		t.Fatalf("policies = %+v, %v", policies, err)
	}
	frames := []model.ModerationFrame{
		{FrameNo: 1, Scores: map[string]float64{"sexual": 0.91}, Detail: map[string]float64{"falconsai_nsfw": 0.91},
			PDQ: make([]byte, 32), PDQQuality: 90, Embedding: make([]byte, 1024)},
		{FrameNo: 2, Scores: map[string]float64{"sexual": 0.1}, PDQ: make([]byte, 32), PDQQuality: 80},
	}
	thresholds := model.NotifyThresholds(model.ModerationImage, policies)
	summary := model.SummarizeModeration(frames, thresholds)
	scan := model.ModerationScan{
		Candidate:    model.ModerationCandidate{MediaID: 113, Kind: model.ModerationImage, Placement: model.MediaPlacementCommunityIcon, TargetID: 200},
		ModelVersion: "v1", Summary: summary, FrameCount: 2,
		Outcome: model.DecideModeration(model.ModerationImage, policies, summary), Took: 1500 * time.Millisecond,
	}
	if err := repo.SaveModerationScan(ctx, scan, frames, now); err != nil {
		t.Fatal(err)
	}
	assertIDs(ids(model.ModerationImage, "v1"), []int64{112, 110, 109, 105, 104, 103, 101})
	assertIDs(ids(model.ModerationImage, "v2"), []int64{113, 112, 110, 109, 105, 104, 103, 101})

	var (
		action, mode string
		frameCount   int
	)
	if err := db.QueryRow(`SELECT action, effective_mode, (SELECT COUNT(*) FROM moderation_scan_frames f WHERE f.scan_id = s.id)
		FROM moderation_scans s WHERE media_id = 113`).Scan(&action, &mode, &frameCount); err != nil {
		t.Fatal(err)
	}
	if action != "notify" || mode != "shadow" || frameCount != 2 {
		t.Fatalf("saved action=%s mode=%s frames=%d", action, mode, frameCount)
	}

	// 失敗: やり直しの時刻までは外れ、時刻が来たら戻る。回数が上限に届いたら戻らない。
	c := model.ModerationCandidate{MediaID: 101, Kind: model.ModerationImage, Placement: model.MediaPlacementPost, TargetID: 1}
	if err := repo.RecordModerationFailure(ctx, c, "v1", "moderator: 500", now, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	assertIDs(ids(model.ModerationImage, "v1"), []int64{112, 110, 109, 105, 104, 103})
	if err := repo.RecordModerationFailure(ctx, c, "v1", "moderator: 500", now, now.Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	got, err := repo.ListModerationCandidates(ctx, model.ModerationImage, "v1", now, 3, 100)
	if err != nil {
		t.Fatal(err)
	}
	if last := got[len(got)-1]; last.MediaID != 101 || last.Attempts != 2 {
		t.Fatalf("retry candidate = %+v, want media 101 with 2 attempts", last)
	}
	if err := repo.RecordModerationFailure(ctx, c, "v1", "moderator: 500", now, now.Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	assertIDs(ids(model.ModerationImage, "v1"), []int64{112, 110, 109, 105, 104, 103})

	// 失敗の後に判定できたら done になり、回数は残る。
	scan.Candidate = c
	if err := repo.SaveModerationScan(ctx, scan, frames[:1], now); err != nil {
		t.Fatal(err)
	}
	var (
		status   string
		attempts int
	)
	if err := db.QueryRow(`SELECT status, attempts FROM moderation_scans WHERE media_id = 101`).Scan(&status, &attempts); err != nil {
		t.Fatal(err)
	}
	if status != "done" || attempts != 3 {
		t.Fatalf("status=%s attempts=%d, want done 3", status, attempts)
	}
	// 判定の後に失敗を記録しても done は崩れない。
	if err := repo.RecordModerationFailure(ctx, c, "v1", "late", now, now); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT status FROM moderation_scans WHERE media_id = 101`).Scan(&status); err != nil || status != "done" {
		t.Fatalf("status=%s err=%v, want done", status, err)
	}

	// 管理画面の様子: 判定できた 113・101、回数を使い切った 103（2回だけの 104 は数えない）。
	c103 := model.ModerationCandidate{MediaID: 103, Kind: model.ModerationImage, Placement: model.MediaPlacementCourseChat, TargetID: 1}
	c104 := model.ModerationCandidate{MediaID: 104, Kind: model.ModerationImage, Placement: model.MediaPlacementCourseChat, TargetID: 2}
	for range 3 {
		if err := repo.RecordModerationFailure(ctx, c103, "v1", "bad", now, now); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if err := repo.RecordModerationFailure(ctx, c104, "v1", "bad", now, now); err != nil {
			t.Fatal(err)
		}
	}
	activity, err := repo.ModerationActivity(ctx, now.Add(-time.Hour), 3)
	if err != nil {
		t.Fatal(err)
	}
	img := activity[model.ModerationImage]
	if img.Scanned != 2 || img.GaveUp != 1 || !img.LastScannedAt.Equal(now) {
		t.Fatalf("image activity = %+v", img)
	}
	if _, ok := activity[model.ModerationVideo]; ok {
		t.Fatalf("no video was scanned: %+v", activity)
	}
	activity, err = repo.ModerationActivity(ctx, now.Add(time.Second), 3)
	if err != nil || activity[model.ModerationImage].Scanned != 0 || !activity[model.ModerationImage].LastScannedAt.Equal(now) {
		t.Fatalf("activity after now = %+v, %v", activity, err)
	}
}

// スイッチのマイグレーションが通り、初めは止まっていて、切り替えられること。
func TestModerationSwitchesMigration(t *testing.T) {
	var ddl []string
	for _, name := range []string{"028_create_system_settings.up.sql", "154_insert_moderation_switches.up.sql"} {
		b, err := os.ReadFile(filepath.Join("..", "..", "db", "migrations", name))
		if err != nil {
			t.Fatal(err)
		}
		ddl = append(ddl, string(b))
	}
	db, cleanup := throwawaySchemaDB(t, "space_moderation_switch_test", ddl)
	defer cleanup()
	settings := NewMySQLSystemSettingRepository(db)
	ctx := context.Background()
	for _, key := range []string{"moderation_video_enabled", "moderation_image_enabled"} {
		on, err := settings.GetBool(ctx, key)
		if err != nil || on {
			t.Fatalf("%s = %v, %v; want off at first", key, on, err)
		}
	}
	if err := settings.Update(ctx, "moderation_image_enabled", "true", 1); err != nil {
		t.Fatal(err)
	}
	if on, err := settings.GetBool(ctx, "moderation_image_enabled"); err != nil || !on {
		t.Fatalf("image = %v, %v; want on", on, err)
	}
}
