package mysql

import (
	"context"
	"testing"

	"github.com/Cityboypenguin/SPACE-server/model"
	"github.com/Cityboypenguin/SPACE-server/repository"
)

// 検閲用の一覧に DM（スレッドを含む）の添付が混ざらないこと、場所ごとに正しく分かれることを
// 実物の MySQL で確かめる。
func TestMediaCatalogRepository_ListsEverythingButDMs(t *testing.T) {
	db, cleanup := throwawaySchemaDB(t, "space_media_catalog_test", []string{
		`CREATE TABLE user_accounts (user_id BIGINT PRIMARY KEY, name VARCHAR(255) NOT NULL, account_id VARCHAR(255) NOT NULL)`,
		`CREATE TABLE media (id BIGINT PRIMARY KEY, uploader_user_id BIGINT NOT NULL, storage_key VARCHAR(255) NOT NULL,
			content_type VARCHAR(100) NOT NULL, created_at BIGINT NOT NULL, width INT NULL, height INT NULL)`,
		`CREATE TABLE rooms (id BIGINT PRIMARY KEY, name VARCHAR(255) NOT NULL, type VARCHAR(50) NOT NULL, parent_room_id BIGINT NULL)`,
		`CREATE TABLE messages (id BIGINT PRIMARY KEY, room_id BIGINT NOT NULL, deleted_at BIGINT NULL)`,
		`CREATE TABLE message_media (id BIGINT AUTO_INCREMENT PRIMARY KEY, message_id BIGINT NOT NULL, media_id BIGINT NOT NULL, position INT NOT NULL DEFAULT 0)`,
		`CREATE TABLE message_videos (message_id BIGINT PRIMARY KEY, media_id BIGINT NOT NULL)`,
		`CREATE TABLE posts (id BIGINT PRIMARY KEY, deleted_at BIGINT NULL)`,
		`CREATE TABLE post_media (id BIGINT AUTO_INCREMENT PRIMARY KEY, post_id BIGINT NOT NULL, media_id BIGINT NOT NULL, position INT NOT NULL DEFAULT 0)`,
		`CREATE TABLE post_videos (post_id BIGINT PRIMARY KEY, media_id BIGINT NOT NULL)`,
		`CREATE TABLE communities (id BIGINT PRIMARY KEY, room_id BIGINT NOT NULL, name VARCHAR(255) NOT NULL, avatar_media_id BIGINT NULL)`,
		`CREATE TABLE courses (id BIGINT PRIMARY KEY, room_id BIGINT NOT NULL)`,
		`CREATE TABLE questions (id BIGINT PRIMARY KEY, room_id BIGINT NOT NULL)`,
		`CREATE TABLE question_media (id BIGINT AUTO_INCREMENT PRIMARY KEY, question_id BIGINT NOT NULL, media_id BIGINT NOT NULL, position INT NOT NULL DEFAULT 0)`,
		`CREATE TABLE answers (id BIGINT PRIMARY KEY, question_id BIGINT NOT NULL)`,
		`CREATE TABLE answer_media (id BIGINT AUTO_INCREMENT PRIMARY KEY, answer_id BIGINT NOT NULL, media_id BIGINT NOT NULL, position INT NOT NULL DEFAULT 0)`,
		`CREATE TABLE profiles (user_id BIGINT PRIMARY KEY, avatar_media_id BIGINT NULL)`,
		`CREATE TABLE video_assets (media_id BIGINT PRIMARY KEY, thumbnail_key VARCHAR(255) NOT NULL, size_bytes BIGINT NOT NULL,
			duration_ms INT NOT NULL, fps_milli INT NOT NULL, has_audio BOOLEAN NOT NULL, removed_at BIGINT NULL,
			removed_reason VARCHAR(20) NULL, purged_at BIGINT NULL, processing_state VARCHAR(20) NOT NULL DEFAULT 'ready')`,

		`CREATE TABLE user_reports (id VARCHAR(255) PRIMARY KEY, target_type VARCHAR(50) NOT NULL, target_id VARCHAR(255) NOT NULL)`,
		// 投稿1へ2件、メッセージ1（授業）へ1件、利用者2へ1件。メッセージと同じ番号の投稿の通報は投稿にだけ数える。
		`INSERT INTO user_reports VALUES ('r1', 'POST', '1'), ('r2', 'POST', '1'), ('r3', 'MESSAGE', '1'), ('r4', 'USER', '2'), ('r5', 'POST', '3')`,
		`INSERT INTO user_accounts VALUES (1, '一郎', 'ichiro'), (2, '二郎', 'jiro')`,
		`INSERT INTO rooms VALUES (10, '数学', 'course', NULL), (11, '数学のスレッド', 'course', 10),
			(20, 'コミュ部屋', 'community', NULL), (21, 'コミュのスレッド', 'community', 20),
			(30, 'dm', 'dm', NULL), (31, 'DMのスレッド', 'dm', 30)`,
		`INSERT INTO courses VALUES (100, 10)`,
		`INSERT INTO communities VALUES (200, 20, '写真部', 113)`,
		`INSERT INTO posts VALUES (1, NULL), (2, 99)`,
		`INSERT INTO messages VALUES (1, 10, NULL), (2, 11, NULL), (3, 20, 5), (4, 21, NULL), (5, 30, NULL), (6, 31, NULL)`,
		`INSERT INTO questions VALUES (1, 10)`,
		`INSERT INTO answers VALUES (1, 1)`,
		`INSERT INTO profiles VALUES (2, 112)`,
		// 101..113 は画像、120..124 は動画。作った順（created_at）は id と同じ。
		`INSERT INTO media (id, uploader_user_id, storage_key, content_type, created_at) VALUES
			(101, 1, 'media/1/post.png', 'image/png', 101),
			(102, 2, 'media/2/deleted-post.png', 'image/png', 102),
			(103, 1, 'message-media/1/course.png', 'image/png', 103),
			(104, 1, 'message-media/1/course-thread.png', 'image/png', 104),
			(105, 2, 'message-media/2/community.png', 'image/png', 105),
			(106, 2, 'message-media/2/community-thread.png', 'image/png', 106),
			(107, 1, 'message-media/1/dm.png', 'image/png', 107),
			(108, 1, 'message-media/1/dm-thread.png', 'image/png', 108),
			(109, 1, 'media/1/question.png', 'image/png', 109),
			(110, 2, 'media/2/answer.png', 'image/png', 110),
			(111, 1, 'avatars/1/old.png', 'image/png', 111),
			(112, 2, 'avatars/2/now.png', 'image/png', 112),
			(113, 1, 'community-icons/1/icon.png', 'image/png', 113),
			(120, 1, 'videos/1/post.mp4', 'video/mp4', 120),
			(121, 2, 'videos/2/community.mp4', 'video/mp4', 121),
			(122, 1, 'videos/1/dm.mp4', 'video/mp4', 122),
			(123, 1, 'videos/1/purged.mp4', 'video/mp4', 123),
			(124, 2, 'videos/2/course-thread.mp4', 'video/mp4', 124)`,
		`INSERT INTO post_media (post_id, media_id) VALUES (1, 101), (2, 102)`,
		`INSERT INTO message_media (message_id, media_id) VALUES (1, 103), (2, 104), (3, 105), (4, 106), (5, 107), (6, 108)`,
		`INSERT INTO question_media (question_id, media_id) VALUES (1, 109)`,
		`INSERT INTO answer_media (answer_id, media_id) VALUES (1, 110)`,
		`INSERT INTO post_videos VALUES (1, 120)`,
		`INSERT INTO message_videos VALUES (4, 121), (5, 122), (1, 123), (2, 124)`,
		`INSERT INTO video_assets (media_id, thumbnail_key, size_bytes, duration_ms, fps_milli, has_audio, purged_at) VALUES
			(120, 't0', 1, 1000, 30000, TRUE, NULL), (121, 't1', 1, 1000, 30000, TRUE, NULL),
			(122, 't2', 1, 1000, 30000, TRUE, NULL), (123, 't3', 1, 1000, 30000, TRUE, 5),
			(124, 't4', 1, 1000, 30000, TRUE, NULL)`,
	})
	defer cleanup()

	repo := NewMySQLMediaCatalogRepository(db)
	ctx := context.Background()
	page := func(items []*model.CatalogMedia) map[int64]*model.CatalogMedia {
		out := map[int64]*model.CatalogMedia{}
		for _, item := range items {
			out[item.Media.ID] = item
		}
		return out
	}
	ids := func(items []*model.CatalogMedia) []int64 {
		out := []int64{}
		for _, item := range items {
			out = append(out, item.Media.ID)
		}
		return out
	}

	images, total, err := repo.ListImages(ctx, repository.MediaCatalogFilter{}, 50, 0)
	if err != nil {
		t.Fatalf("ListImages: %v", err)
	}
	// DM の 107・108 と、どこにも付いていない古いアイコン 111 は出ない。新しい順。
	want := []int64{113, 112, 110, 109, 106, 105, 104, 103, 102, 101}
	if got := ids(images); total != len(want) || !equalIDs(got, want) {
		t.Fatalf("images = %v (total %d), want %v", got, total, want)
	}
	byID := page(images)
	checks := []struct {
		id        int64
		placement model.MediaPlacement
		name      string
		deleted   bool
	}{
		{101, model.MediaPlacementPost, "", false},
		{102, model.MediaPlacementPost, "", true},
		{103, model.MediaPlacementCourseChat, "数学", false},
		{104, model.MediaPlacementCourseChat, "数学", false},
		{105, model.MediaPlacementCommunityChat, "写真部", true},
		{106, model.MediaPlacementCommunityChat, "写真部", false},
		{109, model.MediaPlacementQuestion, "数学", false},
		{110, model.MediaPlacementAnswer, "数学", false},
		{112, model.MediaPlacementProfileAvatar, "", false},
		{113, model.MediaPlacementCommunityIcon, "写真部", false},
	}
	for _, c := range checks {
		item := byID[c.id]
		if item.Placement != c.placement || item.PlaceName != c.name || item.TargetDeleted != c.deleted {
			t.Errorf("%d: placement %s name %q deleted %v", c.id, item.Placement, item.PlaceName, item.TargetDeleted)
		}
	}
	if c := byID[104].CourseID; c == nil || *c != 100 {
		t.Errorf("a course thread's image must link to the course, got %v", c)
	}
	if c := byID[106].CommunityID; c == nil || *c != 200 {
		t.Errorf("a community thread's image must link to the community, got %v", c)
	}
	counts := map[int64]int{101: 2, 103: 1, 112: 1, 102: 0, 105: 0, 113: 0}
	for id, n := range counts {
		if byID[id].ReportCount != n {
			t.Errorf("%d: report count %d, want %d", id, byID[id].ReportCount, n)
		}
	}
	if byID[103].Placement.ReportTarget() != model.TargetMessage || byID[112].Placement.ReportTarget() != model.TargetUser ||
		byID[113].Placement.ReportTarget() != model.TargetCommunity || byID[110].Placement.ReportTarget() != model.TargetAnswer {
		t.Error("report targets are wrong")
	}
	if byID[112].TargetID != 2 || byID[101].Uploader.Name != "一郎" {
		t.Errorf("target or uploader is wrong: %+v / %+v", byID[112], byID[101].Uploader)
	}

	chat := model.MediaPlacementCourseChat
	images, total, err = repo.ListImages(ctx, repository.MediaCatalogFilter{Placement: &chat}, 1, 1)
	if err != nil || total != 2 || !equalIDs(ids(images), []int64{103}) {
		t.Fatalf("course chat page 2 = %v (total %d), err %v", ids(images), total, err)
	}
	uploader := int64(2)
	images, _, err = repo.ListImages(ctx, repository.MediaCatalogFilter{UploaderID: &uploader}, 50, 0)
	if err != nil || !equalIDs(ids(images), []int64{112, 110, 106, 105, 102}) {
		t.Fatalf("uploader 2's images = %v, err %v", ids(images), err)
	}

	videos, total, err := repo.ListVideos(ctx, repository.MediaCatalogFilter{}, 50, 0)
	if err != nil {
		t.Fatalf("ListVideos: %v", err)
	}
	// DM の 122 と、ファイルを消し終えた 123 は出ない。
	if got := ids(videos); total != 3 || !equalIDs(got, []int64{124, 121, 120}) {
		t.Fatalf("videos = %v (total %d)", got, total)
	}
	for _, v := range videos {
		if v.Video == nil || v.Video.MediaID != v.Media.ID || v.Video.ThumbnailKey == "" {
			t.Fatalf("video %d was not loaded: %+v", v.Media.ID, v.Video)
		}
	}
	question := model.MediaPlacementQuestion
	videos, total, err = repo.ListVideos(ctx, repository.MediaCatalogFilter{Placement: &question}, 50, 0)
	if err != nil || total != 0 || len(videos) != 0 {
		t.Fatalf("no video is attached to a question: %v (total %d), err %v", ids(videos), total, err)
	}
}

// equalIDs は並びまで同じか。
func equalIDs(got, want []int64) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}
