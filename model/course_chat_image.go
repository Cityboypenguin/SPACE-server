package model

import "time"

// CourseChatImageSource は授業内チャットの画像の添付先。
type CourseChatImageSource string

const (
	CourseChatImageSourceMessage  CourseChatImageSource = "message"
	CourseChatImageSourceQuestion CourseChatImageSource = "question"
	CourseChatImageSourceAnswer   CourseChatImageSource = "answer"

	// 以下は授業内チャットの外の画像。管理画面の「画像・動画」から外したもの。
	// 外した画像の記録（removed_course_chat_images）を授業内チャットの画像と共有する。
	CourseChatImageSourcePost             CourseChatImageSource = "post"
	CourseChatImageSourceCommunityMessage CourseChatImageSource = "community_message"
	CourseChatImageSourceProfileAvatar    CourseChatImageSource = "profile_avatar"
	CourseChatImageSourceCommunityIcon    CourseChatImageSource = "community_icon"
)

// CourseChatImageSources は授業内チャットの画像の添付先（授業の画面で扱うもの）。
var CourseChatImageSources = []CourseChatImageSource{
	CourseChatImageSourceMessage, CourseChatImageSourceQuestion, CourseChatImageSourceAnswer,
}

// IsMessage はメッセージの添付か（置き場と配信の仕方がメッセージと同じ）。
func (s CourseChatImageSource) IsMessage() bool {
	return s == CourseChatImageSourceMessage || s == CourseChatImageSourceCommunityMessage
}

// sourcePlacements は外した画像の添付先と、画像・動画の一覧の場所の対応。
var sourcePlacements = map[CourseChatImageSource]MediaPlacement{
	CourseChatImageSourceMessage:          MediaPlacementCourseChat,
	CourseChatImageSourceQuestion:         MediaPlacementQuestion,
	CourseChatImageSourceAnswer:           MediaPlacementAnswer,
	CourseChatImageSourcePost:             MediaPlacementPost,
	CourseChatImageSourceCommunityMessage: MediaPlacementCommunityChat,
	CourseChatImageSourceProfileAvatar:    MediaPlacementProfileAvatar,
	CourseChatImageSourceCommunityIcon:    MediaPlacementCommunityIcon,
}

// Placement は画像・動画の一覧での場所。
func (s CourseChatImageSource) Placement() MediaPlacement {
	return sourcePlacements[s]
}

// SourceForPlacement は場所に当たる添付先。
func SourceForPlacement(p MediaPlacement) (CourseChatImageSource, bool) {
	for s, placement := range sourcePlacements {
		if placement == p {
			return s, true
		}
	}
	return "", false
}

// CourseChatImage は授業内チャットに上がった画像1枚（ADM-05。管理画面で一元管理する）。
// メッセージ・質問・回答の添付は別々の保存先に入っているので、まとめて見るための形。
type CourseChatImage struct {
	Media  Media
	Source CourseChatImageSource
	// TargetID はメッセージ・質問・回答のID（Source による）。
	// 授業内チャットの外の画像では、投稿・利用者・コミュニティのID。
	TargetID int64
	// RoomID・CourseName はルームとその名前（コミュニティのチャットならコミュニティの名前）。
	// ルームの無い場所（投稿・アイコン）では 0 と場所の名前。
	RoomID     int64
	CourseName string
	Uploader   CourseChatImageUploader
	// TargetDeleted は添付先のメッセージが削除済み（画面には出ないが、画像のファイルは残っている）。
	TargetDeleted bool
	// Position は添付の並び順。元に戻すときに同じ位置へ置く。
	Position int
}

// RemovedCourseChatImage は管理者が利用者の目から外した画像1枚。ファイルは非公開の置き場にある。
type RemovedCourseChatImage struct {
	MediaID    int64
	Source     CourseChatImageSource
	TargetID   int64
	Position   int
	RoomID     int64
	CourseName string
	Uploader   CourseChatImageUploader
	// RemovedKey は今のファイルの場所、OriginalKey は元に戻す先。
	RemovedKey  string
	OriginalKey string
	ContentType string
	Width       *int
	Height      *int
	CreatedAt   time.Time
	RemovedAt   time.Time
	RemovedBy   int64
	// Reported は通報の写しがこの画像を指している（投稿・アイコンは対象に通報がある）。
	// 一覧を返すときに入れる。
	Reported bool
	// CourseID・CommunityID は場所を開くための授業・コミュニティ。一覧を返すときに入れる。
	CourseID    *int64
	CommunityID *int64
}

type CourseChatImageUploader struct {
	ID        int64
	Name      string
	AccountID string
}
