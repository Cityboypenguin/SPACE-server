package graph

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	gqlmodel "github.com/Cityboypenguin/SPACE-server/graph/model"
	"github.com/Cityboypenguin/SPACE-server/internal/dataloader"
	"github.com/Cityboypenguin/SPACE-server/internal/logger"
	"github.com/Cityboypenguin/SPACE-server/model"
	"github.com/Cityboypenguin/SPACE-server/repository"
	roomusecase "github.com/Cityboypenguin/SPACE-server/usecase/room"
)

// applyRoomReadStatus は既読状態を GraphQL の Room へ写す。
//
// room クエリ・myDMRooms・（将来の一覧）で同じ4項目を並べていたので1箇所にまとめた。
// 特に lastReadMessageID は、どの経路で取った Room かによって入ったり入らなかったり
// すると、クライアントの未読ページ取得の起点が ID と時刻で揺れてしまう。
//
// helpers.go に置くのは、gqlgen generate がリゾルバファイル内の「リゾルバでない
// 関数」をコメントアウトしてしまうため（authorUser と同じ理由）。
func applyRoomReadStatus(gqlRoom *gqlmodel.Room, status *roomusecase.RoomReadStatus) {
	if gqlRoom == nil || status == nil {
		return
	}
	if status.LastReadAt != nil {
		s := time.Unix(*status.LastReadAt, 0).Format(timeFormat)
		gqlRoom.LastReadAt = &s
	}
	if status.LastReadMessageID != nil {
		id := encodeGraphID("message", *status.LastReadMessageID)
		gqlRoom.LastReadMessageID = &id
	}
	gqlRoom.UnreadCount = int32(status.UnreadCount)
	if status.PartnerLastReadAt != nil {
		s := time.Unix(*status.PartnerLastReadAt, 0).Format(timeFormat)
		gqlRoom.PartnerLastReadAt = &s
	}
}

func (r *Resolver) avatarURLFor(p *model.Profile) *string {
	if p == nil || p.AvatarMedia == nil {
		return nil
	}
	url := r.StorageRepository.PublicURL(p.AvatarMedia.StorageKey)
	return &url
}

func (r *Resolver) graphProfile(ctx context.Context, p *model.Profile) (*gqlmodel.Profile, error) {
	if p == nil {
		return nil, errors.New("profile update returned no profile")
	}
	user, err := r.GetUserByIDUseCase.Execute(ctx, p.UserID)
	if err != nil {
		return nil, err
	}
	if user == nil {
		return nil, errors.New("profile user not found after update")
	}
	return toGraphProfile(user, p, r.avatarURLFor(p)), nil
}

func (r *Resolver) communityAvatarURL(c *model.Community) string {
	if c == nil || c.AvatarMedia == nil {
		return ""
	}
	return r.StorageRepository.PublicURL(c.AvatarMedia.StorageKey)
}

// authorUser は投稿（メッセージ・質問・回答・投票）の投稿者を表示用の User にする。
//
// スキーマ上どの user も非null（User!）なので、退会したユーザーの投稿で nil を返すと
// その投稿を含む一覧ごと落ちる。不存在は「削除されたアカウント」の代替で埋め、
// 読み込みエラーはそのまま返す（一時的な障害で退会済み扱いにしないため）。
func authorUser(ctx context.Context, userID int64) (*gqlmodel.User, error) {
	u, err := dataloader.For(ctx).UserLoader.Load(ctx, userID)
	if err != nil {
		return nil, err
	}
	if u == nil {
		return toGraphDeletedUserWithID(userID), nil
	}
	return toGraphUser(u), nil
}

func containsInt64(slice []int64, val int64) bool {
	for _, v := range slice {
		if v == val {
			return true
		}
	}
	return false
}

// dmPartnerID は DM のメンバー一覧から「自分ではない相手」を返す。
// 相手が1人に決まらない（退会して自分しか居ない、データ不整合で複数居る）ときは
// 0 と false を返す。
//
// ルームが DM かどうかは room.Type で判断すること。以前はここが「メンバーが2人なら
// DM」という人数からの推測で、2人だけのコミュニティまで DM 扱いになっていた
// （ブロック相手と2人のコミュニティに居ると投稿欄が閉じてしまう）。相手の特定と
// ルーム種別の判定は別の関心事なので、この関数は種別を見ない。
func dmPartnerID(users []*model.User, selfID int64) (int64, bool) {
	var partnerID int64
	found := 0
	for _, u := range users {
		if u.ID == selfID {
			continue
		}
		partnerID = u.ID
		found++
	}
	if found != 1 {
		return 0, false
	}
	return partnerID, true
}

// reportTargetKind は ReportTargetType を opaqueid のカインド文字列に変換する。
func reportTargetKind(t gqlmodel.ReportTargetType) string {
	switch t {
	case gqlmodel.ReportTargetTypePost:
		return "post"
	case gqlmodel.ReportTargetTypeUser:
		return "user"
	case gqlmodel.ReportTargetTypeCommunity:
		return "community"
	case gqlmodel.ReportTargetTypeMessage:
		return "message"
	case gqlmodel.ReportTargetTypeQuestion:
		return "question"
	case gqlmodel.ReportTargetTypeAnswer:
		return "answer"
	case gqlmodel.ReportTargetTypePoll:
		return "poll"
	case gqlmodel.ReportTargetTypeThread:
		return "room"
	default:
		return ""
	}
}

// courseChatImageFilter は画像の一覧の絞り込みを読み解く。
func courseChatImageFilter(ctx context.Context, roomID *string, source *gqlmodel.CourseChatImageSource) (repository.CourseChatImageFilter, error) {
	filter := repository.CourseChatImageFilter{}
	if roomID != nil {
		id, err := decodeGraphID(ctx, "room", *roomID)
		if err != nil {
			return filter, fmt.Errorf("invalid room id")
		}
		filter.RoomID = &id
	}
	if source != nil {
		src := model.CourseChatImageSource(strings.ToLower(string(*source)))
		filter.Source = &src
	}
	return filter, nil
}

func toGraphReportNotificationRecipient(recipient *model.ReportNotificationRecipient) *gqlmodel.ReportNotificationRecipient {
	return &gqlmodel.ReportNotificationRecipient{
		ID:        encodeGraphID("report_notification_recipient", recipient.ID),
		Email:     recipient.Email,
		CreatedAt: recipient.CreatedAt.Format(time.RFC3339),
	}
}

// reportReporters は通報者を引いたもの。利用者と管理者は ID の番号が重なるので、
// 種類ごとに分けて持つ。
type reportReporters struct {
	users  map[int64]*model.User
	admins map[int64]*model.Administrator
}

// loadReportReporters は通報者をまとめて引く（N+1 を避ける）。
// 見つからない利用者・管理者（退会・削除済み）は map に入らない。
func (r *Resolver) loadReportReporters(ctx context.Context, reports []*model.Report) (*reportReporters, error) {
	out := &reportReporters{users: map[int64]*model.User{}, admins: map[int64]*model.Administrator{}}
	var userIDs []int64
	seenUsers := map[int64]bool{}
	seenAdmins := map[int64]bool{}
	for _, res := range reports {
		if res.ReporterKind == model.ReporterAdministrator {
			if seenAdmins[res.ReporterID] {
				continue
			}
			seenAdmins[res.ReporterID] = true
			// 管理者は数人なので、まとめて引く口は作らずに1人ずつ引く。
			admin, err := r.GetAdministratorByIDUseCase.Execute(ctx, res.ReporterID)
			if err != nil {
				return nil, fmt.Errorf("failed to fetch reporting administrator: %w", err)
			}
			if admin != nil {
				out.admins[admin.ID] = admin
			}
			continue
		}
		if !seenUsers[res.ReporterID] {
			seenUsers[res.ReporterID] = true
			userIDs = append(userIDs, res.ReporterID)
		}
	}
	if len(userIDs) > 0 {
		users, err := r.GetUsersByIDsUseCase.Execute(ctx, userIDs)
		if err != nil {
			return nil, fmt.Errorf("failed to fetch reporters: %w", err)
		}
		for _, u := range users {
			out.users[u.ID] = u
		}
	}
	return out, nil
}

// toGraphUserReport は通報を管理者向けの形にする。
// 通報した利用者が見つからなければ退会済みとして、管理者が見つからなければ null で返す。
func (r *Resolver) toGraphUserReport(ctx context.Context, res *model.Report, reporters *reportReporters) *gqlmodel.UserReport {
	targetType := gqlmodel.ReportTargetType(res.TargetType)
	targetID := res.TargetID
	if kind := reportTargetKind(targetType); kind != "" {
		if numericID, err := strconv.ParseInt(res.TargetID, 10, 64); err == nil {
			targetID = encodeGraphID(kind, numericID)
		}
	}
	out := &gqlmodel.UserReport{
		ID:              res.ID,
		TargetType:      targetType,
		TargetID:        targetID,
		Reason:          res.Reason,
		CustomReason:    res.CustomReason,
		Status:          gqlmodel.ReportStatus(res.Status),
		ReportedContent: r.toGraphReportedContent(ctx, res.ReportedContent),
		CreatedAt:       res.CreatedAt.Format(time.RFC3339),
		UpdatedAt:       res.UpdatedAt.Format(time.RFC3339),
	}
	if res.TargetType == model.TargetPost {
		out.Content = res.PostContent
	}
	if res.ReporterKind == model.ReporterAdministrator {
		out.ReporterKind = gqlmodel.ReporterKindAdministrator
		out.ReporterAdministrator = toGraphAdministrator(reporters.admins[res.ReporterID])
		return out
	}
	out.ReporterKind = gqlmodel.ReporterKindUser
	if u, ok := reporters.users[res.ReporterID]; ok {
		out.Reporter = toGraphUser(u)
	} else {
		out.Reporter = toGraphDeletedUserWithID(res.ReporterID)
	}
	return out
}

// reporterKindOf は通報した人の種類をトークンから決める。
// administrators 表の ID を持つのはロールが "administrator" のトークンだけで、
// "admin" は利用者の表の ID を持つ。
func reporterKindOf(role string) model.ReporterKind {
	if role == "administrator" {
		return model.ReporterAdministrator
	}
	return model.ReporterUser
}

// toGraphReportedContent は通報時点の内容を管理者向けの形にする。
// 添付の URL だけは表示の時点で組む（署名付き URL は期限が切れるので保存できない）。
func (r *Resolver) toGraphReportedContent(ctx context.Context, m *model.ReportedContent) *gqlmodel.ReportedContent {
	if m == nil {
		return nil
	}
	m = r.withThreadParent(ctx, m)
	media := make([]*gqlmodel.Media, 0, len(m.Media))
	for _, item := range m.Media {
		media = append(media, toGraphMedia(&model.Media{
			ID:          item.ID,
			StorageKey:  item.StorageKey,
			ContentType: item.ContentType,
			Width:       item.Width,
			Height:      item.Height,
			CreatedAt:   item.CreatedAt,
		}, r.messageMediaURL(item.StorageKey)))
	}
	out := &gqlmodel.ReportedContent{
		RoomID:      encodeGraphID("room", m.RoomID),
		RoomType:    m.RoomType,
		RoomName:    m.RoomName,
		ThreadTitle: m.ThreadTitle,
		AuthorName:  m.AuthorName,
		Content:     m.Content,
		Media:       media,
		Video:       toGraphReportedVideo(m.Video),
		ParentBody:  m.ParentBody,
		PollOptions: append([]string{}, m.PollOptions...),
		StampID:     m.StampID,
		Addenda:     append([]string{}, m.Addenda...),
		CreatedAt:   m.CreatedAt.Format(timeFormat),
		UpdatedAt:   m.UpdatedAt.Format(timeFormat),
	}
	if m.AuthorID != nil {
		authorID := encodeGraphID("user", *m.AuthorID)
		out.AuthorID = &authorID
	}
	if m.AuthorAccountID != "" {
		out.AuthorAccountID = &m.AuthorAccountID
	}
	if out.AuthorName == "" {
		out.AuthorName = deletedAccountDisplayName
	}
	return out
}

// withThreadParent は、スレッドと親を分けて写す前の通報を、今のルームから読み替える。
//
// 以前はスレッドの中のメッセージを通報すると、場所としてスレッドのルームと題名だけを写していたので、
// どこの授業・コミュニティのスレッドなのかが分からなかった。写したルームが今もスレッドとして
// 残っていれば、題名は通報時点のまま、場所を親に置き換える。スレッドが消えていれば元のまま返す。
func (r *Resolver) withThreadParent(ctx context.Context, m *model.ReportedContent) *model.ReportedContent {
	if m.ThreadTitle != nil || (m.RoomType != model.RoomTypeCommunity && m.RoomType != model.RoomTypeCourse) || r.GetRoomUseCase == nil {
		return m
	}
	room, err := r.GetRoomUseCase.Execute(ctx, m.RoomID)
	if err != nil || room.ParentRoomID == nil {
		return m
	}
	parent, err := r.GetRoomUseCase.Execute(ctx, *room.ParentRoomID)
	if err != nil {
		return m
	}
	out := *m
	threadRoomID, threadTitle := room.ID, m.RoomName
	out.ThreadRoomID, out.ThreadTitle = &threadRoomID, &threadTitle
	out.RoomID, out.RoomType, out.RoomName = parent.ID, parent.Type, parent.Name
	return &out
}

func (r *queryResolver) buildProfile(ctx context.Context, u *model.User) (*gqlmodel.Profile, error) {
	p, err := r.GetProfileUseCase.Execute(ctx, u.ID)
	if err != nil {
		return nil, err
	}

	return toGraphProfile(u, p, r.avatarURLFor(p)), nil
}

func (r *queryResolver) favoriteUsersToGQL(ctx context.Context, favs []*model.FavoriteUser) ([]*gqlmodel.User, error) {
	ids := make([]int64, 0, len(favs))
	for _, f := range favs {
		ids = append(ids, f.FavoriteUserID)
	}
	users, err := r.GetUsersByIDsUseCase.Execute(ctx, ids)
	if err != nil {
		return nil, err
	}
	userMap := make(map[int64]*model.User, len(users))
	for _, u := range users {
		userMap[u.ID] = u
	}
	result := make([]*gqlmodel.User, 0, len(favs))
	for _, f := range favs {
		if u, ok := userMap[f.FavoriteUserID]; ok {
			result = append(result, toGraphUser(u))
		}
	}
	return result, nil
}

func (r *queryResolver) followersToGQL(ctx context.Context, followers []*model.FavoriteUser) ([]*gqlmodel.User, error) {
	ids := make([]int64, 0, len(followers))
	for _, f := range followers {
		ids = append(ids, f.UserID)
	}
	users, err := r.GetUsersByIDsUseCase.Execute(ctx, ids)
	if err != nil {
		return nil, err
	}
	userMap := make(map[int64]*model.User, len(users))
	for _, u := range users {
		userMap[u.ID] = u
	}
	result := make([]*gqlmodel.User, 0, len(followers))
	for _, f := range followers {
		if u, ok := userMap[f.UserID]; ok {
			result = append(result, toGraphUser(u))
		}
	}
	return result, nil
}

func (r *queryResolver) blockedUsersToGQL(ctx context.Context, blockers []*model.Blocker) ([]*gqlmodel.User, error) {
	ids := make([]int64, 0, len(blockers))
	for _, b := range blockers {
		ids = append(ids, b.BlockedUserID)
	}
	users, err := r.GetUsersByIDsUseCase.Execute(ctx, ids)
	if err != nil {
		return nil, err
	}
	userMap := make(map[int64]*model.User, len(users))
	for _, u := range users {
		userMap[u.ID] = u
	}
	result := make([]*gqlmodel.User, 0, len(blockers))
	for _, b := range blockers {
		if u, ok := userMap[b.BlockedUserID]; ok {
			result = append(result, toGraphUser(u))
		}
	}
	return result, nil
}

// toNullableInt32 は nil を保ったまま int を GraphQL の Int（*int32）へ変換する。
func toNullableInt32(v *int) *int32 {
	if v == nil {
		return nil
	}
	converted := int32(*v)
	return &converted
}

// toNullableInt は GraphQL の Int（*int32）を nil を保ったまま int へ変換する。
// 妥当でない申告は捨てて nil にし、寸法未取得と同じ扱いに落とす。
func toNullableInt(v *int32) *int {
	if v == nil || !model.ValidImageDimension(int(*v)) {
		return nil
	}
	converted := int(*v)
	return &converted
}

// notificationTargetMessage resolves the Notification/NotificationGroup targetMessage
// field: the chat message a reply notification points at. 削除済み・対象が
// メッセージ以外・いま読む権限が無いなら nil を返す。
//
// 通知に対象メッセージのIDが載っているからといって、本文を返してよい理由にはならない。
// 通知は配信時点の権限で作られるので、受け取ってから退出・キックされた利用者の手元にも
// 残る。ここで権限を見ないと、messages クエリなら拒否される本文を、通知の targetMessage
// という別の口から取り出せてしまう。権限判定は messages クエリと同じ
// requireRoomReadAccess（ChatAccess.EnsureReadAccess）を通し、判定を二重に書かない。
//
// 読めないことと消えたことを言い分けない（どちらも nil）。言い分けると「その部屋に
// そのメッセージが在る」ことだけが通知の受け手に伝わってしまう。
func (r *Resolver) notificationTargetMessage(ctx context.Context, targetType *string, targetID *string) (*gqlmodel.Message, error) {
	if targetType == nil || *targetType != notificationTargetTypeMessage || targetID == nil {
		return nil, nil
	}
	numericID, err := decodeGraphID(ctx, "message", *targetID)
	if err != nil {
		return nil, nil
	}
	msg, err := dataloader.For(ctx).MessageLoader.Load(ctx, numericID)
	if err != nil || msg == nil {
		return nil, nil
	}
	if _, err := r.requireRoomReadAccess(ctx, msg.RoomID); err != nil {
		// 退出・キックのあとに古い通知を開いただけ、というのが通常の経路なので
		// Error では残さない（DB障害も同じ枝に入るが、その場合は
		// EnsureReadAccess の内側が Error を出している）。
		logger.Log.Debug().Err(err).
			Str("component", "chat_resolver").
			Str("lookup", chatLookupNotificationTarget).
			Int64("room_id", msg.RoomID).
			Int64("message_id", msg.ID).
			Msg("hiding a notification target message the caller may no longer read")
		return nil, nil
	}
	return toGraphMessage(msg), nil
}

// notificationTargetQuestion は追記の通知の遷移先の質問を引く。削除済み・読めない授業は nil。
func (r *Resolver) notificationTargetQuestion(ctx context.Context, targetType *string, targetID *string) (*gqlmodel.Question, error) {
	if targetType == nil || *targetType != notificationTargetTypeQuestion || targetID == nil {
		return nil, nil
	}
	numericID, err := decodeGraphID(ctx, "question", *targetID)
	if err != nil {
		return nil, nil
	}
	q, err := r.GetQuestionByIDUseCase.Execute(ctx, numericID)
	if err != nil || q == nil {
		return nil, nil
	}
	if _, err := r.requireRoomReadAccess(ctx, q.RoomID); err != nil {
		return nil, nil
	}
	return toGraphQuestion(q), nil
}

// resolveMentions は本文中のメンション（保存済み）を GraphQL の Mention に変換する。
// メンション先のユーザーは DataLoader 経由でまとめて引く。
// 退会済みなどでユーザーを引けなかったメンションは黙って落とす
// （表示側はそのメンションを通常テキストとして描画する）。
//
// ループの中で Load を1件ずつ呼んではいけない。Load はバッチが閉じるまで
// （WithWait ぶん）ブロックするので、1件目の待ちが明けてから2件目のキーが
// 入る、という直列化が起きて「メンション人数 × 待ち時間」かかる。
// LoadAll は全キーを先に同じバッチへ積んでから待つので、何人居ても待ちは1回。
func resolveMentions(ctx context.Context, mentions []*model.Mention) ([]*gqlmodel.Mention, error) {
	if len(mentions) == 0 {
		return []*gqlmodel.Mention{}, nil
	}

	userIDs := make([]int64, len(mentions))
	for i, m := range mentions {
		userIDs[i] = m.UserID
	}

	users, err := dataloader.For(ctx).UserLoader.LoadAll(ctx, userIDs)
	if err != nil {
		// LoadAll は同じ失敗を人数分束ねて返すので、1件ずつ Load していた頃と
		// 同じ文言になるよう先頭の1件だけ返す。
		return nil, dataloader.FirstError(err)
	}

	result := make([]*gqlmodel.Mention, 0, len(mentions))
	for i, m := range mentions {
		if users[i] == nil {
			continue
		}
		result = append(result, &gqlmodel.Mention{
			User: toGraphUser(users[i]),
			Text: m.Text,
		})
	}
	return result, nil
}
