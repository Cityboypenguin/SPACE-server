package redis

import (
	"context"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

// UploadURLLimiter は署名付きアップロードURLを1人が出せる回数を、時間枠ごとに数えて抑える。
//
// 受け入れは中身の検査（動画は全体の読み込みと解析、画像は全体の読み込みと整形）を
// 伴うので、URL を短時間に大量に取られると、それだけ置き場とサーバーに負担がかかる。
// また Azure の署名付きURLでは大きさを縛れないので、URL の数がそのまま「置ける量」の
// 上限になる。1日の本数の上限（system_settings）とは別の、取りすぎを止めるための制限。
type UploadURLLimiter struct {
	client *redis.Client
	name   string
	limit  int64
	window time.Duration
	now    func() time.Time // テストで時計を止めるため
}

// NewVideoUploadLimiter は動画本体の URL の制限。
func NewVideoUploadLimiter(client *redis.Client, limit int64, window time.Duration) *UploadURLLimiter {
	return &UploadURLLimiter{client: client, name: "video_upload_url", limit: limit, window: window, now: time.Now}
}

// NewImageUploadLimiter は画像（アバター・添付・アイコン・スタンプ・動画のサムネイル）の URL の制限。
func NewImageUploadLimiter(client *redis.Client, limit int64, window time.Duration) *UploadURLLimiter {
	return &UploadURLLimiter{client: client, name: "image_upload_url", limit: limit, window: window, now: time.Now}
}

// Allow は今回の発行を数え、枠内の上限を超えていなければ true を返す。
func (l *UploadURLLimiter) Allow(ctx context.Context, userID int64) (bool, error) {
	bucket := l.now().Unix() / int64(l.window/time.Second)
	key := fmt.Sprintf("%s:%d:%d", l.name, userID, bucket)
	pipe := l.client.TxPipeline()
	incr := pipe.Incr(ctx, key)
	pipe.Expire(ctx, key, l.window)
	if _, err := pipe.Exec(ctx); err != nil {
		return false, err
	}
	return incr.Val() <= l.limit, nil
}
