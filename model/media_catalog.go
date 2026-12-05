package model

// MediaPlacement は画像・動画が使われている場所。管理画面の一覧（検閲用）で使う。
// DM は含めない。
type MediaPlacement string

const (
	MediaPlacementPost          MediaPlacement = "post"
	MediaPlacementCommunityChat MediaPlacement = "community_chat"
	MediaPlacementCourseChat    MediaPlacement = "course_chat"
	MediaPlacementQuestion      MediaPlacement = "question"
	MediaPlacementAnswer        MediaPlacement = "answer"
	MediaPlacementProfileAvatar MediaPlacement = "profile_avatar"
	MediaPlacementCommunityIcon MediaPlacement = "community_icon"
)

// MediaPlacements は一覧に出す順。
var MediaPlacements = []MediaPlacement{
	MediaPlacementPost, MediaPlacementCommunityChat, MediaPlacementCourseChat,
	MediaPlacementQuestion, MediaPlacementAnswer, MediaPlacementProfileAvatar, MediaPlacementCommunityIcon,
}

// VideoPlacements は動画が付けられる場所（DM を除く）。
var VideoPlacements = []MediaPlacement{
	MediaPlacementPost, MediaPlacementCommunityChat, MediaPlacementCourseChat,
}

// ReportTarget はその場所の画像・動画を通報するときの対象の種類。付いている先（CatalogMedia.TargetID）を通報する。
func (p MediaPlacement) ReportTarget() ReportTargetType {
	switch p {
	case MediaPlacementPost:
		return TargetPost
	case MediaPlacementQuestion:
		return TargetQuestion
	case MediaPlacementAnswer:
		return TargetAnswer
	case MediaPlacementProfileAvatar:
		return TargetUser
	case MediaPlacementCommunityIcon:
		return TargetCommunity
	}
	return TargetMessage
}

// CatalogMedia は管理画面の一覧の1件。
type CatalogMedia struct {
	Placement MediaPlacement
	// TargetID は付いている先（投稿・メッセージ・質問・回答・利用者・コミュニティ）の ID。
	TargetID int64
	// TargetDeleted は付いている先の投稿・メッセージが削除済み（画面には出ないがファイルは残る）。
	TargetDeleted bool
	Media         Media
	Uploader      CourseChatImageUploader
	// 場所の名前（授業名・コミュニティ名）と、管理画面で開くための ID。無ければ空・nil。
	PlaceName   string
	CourseID    *int64
	CommunityID *int64
	// Video は動画の一覧でだけ入る。
	Video *Video
	// ReportCount は付いている先への通報の件数（対応済みも含む）。
	ReportCount int
}
