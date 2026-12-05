package model

import (
	"strings"
	"time"
)

type ReportStatus string

const (
	StatusPending   ReportStatus = "PENDING"   // 未対応
	StatusReviewing ReportStatus = "REVIEWING" // 確認中
	StatusResolved  ReportStatus = "RESOLVED"  // 解決済み
	StatusDismissed ReportStatus = "DISMISSED" // 却下（問題なし）
)

type ReportTargetType string

const (
	TargetPost      ReportTargetType = "POST"      // 投稿（コメントも親を持つ投稿として扱われるため対象はPOSTに統一）
	TargetUser      ReportTargetType = "USER"      // ユーザー
	TargetCommunity ReportTargetType = "COMMUNITY" // コミュニティ
	TargetMessage   ReportTargetType = "MESSAGE"   // メッセージ（DM・コミュニティ・授業内チャット）
	TargetQuestion  ReportTargetType = "QUESTION"  // 授業の質問
	TargetAnswer    ReportTargetType = "ANSWER"    // 授業の質問への回答
	TargetPoll      ReportTargetType = "POLL"      // 授業の投票
	TargetThread    ReportTargetType = "THREAD"    // コミュニティ・授業内チャットのスレッド（題名と作成者）
)

// ReporterKind は通報した人の種類。ReporterID がどの表の ID かを決める。
//
// 管理者（administrators）と利用者（users）は ID の番号が重なるので、種類を見ずに
// ReporterID で利用者を引くと、管理者の通報が別の利用者の通報に見えてしまう。
type ReporterKind string

const (
	ReporterUser          ReporterKind = "user"
	ReporterAdministrator ReporterKind = "administrator"
)

type Report struct {
	ID           string
	ReporterID   int64
	ReporterKind ReporterKind
	Reporter     User
	TargetType   ReportTargetType
	TargetID     string
	Reason       string
	CustomReason *string
	Status       ReportStatus
	CreatedAt    time.Time
	UpdatedAt    time.Time
	PostID       *int64  `json:"postId"`
	PostContent  *string `json:"postContent"`
	// ReportedContent は通報を受けた時点の内容。メッセージ・質問・回答・投票のときだけ入る。
	ReportedContent *ReportedContent
}

// ReportedContent は通報を受けた時点の内容の写し。
//
// 通報後に編集・削除されても、利用者が改名・退会しても、対応する側は通報された時点の
// 内容を確認できる必要があるので、元の行を参照せずに値を持つ。
// DB には JSON を暗号化して保存する（列を増やすと項目の追加のたびに移行が要るため）。
// 項目名を変えると保存済みの通報が読めなくなるので、変えるときは旧名も読めるようにする。
// メッセージだけが対象だった時期の通報があるため、ContentID の JSON 名は messageId のまま。
type ReportedContent struct {
	ContentID int64 `json:"messageId"`
	// RoomID・RoomName は内容が書かれた授業・コミュニティ（DM）。スレッドの中なら親のもので、
	// スレッドは ThreadRoomID・ThreadTitle に分けて持つ。スレッドの題名で親の名前を上書きすると、
	// どこの授業・コミュニティのスレッドなのか分からなくなるため。
	// この区別を始める前の通報は、スレッドの中でも RoomID・RoomName がスレッドのものになっている。
	RoomID       int64   `json:"roomId"`
	RoomType     string  `json:"roomType"`
	RoomName     string  `json:"roomName"`
	ThreadRoomID *int64  `json:"threadRoomId,omitempty"`
	ThreadTitle  *string `json:"threadTitle,omitempty"`
	// AuthorID は投稿者の利用者ID。退会済みの投稿者は AuthorID のみで名前は空。
	// 授業内チャットが匿名表示だった時期の通報は nil で、表示名は匿名ラベルになっている。
	AuthorID        *int64 `json:"authorId"`
	AuthorName      string `json:"authorName"`
	AuthorAccountID string `json:"authorAccountId"`
	// Content はメッセージ・質問・回答の本文、または投票の設問。
	Content string                 `json:"content"`
	Media   []ReportedContentMedia `json:"media"`
	// Video はメッセージに付いていた動画。通報の時点のキーを持つ（ReportedContentVideo 参照）。
	Video *ReportedContentVideo `json:"video,omitempty"`
	// StampID はスタンプだけのメッセージのスタンプのID。Content は空になる。
	StampID *string `json:"stampId,omitempty"`
	// Addenda は質問・回答への追記（古い順）。通報の時点までに足されたもの。
	Addenda []string `json:"addenda,omitempty"`
	// ParentBody は回答が答えている質問の本文。回答だけでは読み取れない文脈を残す。
	ParentBody *string `json:"parentBody,omitempty"`
	// PollOptions は投票の選択肢。誰がどれに投票したかは持たない。
	PollOptions []string  `json:"pollOptions,omitempty"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

// ReportedContentMedia は通報を受けた時点の添付。
type ReportedContentMedia struct {
	ID          int64     `json:"id"`
	StorageKey  string    `json:"storageKey"`
	ContentType string    `json:"contentType"`
	Width       *int      `json:"width,omitempty"`
	Height      *int      `json:"height,omitempty"`
	CreatedAt   time.Time `json:"createdAt"`
}

// ReportedContentVideo は通報を受けた時点の動画。
//
// 画像と違って写し取らない（動画は大きく、保存期間の決まりもある）。ファイルは元の
// キーのまま、未対応・確認中の通報が付いている間は日次の削除から外し、退会のときも
// 消さずに残す（usecase/video）。通報への対応が終わったら通常の決まりで消える。
type ReportedContentVideo struct {
	MediaID      int64     `json:"mediaId"`
	StorageKey   string    `json:"storageKey"`
	ThumbnailKey string    `json:"thumbnailKey"`
	SizeBytes    int64     `json:"sizeBytes"`
	DurationMs   int64     `json:"durationMs"`
	Width        int       `json:"width"`
	Height       int       `json:"height"`
	HasAudio     bool      `json:"hasAudio"`
	CreatedAt    time.Time `json:"createdAt"`
}

type ReportSearchFilter struct {
	Status     *ReportStatus
	TargetType *ReportTargetType
	// ReporterID は利用者の ID。管理者の通報は対象にしない。
	ReporterID   *int64
	ReporterKind *ReporterKind
	// Contains は通報された内容に画像・動画が含まれるもので絞る。
	Contains *ReportContains
}

// ReportContains は通報された内容に含まれるもの。
//
// メッセージ・質問・回答は通報の時点の写しで見る。投稿は写しに添付を持たないので、
// 投稿に今付いている画像・動画で見る。
type ReportContains string

const (
	ReportContainsImage ReportContains = "image"
	ReportContainsVideo ReportContains = "video"
)

// MediaFlags は写しに画像・動画が含まれるか。写しが無ければどちらも false。
func (c *ReportedContent) MediaFlags() (hasImage, hasVideo bool) {
	if c == nil {
		return false, false
	}
	// 添付（Media）は画像だけ。古い写しで種類が空のものも画像として数える。
	for _, m := range c.Media {
		if !strings.HasPrefix(m.ContentType, "video/") {
			hasImage = true
		}
	}
	return hasImage, c.Video != nil
}
