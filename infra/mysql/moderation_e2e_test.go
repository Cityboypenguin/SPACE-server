package mysql

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	infraffmpeg "github.com/Cityboypenguin/SPACE-server/infra/ffmpeg"
	inframoderator "github.com/Cityboypenguin/SPACE-server/infra/moderator"
	"github.com/Cityboypenguin/SPACE-server/internal/upload"
	"github.com/Cityboypenguin/SPACE-server/model"
	"github.com/Cityboypenguin/SPACE-server/usecase/moderation"
)

// 判定の通し: 本物の moderator・ffmpeg・MySQL で、投稿の画像と 720p・60 秒の動画を判定して保存する。
//
//	SPACE_TEST_MYSQL_DSN='root:pass@tcp(mysql:3306)/' \
//	SPACE_TEST_MODERATOR_URL=http://moderator:8090 SPACE_TEST_MODERATOR_TOKEN=... \
//	go test ./infra/mysql/ -run TestModerationEndToEnd -v
//
// moderator は外へ出られない内部ネットワークに置くので、このテストは同じネットワークに
// つないだコンテナーの中で走らせる（docs/content-moderation.md の「試作の計測」）。
func TestModerationEndToEnd(t *testing.T) {
	url := os.Getenv("SPACE_TEST_MODERATOR_URL")
	if url == "" {
		t.Skip("SPACE_TEST_MODERATOR_URL is not set; skipping the moderator end-to-end test")
	}
	ff, err := infraffmpeg.New(1)
	if err != nil {
		t.Skipf("ffmpeg is not usable here: %v", err)
	}

	ddl := []string{
		`CREATE TABLE media (id BIGINT PRIMARY KEY, uploader_user_id BIGINT NOT NULL, storage_key VARCHAR(255) NOT NULL,
			content_type VARCHAR(100) NOT NULL, created_at BIGINT NOT NULL)`,
		`CREATE TABLE rooms (id BIGINT PRIMARY KEY, type VARCHAR(50) NOT NULL, parent_room_id BIGINT NULL)`,
		`CREATE TABLE messages (id BIGINT PRIMARY KEY, room_id BIGINT NOT NULL, deleted_at BIGINT NULL)`,
		`CREATE TABLE message_media (message_id BIGINT NOT NULL, media_id BIGINT NOT NULL)`,
		`CREATE TABLE message_videos (message_id BIGINT PRIMARY KEY, media_id BIGINT NOT NULL)`,
		`CREATE TABLE posts (id BIGINT PRIMARY KEY, deleted_at BIGINT NULL)`,
		`CREATE TABLE post_media (post_id BIGINT NOT NULL, media_id BIGINT NOT NULL)`,
		`CREATE TABLE post_videos (post_id BIGINT PRIMARY KEY, media_id BIGINT NOT NULL)`,
		`CREATE TABLE communities (id BIGINT PRIMARY KEY, room_id BIGINT NOT NULL, avatar_media_id BIGINT NULL)`,
		`CREATE TABLE questions (id BIGINT PRIMARY KEY, room_id BIGINT NOT NULL)`,
		`CREATE TABLE question_media (question_id BIGINT NOT NULL, media_id BIGINT NOT NULL)`,
		`CREATE TABLE answers (id BIGINT PRIMARY KEY, question_id BIGINT NOT NULL)`,
		`CREATE TABLE answer_media (answer_id BIGINT NOT NULL, media_id BIGINT NOT NULL)`,
		`CREATE TABLE profiles (user_id BIGINT PRIMARY KEY, avatar_media_id BIGINT NULL)`,
		`CREATE TABLE video_assets (media_id BIGINT PRIMARY KEY, thumbnail_key VARCHAR(255) NOT NULL,
			removed_at BIGINT NULL, purged_at BIGINT NULL, processing_state VARCHAR(20) NOT NULL DEFAULT 'ready')`,
	}
	ddl = append(ddl, moderationMigrations(t)...)
	ddl = append(ddl,
		`INSERT INTO posts VALUES (1, NULL), (2, NULL)`,
		`INSERT INTO media VALUES
			(1, 1, 'media/1/photo.png', 'image/png', 1),
			(2, 1, 'videos/1/clip.mp4', 'video/mp4', 2)`,
		`INSERT INTO post_media VALUES (1, 1)`,
		`INSERT INTO post_videos VALUES (2, 2)`,
		`INSERT INTO video_assets (media_id, thumbnail_key) VALUES (2, 'video-thumbnails/1/clip.jpg')`,
	)
	db, cleanup := throwawaySchemaDB(t, "space_moderation_e2e", ddl)
	defer cleanup()

	files := map[string][]byte{
		"media/1/photo.png":           gradientPNG(t, 1600, 1200),
		"videos/1/clip.mp4":           testVideo(t, "1280x720", 60),
		"video-thumbnails/1/clip.jpg": testThumbnail(t),
	}
	scanner := moderation.NewScanner(moderation.Deps{
		Repo:       NewMySQLModerationRepository(db),
		Classifier: inframoderator.New(url, os.Getenv("SPACE_TEST_MODERATOR_TOKEN")),
		Frames:     ff,
		Read: func(_ context.Context, key string, limit int64) ([]byte, error) {
			b, ok := files[key]
			if !ok {
				return nil, fmt.Errorf("not found: %s", key)
			}
			return b[:min(int64(len(b)), limit)], nil
		},
		MaxVideoBytes: upload.VideoMaxBytes, MaxImageBytes: upload.Media.MaxBytes, MaxThumbnailBytes: upload.VideoThumbnail.MaxBytes,
	})

	start := time.Now()
	if n := scanner.Sweep(context.Background()); n != 2 {
		t.Fatalf("scanned %d, want 2", n)
	}
	t.Logf("sweep took %s", time.Since(start))

	for _, want := range []struct {
		mediaID   int64
		kind      model.ModerationMediaKind
		minFrames int
	}{{1, model.ModerationImage, 1}, {2, model.ModerationVideo, 25}} {
		var (
			status, kind, action, version    string
			mode                             sql.NullString
			scores                           []byte
			frames, tookMS, embeddings, pdqs int
		)
		err := db.QueryRow(`
			SELECT status, media_kind, action, effective_mode, model_version, scores, frame_count, took_ms,
			       (SELECT COUNT(*) FROM moderation_scan_frames f WHERE f.scan_id = s.id AND f.embedding IS NOT NULL),
			       (SELECT COUNT(*) FROM moderation_scan_frames f WHERE f.scan_id = s.id AND LENGTH(f.pdq) = 32)
			FROM moderation_scans s WHERE media_id = ?`, want.mediaID).
			Scan(&status, &kind, &action, &mode, &version, &scores, &frames, &tookMS, &embeddings, &pdqs)
		if err != nil {
			t.Fatalf("media %d: %v", want.mediaID, err)
		}
		var parsed struct {
			Scores map[string]float64 `json:"scores"`
			Detail map[string]float64 `json:"detail"`
		}
		if err := json.Unmarshal(scores, &parsed); err != nil {
			t.Fatal(err)
		}
		t.Logf("media %d (%s): %d frames in %dms, scores %v, detail %v, action %s (%s), version %s",
			want.mediaID, kind, frames, tookMS, parsed.Scores, parsed.Detail, action, mode.String, version)
		sexual, ok := parsed.Scores["sexual"]
		if status != "done" || kind != string(want.kind) || frames < want.minFrames || !ok || sexual < 0 || sexual > 1 {
			t.Fatalf("media %d: unexpected scan", want.mediaID)
		}
		// 何も当たらなければ扱いは none で、動かし方は空（NULL）。当たれば shadow のはず。
		if (action == string(model.ModerationActionNone)) == mode.Valid || (mode.Valid && mode.String != string(model.ModerationShadow)) {
			t.Fatalf("media %d: action %s with mode %v, want none/NULL or shadow", want.mediaID, action, mode)
		}
		if pdqs != frames || embeddings < 1 || embeddings > 5 {
			t.Fatalf("media %d: %d PDQs and %d embeddings for %d frames", want.mediaID, pdqs, embeddings, frames)
		}
	}

	// 同じ版では2度判定しない。
	if n := scanner.Sweep(context.Background()); n != 0 {
		t.Fatalf("scanned %d again, want 0", n)
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM moderation_scans`).Scan(&count); err != nil || count != 2 {
		t.Fatalf("scans = %d (%v), want 2", count, err)
	}
}

// gradientPNG は問題のない絵（色の段階）を作る。
func gradientPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.Set(x, y, color.RGBA{uint8(x * 255 / w), uint8(y * 255 / h), 128, 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// testVideo は ffmpeg の試験用の映像（色の帯と動く模様）で H.264 の MP4 を作る。
func testVideo(t *testing.T, size string, seconds int) []byte {
	t.Helper()
	out := filepath.Join(t.TempDir(), "clip.mp4")
	cmd := exec.Command("ffmpeg", "-hide_banner", "-loglevel", "error", "-f", "lavfi",
		"-i", fmt.Sprintf("testsrc2=size=%s:rate=30:duration=%d", size, seconds),
		"-c:v", "libx264", "-preset", "veryfast", "-pix_fmt", "yuv420p", "-movflags", "+faststart", out)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("make a test video: %v: %s", err, b)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func testThumbnail(t *testing.T) []byte {
	t.Helper()
	out := filepath.Join(t.TempDir(), "thumb.jpg")
	cmd := exec.Command("ffmpeg", "-hide_banner", "-loglevel", "error", "-f", "lavfi",
		"-i", "testsrc2=size=640x360:rate=1:duration=1", "-frames:v", "1", out)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("make a test thumbnail: %v: %s", err, b)
	}
	b, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
