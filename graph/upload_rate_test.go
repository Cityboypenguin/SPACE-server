package graph

import (
	"context"
	"testing"

	"github.com/Cityboypenguin/SPACE-server/internal/auth"
	"github.com/Cityboypenguin/SPACE-server/internal/upload"
)

type countingLimiter struct {
	allow bool
	calls []int64
}

func (l *countingLimiter) Allow(_ context.Context, userID int64) (bool, error) {
	l.calls = append(l.calls, userID)
	return l.allow, nil
}

// 画像の URL は回数を数え、上限を超えたら出さない。動画本体と規約は数えない。
func TestAllowImageUploadURL(t *testing.T) {
	ctx := auth.WithClaims(context.Background(), userClaims(7))

	limited := &countingLimiter{allow: false}
	r := &queryResolver{&Resolver{ImageUploadRate: limited}}
	for _, kind := range []upload.Kind{upload.Avatar, upload.Media, upload.MessageMedia, upload.CommunityIcon, upload.ChatStamp, upload.VideoThumbnail} {
		if err := r.allowImageUploadURL(ctx, kind); err == nil {
			t.Errorf("%s: URL was issued over the limit", kind.Prefix)
		}
	}
	if len(limited.calls) != 6 || limited.calls[0] != 7 {
		t.Errorf("calls = %v", limited.calls)
	}

	counted := &countingLimiter{allow: false}
	r = &queryResolver{&Resolver{ImageUploadRate: counted}}
	for _, kind := range []upload.Kind{upload.Video, upload.TermsDocument} {
		if err := r.allowImageUploadURL(ctx, kind); err != nil {
			t.Errorf("%s: %v", kind.Prefix, err)
		}
	}
	if len(counted.calls) != 0 {
		t.Errorf("video / terms were counted: %v", counted.calls)
	}

	ok := &countingLimiter{allow: true}
	r = &queryResolver{&Resolver{ImageUploadRate: ok}}
	if err := r.allowImageUploadURL(ctx, upload.Media); err != nil {
		t.Errorf("within the limit: %v", err)
	}
}
