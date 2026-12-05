package repository

import (
	"context"
	"time"

	"github.com/Cityboypenguin/SPACE-server/model"
)

// ModerationRepository は AI による判定の記録（docs/content-moderation.md）。
type ModerationRepository interface {
	// ListModerationPolicies は全部のポリシーを返す。
	ListModerationPolicies(ctx context.Context) ([]model.ModerationPolicy, error)
	// ListModerationCandidates は、版 modelVersion でまだ判定していない種類 kind の画像・動画を
	// 新しい順に最大 limit 件返す。DM と、削除済みの投稿・メッセージに付いたものは返さない。
	// 動画は作り直し済み（ready）で、外されていない・実体を消していないものだけ。
	// 失敗したものは、回数が maxAttempts に届くまで、やり直しの時刻が now を過ぎたら返す。
	ListModerationCandidates(ctx context.Context, kind model.ModerationMediaKind, modelVersion string, now time.Time, maxAttempts, limit int) ([]model.ModerationCandidate, error)
	// SaveModerationScan は判定の結果を保存する（同じ media・版の失敗の記録があれば上書きする）。
	SaveModerationScan(ctx context.Context, scan model.ModerationScan, frames []model.ModerationFrame, now time.Time) error
	// RecordModerationFailure は判定できなかったことを記録し、nextAttempt の後にやり直させる。
	RecordModerationFailure(ctx context.Context, c model.ModerationCandidate, modelVersion, message string, now, nextAttempt time.Time) error
	// ModerationActivity は種類ごとの判定の様子を返す。判定の無い種類は返さない。
	// やり直しの回数を使い切ったものは attempts が maxAttempts 以上の failed として数える。
	ModerationActivity(ctx context.Context, since time.Time, maxAttempts int) (map[model.ModerationMediaKind]model.ModerationActivity, error)
}
