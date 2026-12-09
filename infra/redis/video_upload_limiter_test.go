package redis

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

// newTestUploadLimiters は同じ Redis と同じ止めた時計を使う、動画用と画像用の制限器を返す。
func newTestUploadLimiters(t *testing.T, limit int64, window time.Duration) (video, image *UploadURLLimiter, srv *miniredis.Miniredis, advance func(time.Duration)) {
	t.Helper()
	srv = miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: srv.Addr()})
	t.Cleanup(func() { _ = client.Close() })

	// 枠の始まりちょうどに合わせる（途中から始めると、枠の切り替わりで数がずれる）。
	clock := time.Unix(1_700_000_000/3600*3600, 0)
	now := func() time.Time { return clock }
	video = NewVideoUploadLimiter(client, limit, window)
	video.now = now
	image = NewImageUploadLimiter(client, limit, window)
	image.now = now
	return video, image, srv, func(d time.Duration) { clock = clock.Add(d) }
}

func allowedCount(t *testing.T, l *UploadURLLimiter, userID int64, n int) int {
	t.Helper()
	allowed := 0
	for range n {
		ok, err := l.Allow(context.Background(), userID)
		if err != nil {
			t.Fatalf("Allow: %v", err)
		}
		if ok {
			allowed++
		}
	}
	return allowed
}

func TestUploadURLLimiter_AllowsUpToLimitThenDenies(t *testing.T) {
	video, _, _, _ := newTestUploadLimiters(t, 5, time.Hour)
	if got := allowedCount(t, video, 1, 8); got != 5 {
		t.Fatalf("allowed %d of 8, want 5", got)
	}
}

func TestUploadURLLimiter_CountsEachUserSeparately(t *testing.T) {
	video, _, _, _ := newTestUploadLimiters(t, 3, time.Hour)
	allowedCount(t, video, 1, 3)
	if got := allowedCount(t, video, 2, 3); got != 3 {
		t.Fatalf("user 2 was allowed %d of 3; user 1's uploads must not count against them", got)
	}
}

// 動画と画像は別々に数える（画像を出し切っても動画は出せる）。
func TestUploadURLLimiter_VideoAndImageAreCountedSeparately(t *testing.T) {
	video, image, _, _ := newTestUploadLimiters(t, 2, time.Hour)
	allowedCount(t, image, 1, 2)
	if ok, _ := image.Allow(context.Background(), 1); ok {
		t.Fatal("image limit was not reached")
	}
	if got := allowedCount(t, video, 1, 2); got != 2 {
		t.Fatalf("video allowed %d of 2 after the image limit was used up", got)
	}
}

func TestUploadURLLimiter_ResetsInTheNextWindow(t *testing.T) {
	video, _, _, advance := newTestUploadLimiters(t, 2, time.Hour)
	allowedCount(t, video, 1, 3)
	advance(time.Hour)
	if got := allowedCount(t, video, 1, 2); got != 2 {
		t.Fatalf("allowed %d of 2 in the next window", got)
	}
}

// 数えたキーには期限が付き、Redis に残り続けない。
func TestUploadURLLimiter_KeysExpire(t *testing.T) {
	video, _, srv, _ := newTestUploadLimiters(t, 2, time.Hour)
	allowedCount(t, video, 1, 1)
	keys := srv.Keys()
	if len(keys) != 1 {
		t.Fatalf("keys = %v, want one", keys)
	}
	if ttl := srv.TTL(keys[0]); ttl <= 0 || ttl > time.Hour {
		t.Fatalf("TTL of %s = %v, want (0, 1h]", keys[0], ttl)
	}
}
