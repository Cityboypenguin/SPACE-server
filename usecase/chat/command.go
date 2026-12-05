package chat

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/Cityboypenguin/SPACE-server/internal/apperr"
	"github.com/Cityboypenguin/SPACE-server/internal/audit"
	"github.com/Cityboypenguin/SPACE-server/internal/auth"
	"github.com/Cityboypenguin/SPACE-server/internal/authz"
	"github.com/Cityboypenguin/SPACE-server/internal/logger"
	"github.com/Cityboypenguin/SPACE-server/model"
	mediausecase "github.com/Cityboypenguin/SPACE-server/usecase/media"
	messageusecase "github.com/Cityboypenguin/SPACE-server/usecase/message"
	"github.com/Cityboypenguin/SPACE-server/usecase/ngword"
	roomusecase "github.com/Cityboypenguin/SPACE-server/usecase/room"
)

// MessageCommandService はメッセージを書き換える操作（送信・編集・削除）。
//
// 受け持つのは「権限判定を通す → メンションを解決する → 保存する →
// 配信・通知を出す」という順序で、判定そのものは AccessPolicy、保存
// そのものは MessageWriters に居る。読み取りは MessageQueryService 側。
type MessageCommandService interface {
	SendMessage(ctx context.Context, in SendMessageInput) (*model.Message, error)
	UpdateMessage(ctx context.Context, in UpdateMessageInput) (*model.Message, error)
	DeleteMessage(ctx context.Context, in DeleteMessageInput) (bool, error)
}

// MessageCommandDeps は書き込み経路が実際に使うものだけ。
type MessageCommandDeps struct {
	Stamps interface {
		RequireAllowed(context.Context, string, bool) error
	}
	// Access は権限判定。自前で membership やブロックを見に行かないこと。
	Access AccessPolicy

	// GetRoom は編集・削除で「メッセージが実際に属するルーム」を引くため
	// （呼び出し元が名乗った roomID ではなく実体を使う。loadMessageInRoom 参照）。
	GetRoom roomusecase.GetRoomUseCase
	// GetRoomUserRole はコミュニティのオーナーによる他人のメッセージ削除の判定。
	GetRoomUserRole roomusecase.GetRoomUserRoleUseCase

	GetMessage messageusecase.GetMessageByIDUseCase
	// Writers は保存処理。認可を通ったあとにだけ触れる形になっている（writers.go 参照）。
	Writers MessageWriters

	ResolveMentions messageusecase.ResolveMentionsUseCase
	// ListMentions は編集前後のメンション差分を取るため（再通知の抑止）。
	ListMentions messageusecase.ListMentionsByMessageIDsUseCase

	// ListMessageMedia は編集時に「添付が残っているか」を見るためだけに使う。
	// 添付は Message 集約の外にあるので、集約をまたぐ不変条件（本文も添付も空の
	// メッセージを作らせない）を守れるのは添付を引けるこの層だけ。
	ListMessageMedia mediausecase.ListMediaByMessageIDsUseCase

	// NGWords は授業内チャットの投稿の前に、NGワードを検査する。nil なら検査しない。
	NGWords ngword.Guard

	// Threads はスレッドの親チャットにあるカードを引く。nil なら更新を配信しない。
	Threads ThreadAnnouncementFinder

	// Events は配信・通知の出口。nil を渡すと何もしない実装が入る。
	Events EventPublisher
}

// ThreadAnnouncementFinder はスレッドのカードになっている親チャットのメッセージを引く口。
type ThreadAnnouncementFinder interface {
	AnnouncementID(ctx context.Context, roomID int64) (int64, error)
}

var _ MessageCommandService = &messageCommandService{}

type messageCommandService struct {
	deps MessageCommandDeps
}

func NewMessageCommandService(deps MessageCommandDeps) MessageCommandService {
	if deps.Events == nil {
		deps.Events = NoopEventPublisher{}
	}
	if deps.NGWords == nil {
		deps.NGWords = ngword.NoopGuard{}
	}
	return &messageCommandService{deps: deps}
}

// SendMessageInput はメッセージ送信の入力。ID は全てデコード済みの数値で受け取る
// （GraphQL ID のデコードはリゾルバの仕事）。
type SendMessageInput struct {
	RoomID      int64
	Content     string
	MediaInputs []model.MediaInput
	// Video は付ける動画（無ければ nil）。
	Video *model.VideoInput
	// MentionUserIDs はクライアントが申告したメンション先。ここでは検証せず、
	// ResolveMentionsUseCase に渡して「そのルームでメンションが成立するか」
	// （message.MentionsSupported: コミュニティのみ）から判定させる。
	MentionUserIDs []int64
	ReplyToID      *int64
	// StampID を渡すと、スタンプだけのメッセージを送る（本文・添付・メンションは付けられない）。
	StampID *string
}

type UpdateMessageInput struct {
	RoomID         int64
	MessageID      int64
	Content        string
	MentionUserIDs []int64
}

type DeleteMessageInput struct {
	RoomID    int64
	MessageID int64
}

func (s *messageCommandService) SendMessage(ctx context.Context, in SendMessageInput) (*model.Message, error) {
	claims, err := authz.RequireAuth(ctx)
	if err != nil {
		return nil, err
	}

	access, err := s.deps.Access.ensureWriteAccessFor(ctx, claims, in.RoomID)
	if err != nil {
		return nil, err
	}

	if in.StampID != nil {
		if s.deps.Stamps == nil {
			return nil, apperr.InvalidInput("スタンプ管理が設定されていません")
		}
		if err := s.deps.Stamps.RequireAllowed(ctx, *in.StampID, false); err != nil {
			return nil, err
		}
	}
	// NGワードは授業内チャットだけが対象（スタンプには文面が無い）。管理者の投稿は止めない。
	if err := s.screenNGWords(ctx, claims, access.Room, in.Content); err != nil {
		return nil, err
	}

	// メンションが成立するルームか（コミュニティのみ）の判定は ResolveMentions 側に
	// あり、ここは検証済みの結果だけを保存に渡す。リゾルバから ResolveMentions を
	// 直接呼ぶ経路は無くしてあるので、別経路から実名メンションを通す余地は無い。
	// スタンプには本文が無いのでメンションは成立しない。黙って捨てずに、組み合わせが誤りだと返す
	// （クライアントの送信ミスに気づけるように）。本文・添付との併用の拒否は保存側（messagestore）が持つ。
	if in.StampID != nil && len(in.MentionUserIDs) > 0 {
		return nil, apperr.InvalidInput("スタンプはメンションと一緒に送れません")
	}
	mentions, err := s.deps.ResolveMentions.Execute(ctx, access.Room.PolicyRoomID(), claims.ID, in.Content, in.MentionUserIDs)
	if err != nil {
		return nil, err
	}

	msg, err := s.deps.Writers.send.Execute(ctx, in.RoomID, claims.ID, in.Content, in.MediaInputs, in.Video, in.ReplyToID, in.StampID, mentions)
	if err != nil {
		return nil, err
	}

	s.deps.Events.MessageSent(ctx, MessageSentEvent{
		Room:      access.Room,
		Message:   msg,
		ActorID:   claims.ID,
		MemberIDs: access.MemberIDs,
		HasMedia:  len(in.MediaInputs) > 0,
	})
	s.refreshThreadCard(ctx, access.Room)
	return msg, nil
}

func (s *messageCommandService) UpdateMessage(ctx context.Context, in UpdateMessageInput) (*model.Message, error) {
	claims, err := authz.RequireAuth(ctx)
	if err != nil {
		return nil, err
	}
	isAdmin := authz.IsAdminRole(claims.Role)

	existing, err := s.loadMessageInRoom(ctx, in.RoomID, in.MessageID)
	if err != nil {
		return nil, err
	}

	room, err := s.deps.GetRoom.Execute(ctx, existing.RoomID)
	if err != nil {
		return nil, fmt.Errorf("failed to get room")
	}

	// ルームを操作してよいかが先。所有権より前に見るのは、非メンバーに
	// 「そのメッセージが自分のものか」を試させないため。
	// 授業の学期・履修判定もここに含まれる（ensureMutateAccess の表を参照）。
	if err := s.deps.Access.ensureMutateAccess(ctx, claims, room); err != nil {
		return nil, err
	}
	if room.Type == model.RoomTypeCourse {
		return nil, apperr.InvalidInput("授業内チャットのメッセージは編集できません")
	}
	if !existing.CanBeEditedBy(claims.ID, isAdmin) {
		audit.LogDenied(ctx, "update_message", "message", in.MessageID, "not owner")
		return nil, errors.New("forbidden: can only update your own messages")
	}
	// スタンプのメッセージには、直す本文が無い（削除はできる）。
	if existing.StampID != nil {
		return nil, apperr.InvalidInput("スタンプは編集できません")
	}

	// 編集後の本文も、投稿と同じくNGワードを検査する（直して通す抜け道を作らない）。
	if err := s.screenNGWords(ctx, claims, room, in.Content); err != nil {
		return nil, err
	}

	// 本文を空にする編集は、添付が1枚も無いときだけ弾く
	// （「本文も添付も無いメッセージは存在しない」を編集経路でも守る）。
	if err := s.ensureMessageNotEmptied(ctx, existing, in.Content); err != nil {
		return nil, err
	}

	// 編集後の本文でメンションを解決し直す。本文から消えたメンションは保存側で消える。
	mentions, err := s.deps.ResolveMentions.Execute(ctx, room.PolicyRoomID(), existing.UserID, in.Content, in.MentionUserIDs)
	if err != nil {
		return nil, err
	}

	// 既にメンション済みの相手には再通知しないよう、編集前のメンションを控えておく。
	//
	// 取得に失敗したら差分が出せない。以前はエラーを捨てて空の集合で続けていたため、
	// 編集前から居たメンションまで「新規追加」に見え、同じ相手へ再通知していた。
	// 保存は続けてよい（本文の編集自体は通知と無関係に成立する）が、通知は止める。
	// 送りすぎは取り消せないのに対し、送らなかった分は本文を見れば分かるので、
	// 分からないときは送らない側に倒す。
	alreadyNotified := make(map[int64]struct{})
	mentionDiffKnown := true
	before, err := s.deps.ListMentions.Execute(ctx, []int64{in.MessageID})
	if err != nil {
		logChatCommand(err).
			Int64("room_id", existing.RoomID).
			Int64("message_id", in.MessageID).
			Msg("failed to load mentions before edit; suppressing mention notifications for this edit")
		mentionDiffKnown = false
	}
	for _, m := range before[in.MessageID] {
		alreadyNotified[m.UserID] = struct{}{}
	}

	msg, err := s.deps.Writers.update.Execute(ctx, in.MessageID, model.UpdateMessageParam{Content: &in.Content}, mentions)
	if err != nil {
		return nil, err
	}

	// 編集で新しく追加されたメンションだけ通知する。
	// 差分が取れなかった編集では 1件も通知しない（上のコメントの通り）。
	added := make([]*model.Mention, 0, len(msg.Mentions))
	if mentionDiffKnown {
		for _, m := range msg.Mentions {
			if _, ok := alreadyNotified[m.UserID]; ok {
				continue
			}
			added = append(added, m)
		}
	}

	s.deps.Events.MessageUpdated(ctx, MessageUpdatedEvent{
		Room:          room,
		Message:       msg,
		ActorID:       existing.UserID,
		AddedMentions: added,
	})
	return msg, nil
}

func (s *messageCommandService) DeleteMessage(ctx context.Context, in DeleteMessageInput) (bool, error) {
	claims, err := authz.RequireAuth(ctx)
	if err != nil {
		return false, err
	}
	isAdmin := authz.IsAdminRole(claims.Role)

	msg, err := s.loadMessageInRoom(ctx, in.RoomID, in.MessageID)
	if err != nil {
		return false, err
	}

	if msg.ThreadRoomID != nil {
		return false, apperr.InvalidInput("スレッドの作成案内は削除できません")
	}

	room, err := s.deps.GetRoom.Execute(ctx, msg.RoomID)
	if err != nil {
		// 下のルーム判定にルーム種別が要るので、引けないときは安全側に倒す。
		return false, fmt.Errorf("failed to get room")
	}

	// ルームを操作してよいかが先。退出・キックされた利用者は、自分の過去の
	// メッセージであっても削除できない（所有権判定の前に落とす）。
	// 授業内チャットの「終了した学期・履修解除後は削除もできない」判定もここに入る。
	// 質問・投票は RequireWritableCourseRoomUseCase 経由で既に同じ規則なので、
	// 同じ授業内の発言なのにメッセージだけ消せる、という食い違いを作らない。
	if err := s.deps.Access.ensureMutateAccess(ctx, claims, room); err != nil {
		return false, err
	}

	// 本人・管理者かはメッセージ自身が判定する。コミュニティのオーナーによる
	// 他人のメッセージ削除は room の役割を見ないと決まらないので、ここで重ねて確認する。
	// オーナーは room_users の行（role='owner'）を持つ＝必ずメンバーなので、
	// 上の membership 判定で落ちることはない。
	if !msg.CanBeDeletedBy(claims.ID, isAdmin) {
		if room.Type != model.RoomTypeCommunity {
			return false, errors.New("forbidden: can only delete your own messages")
		}
		role, err := s.deps.GetRoomUserRole.Execute(ctx, room.PolicyRoomID())
		if err != nil {
			// 役割が引けないときは安全側（拒否）に倒す。挙動は従来どおりだが、
			// オーナーの削除が DB 障害で「権限がない」に化けているのと、本当に
			// オーナーでないのとが区別できなくなるのでログに残す。
			logChatCommand(err).
				Int64("room_id", msg.RoomID).
				Int64("message_id", msg.ID).
				Msg("failed to load the room role; denying the delete")
		}
		if err != nil || role != model.RoomUserRoleOwner {
			return false, errors.New("forbidden: can only delete your own messages")
		}
	}

	deleted, err := s.deps.Writers.delete.Execute(ctx, msg.ID, claims.ActorID())
	if err != nil {
		return false, err
	}
	if deleted {
		// 配信先はメッセージ実体の RoomID から作る（引数の roomID ではない）。
		s.deps.Events.MessageDeleted(ctx, MessageDeletedEvent{RoomID: msg.RoomID, MessageID: msg.ID})
		if room, err := s.deps.GetRoom.Execute(ctx, msg.RoomID); err == nil {
			s.refreshThreadCard(ctx, room)
		}
	}
	return deleted, nil
}

// refreshThreadCard はスレッドの発言数が変わったことを親チャットのカードへ配信する。
// 発言はもう保存できているので、失敗はログだけ残して操作は成功のまま返す。
func (s *messageCommandService) refreshThreadCard(ctx context.Context, room *model.Room) {
	if s.deps.Threads == nil || room == nil || room.ParentRoomID == nil {
		return
	}
	if err := s.publishThreadCard(ctx, room); err != nil {
		logger.Log.Warn().Err(err).Str("component", "chat_thread").Int64("room_id", room.ID).Msg("failed to refresh the thread card")
	}
}

func (s *messageCommandService) publishThreadCard(ctx context.Context, room *model.Room) error {
	announcementID, err := s.deps.Threads.AnnouncementID(ctx, room.ID)
	if err != nil || announcementID == 0 {
		return err
	}
	announcement, err := s.deps.GetMessage.Execute(ctx, announcementID)
	if err != nil || announcement == nil {
		return err
	}
	parent, err := s.deps.GetRoom.Execute(ctx, *room.ParentRoomID)
	if err != nil {
		return err
	}
	s.deps.Events.MessageUpdated(ctx, MessageUpdatedEvent{Room: parent, Message: announcement, ActorID: announcement.UserID})
	return nil
}

// screenNGWords は授業ルームの投稿だけにNGワードの検査をかける（管理者は除く）。
func (s *messageCommandService) screenNGWords(ctx context.Context, claims *auth.Claims, room *model.Room, content string) error {
	if room == nil || room.Type != model.RoomTypeCourse {
		return nil
	}
	roomID := room.ID
	return ngword.ScreenFor(ctx, s.deps.NGWords, claims, &roomID, model.NGWordSourceMessage, content)
}

// ensureMessageNotEmptied は「本文も添付も無いメッセージは存在しない」という
// Message の不変条件を、編集経路でも守る。
//
// 生成時は model.NewMessage が CreateMessageParam.MediaKeys を見て弾いている。
// ところが添付は Message 集約の外（media / message_media）にあるため、保存だけを
// 担う messagestore からは添付の有無が見えず、UpdateMessage は本文の文字数しか
// 検証できない。その結果、添付なしのメッセージを空本文へ編集して「本文も添付も
// 無いメッセージ」を作れてしまっていた。
//
// どの層が何を守るかの線引き:
//   - model.Message … 自分の持ち物（本文）だけで決まる不変条件
//   - messagestore  … 集約の外を知らないまま保存する（文字数上限などの検証まで）
//   - usecase/chat  … 添付＝集約の外を引ける層。集約をまたぐ不変条件はここで守る
//
// 添付を Message 集約に取り込めば model 側に閉じられるが、メッセージ一覧の取得が
// 常に添付を伴う形になり影響が大きい。いまは「添付の有無を知っている層で守る」を選ぶ。
//
// 文言は生成時（model.NewMessage）と同じ "content or media is required" に揃える。
// 利用者から見て同じ拒否理由なので、経路で言い方が変わらないようにする。
func (s *messageCommandService) ensureMessageNotEmptied(ctx context.Context, existing *model.Message, content string) error {
	if strings.TrimSpace(content) != "" {
		return nil
	}

	mediaByMessage, err := s.deps.ListMessageMedia.Execute(ctx, []int64{existing.ID})
	if err != nil {
		// 添付の有無が分からないまま空本文を通すと不変条件を破りうるので、
		// 編集そのものを失敗させる（握りつぶして保存する方が危険）。
		return fmt.Errorf("failed to check message attachments")
	}
	if len(mediaByMessage[existing.ID]) > 0 {
		return nil
	}
	return apperr.InvalidInput("content or media is required")
}

// loadMessageInRoom は「呼び出し側が指定した roomID」と「メッセージが実際に属する
// ルーム」を照合したうえでメッセージを返す。
//
// 照合が無いと、別ルームのメッセージIDを渡して自分の居るルームの購読者へ
// その内容を配信させる（あるいは別ルームの topic に publish させる）ことが
// できてしまう。「存在しない」と「別ルームにある」でエラーを分けると、その
// メッセージIDが実在するかどうかを外から測れてしまうので、どちらも
// "message not found" に寄せている。
func (s *messageCommandService) loadMessageInRoom(ctx context.Context, roomID, messageID int64) (*model.Message, error) {
	return loadMessageInRoom(ctx, s.deps.GetMessage, roomID, messageID)
}

// loadMessageInRoom は上のメソッドの本体。リアクション（reaction.go）など、
// 同じ照合が要る別サービスからも使うため、サービスに依存しない形で切り出してある。
func loadMessageInRoom(ctx context.Context, getMessage messageusecase.GetMessageByIDUseCase, roomID, messageID int64) (*model.Message, error) {
	msg, err := getMessage.Execute(ctx, messageID)
	if err != nil {
		return nil, fmt.Errorf("failed to get message")
	}
	if msg == nil || !msg.IsInRoom(roomID) {
		return nil, apperr.NotFound("message not found")
	}
	return msg, nil
}
