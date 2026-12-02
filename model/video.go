package model

import "time"

// VideoProbe は受け入れ時に動画ファイルの中身から読んだ実測値（internal/upload.InspectMP4）。
// クライアントの申告は使わない。
type VideoProbe struct {
	SizeBytes  int64
	DurationMs int64
	Width      int
	Height     int
	// FPSMilli は平均フレームレートの1000倍。
	FPSMilli int64
	HasAudio bool
}

// VideoInput は投稿・メッセージに付ける動画1本ぶんのアップロード済みキー。
// サムネイルは端末が動画から切り出した JPEG で、動画と同じ期限で消す。
type VideoInput struct {
	StorageKey   string
	ThumbnailKey string
}

// VideoRemovedReason は動画を期限より前に見えなくした理由。
type VideoRemovedReason string

const (
	// VideoRemovedByAuthor は投稿者が編集で外した。
	VideoRemovedByAuthor VideoRemovedReason = "author"
	// VideoRemovedByAdmin は管理者が外した。
	VideoRemovedByAdmin VideoRemovedReason = "admin"
)

// Video は投稿・メッセージに付いた動画1本。media の行（StorageKey など）と
// video_assets の行（実測値と後片付けの状態）を合わせたもの。
//
// 期限（保存期間）は持たない。期限は「登録した時刻 + その時点の保存期間の設定」で
// 毎回計算する。期限を行に書くと、保存期間を変えたときに既存の動画へ効かせるために
// 全行を書き換えることになり、書き換えの途中で失敗すると動画ごとに期限がばらつく。
type Video struct {
	MediaID        int64
	UploaderUserID int64
	StorageKey     string
	ThumbnailKey   string
	SizeBytes      int64
	DurationMs     int64
	Width          int
	Height         int
	FPSMilli       int64
	HasAudio       bool
	CreatedAt      time.Time
	// RemovedAt は期限より前に見えなくした時刻（投稿者が外した・管理者が外した）。
	RemovedAt     *time.Time
	RemovedReason *VideoRemovedReason
	// ParentDeleted は付いている投稿・メッセージが削除されているか。
	ParentDeleted bool
	// PurgedAt は実体（動画とサムネイル）を消し終えた時刻。
	PurgedAt *time.Time
	// Processing はサーバーでの作り直しの状態。新しく登録する動画は VideoPending から始まる。
	Processing VideoProcessingState
}

// VideoProcessingState はサーバーでの作り直し（デコードして書き直す）の状態。
//
// 利用者が置いたファイルは、検査を通っても映像のデータの中に別のデータを仕込める。
// 作り直せばデコードした絵と音だけが残るので、作り直す前のファイルは誰にも配らない。
type VideoProcessingState string

const (
	// VideoPending は作り直す前。
	VideoPending VideoProcessingState = "pending"
	// VideoReady は作り直し済み。
	VideoReady VideoProcessingState = "ready"
	// VideoFailed はやり直しても作り直せなかった。
	VideoFailed VideoProcessingState = "failed"
)

// Playable は作り直しが済んでいて、ファイルを配ってよいか（管理者にも、これが偽なら配らない）。
func (v *Video) Playable() bool {
	return v.Processing == VideoReady
}

// VideoStatus は利用者から見た動画の状態。
type VideoStatus string

const (
	// VideoAvailable は再生できる。
	VideoAvailable VideoStatus = "AVAILABLE"
	// VideoExpired は保存期間が過ぎた。実体がまだ残っていても再生させない。
	VideoExpired VideoStatus = "EXPIRED"
	// VideoRemoved は期限より前に外された（投稿者・管理者・投稿の削除）。
	VideoRemoved VideoStatus = "REMOVED"
	// VideoProcessing はサーバーで作り直している途中。済むと AVAILABLE になる。
	VideoProcessing VideoStatus = "PROCESSING"
	// VideoFailed はサーバーで作り直せなかった。再生できない。
	VideoProcessingFailed VideoStatus = "FAILED"
)

// ExpiresAt は保存期間 retention で計算した期限。
func (v *Video) ExpiresAt(retention time.Duration) time.Time {
	return v.CreatedAt.Add(retention)
}

// Status は now の時点の状態。外されたものは期限より優先して REMOVED になり、
// 期限が過ぎたものは作り直しの状態より優先して EXPIRED になる。
func (v *Video) Status(now time.Time, retention time.Duration) VideoStatus {
	if v.RemovedAt != nil || v.ParentDeleted {
		return VideoRemoved
	}
	if v.PurgedAt != nil || !now.Before(v.ExpiresAt(retention)) {
		return VideoExpired
	}
	switch v.Processing {
	case VideoReady:
		return VideoAvailable
	case VideoFailed:
		return VideoProcessingFailed
	default:
		// 空（読み忘れ）も作り直す前として扱う。配ってよいと取り違えないため。
		return VideoProcessing
	}
}

// VideoParentKind は動画が付いている先の種類。
type VideoParentKind string

const (
	VideoParentPost    VideoParentKind = "post"
	VideoParentMessage VideoParentKind = "message"
)

// VideoParent は動画が付いている先。再生の可否（その投稿・メッセージを見てよいか）を
// 決めるのに使う。
type VideoParent struct {
	Kind VideoParentKind
	ID   int64
}
