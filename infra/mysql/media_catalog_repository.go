package mysql

import (
	"context"
	"database/sql"
	"strconv"
	"strings"
	"time"

	"github.com/Cityboypenguin/SPACE-server/model"
	"github.com/Cityboypenguin/SPACE-server/repository"
)

var _ repository.MediaCatalogRepository = &MySQLMediaCatalogRepository{}

type MySQLMediaCatalogRepository struct {
	DB *sql.DB
}

func NewMySQLMediaCatalogRepository(db *sql.DB) repository.MediaCatalogRepository {
	return &MySQLMediaCatalogRepository{DB: db}
}

// 一覧は「使われている場所」ごとの SELECT を UNION ALL で束ねる。列の並びはどれも同じ。
// DM の添付は場所として持たないので、ここに来ない（スレッドは親のルームの種類で見る）。
//
// メッセージの場所は、ルームと親のルームの両方が同じ種類のときだけその種類として扱う。
// 種類の違うルームの組み合わせは作られないが、もしあっても DM を取りこぼして出さないため。
const (
	catalogUploaderJoin = `
		LEFT JOIN user_accounts u ON u.user_id = md.uploader_user_id`
	catalogMessageRoomJoins = `
		JOIN messages m ON m.id = link.message_id
		JOIN rooms r ON r.id = m.room_id
		LEFT JOIN rooms pr ON pr.id = r.parent_room_id`
	catalogCourseID   = `(SELECT MIN(co.id) FROM courses co WHERE co.room_id = COALESCE(pr.id, r.id))`
	catalogNoID       = `CAST(NULL AS SIGNED)`
	catalogOutColumns = `placement, target_id, target_deleted,
		id, storage_key, content_type, width, height, created_at, uploader_user_id, uploader_name, uploader_account_id,
		place_name, course_id, community_id`
)

// catalogSelect は1つの場所の SELECT を組み立てる。from は media を md として結合し終えた FROM 句。
func catalogSelect(placement model.MediaPlacement, target, deleted, placeName, courseID, communityID, from, where string) string {
	return `SELECT '` + string(placement) + `' AS placement, ` + target + ` AS target_id, ` + deleted + ` AS target_deleted, ` +
		`md.id AS id, md.storage_key AS storage_key, md.content_type AS content_type, md.width AS width, md.height AS height, ` +
		`md.created_at AS created_at, md.uploader_user_id AS uploader_user_id, ` +
		`COALESCE(u.name, '退会済みの利用者') AS uploader_name, COALESCE(u.account_id, '') AS uploader_account_id, ` +
		placeName + ` AS place_name, ` + courseID + ` AS course_id, ` + communityID + ` AS community_id ` +
		from + catalogUploaderJoin + ` WHERE ` + where
}

const (
	courseRoom    = `r.type = 'course' AND (pr.id IS NULL OR pr.type = 'course')`
	communityRoom = `r.type = 'community' AND (pr.id IS NULL OR pr.type = 'community')`
)

// imageSelects は画像の場所ごとの SELECT。添付の表には画像しか入らないが、念のため content_type でも絞る。
var imageSelects = map[model.MediaPlacement]string{
	model.MediaPlacementPost: catalogSelect(model.MediaPlacementPost, `p.id`, `(p.deleted_at IS NOT NULL)`, `''`, catalogNoID, catalogNoID,
		`FROM post_media link JOIN posts p ON p.id = link.post_id JOIN media md ON md.id = link.media_id`,
		`md.content_type LIKE 'image/%'`),
	model.MediaPlacementCommunityChat: catalogSelect(model.MediaPlacementCommunityChat, `m.id`, `(m.deleted_at IS NOT NULL)`,
		`COALESCE(cm.name, pr.name, r.name)`, catalogNoID, `cm.id`,
		`FROM message_media link`+catalogMessageRoomJoins+`
		LEFT JOIN communities cm ON cm.room_id = COALESCE(pr.id, r.id)
		JOIN media md ON md.id = link.media_id`,
		communityRoom+` AND md.content_type LIKE 'image/%'`),
	model.MediaPlacementCourseChat: catalogSelect(model.MediaPlacementCourseChat, `m.id`, `(m.deleted_at IS NOT NULL)`,
		`COALESCE(pr.name, r.name)`, catalogCourseID, catalogNoID,
		`FROM message_media link`+catalogMessageRoomJoins+`
		JOIN media md ON md.id = link.media_id`,
		courseRoom+` AND md.content_type LIKE 'image/%'`),
	model.MediaPlacementQuestion: catalogSelect(model.MediaPlacementQuestion, `q.id`, `FALSE`,
		`COALESCE(pr.name, r.name)`, catalogCourseID, catalogNoID,
		`FROM question_media link
		JOIN questions q ON q.id = link.question_id
		JOIN rooms r ON r.id = q.room_id
		LEFT JOIN rooms pr ON pr.id = r.parent_room_id
		JOIN media md ON md.id = link.media_id`,
		courseRoom+` AND md.content_type LIKE 'image/%'`),
	model.MediaPlacementAnswer: catalogSelect(model.MediaPlacementAnswer, `a.id`, `FALSE`,
		`COALESCE(pr.name, r.name)`, catalogCourseID, catalogNoID,
		`FROM answer_media link
		JOIN answers a ON a.id = link.answer_id
		JOIN questions q ON q.id = a.question_id
		JOIN rooms r ON r.id = q.room_id
		LEFT JOIN rooms pr ON pr.id = r.parent_room_id
		JOIN media md ON md.id = link.media_id`,
		courseRoom+` AND md.content_type LIKE 'image/%'`),
	model.MediaPlacementProfileAvatar: catalogSelect(model.MediaPlacementProfileAvatar, `pf.user_id`, `FALSE`, `''`, catalogNoID, catalogNoID,
		`FROM profiles pf JOIN media md ON md.id = pf.avatar_media_id`,
		`md.content_type LIKE 'image/%'`),
	model.MediaPlacementCommunityIcon: catalogSelect(model.MediaPlacementCommunityIcon, `cm.id`, `FALSE`, `cm.name`, catalogNoID, `cm.id`,
		`FROM communities cm JOIN media md ON md.id = cm.avatar_media_id`,
		`md.content_type LIKE 'image/%'`),
}

// videoSelects は動画の場所ごとの SELECT。ファイルを消し終えたものは出さない。
var videoSelects = map[model.MediaPlacement]string{
	model.MediaPlacementPost: catalogSelect(model.MediaPlacementPost, `p.id`, `(p.deleted_at IS NOT NULL)`, `''`, catalogNoID, catalogNoID,
		`FROM post_videos link JOIN posts p ON p.id = link.post_id JOIN media md ON md.id = link.media_id
		JOIN video_assets va ON va.media_id = md.id`,
		`va.purged_at IS NULL`),
	model.MediaPlacementCommunityChat: catalogSelect(model.MediaPlacementCommunityChat, `m.id`, `(m.deleted_at IS NOT NULL)`,
		`COALESCE(cm.name, pr.name, r.name)`, catalogNoID, `cm.id`,
		`FROM message_videos link`+catalogMessageRoomJoins+`
		LEFT JOIN communities cm ON cm.room_id = COALESCE(pr.id, r.id)
		JOIN media md ON md.id = link.media_id
		JOIN video_assets va ON va.media_id = md.id`,
		communityRoom+` AND va.purged_at IS NULL`),
	model.MediaPlacementCourseChat: catalogSelect(model.MediaPlacementCourseChat, `m.id`, `(m.deleted_at IS NOT NULL)`,
		`COALESCE(pr.name, r.name)`, catalogCourseID, catalogNoID,
		`FROM message_videos link`+catalogMessageRoomJoins+`
		JOIN media md ON md.id = link.media_id
		JOIN video_assets va ON va.media_id = md.id`,
		courseRoom+` AND va.purged_at IS NULL`),
}

// catalogUnion は filter に合う場所だけを束ねた副問い合わせと、その引数を返す。
// 絞り込みは UNION の中で行う（外で絞ると全件を集めてからになる）。
func catalogUnion(selects map[model.MediaPlacement]string, order []model.MediaPlacement, filter repository.MediaCatalogFilter) (string, []any) {
	var parts []string
	var args []any
	for _, placement := range order {
		sel, ok := selects[placement]
		if !ok || (filter.Placement != nil && *filter.Placement != placement) {
			continue
		}
		if filter.UploaderID != nil {
			sel += ` AND md.uploader_user_id = ?`
			args = append(args, *filter.UploaderID)
		}
		parts = append(parts, sel)
	}
	return strings.Join(parts, " UNION ALL "), args
}

func (r *MySQLMediaCatalogRepository) list(ctx context.Context, union string, args []any, limit, offset int) ([]*model.CatalogMedia, int, error) {
	if union == "" {
		return []*model.CatalogMedia{}, 0, nil
	}
	var total int
	if err := r.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM (`+union+`) t`, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := r.DB.QueryContext(ctx,
		`SELECT `+catalogOutColumns+` FROM (`+union+`) t ORDER BY created_at DESC, id DESC LIMIT ? OFFSET ?`,
		append(append([]any{}, args...), limit, offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	items := []*model.CatalogMedia{}
	for rows.Next() {
		var (
			item                  model.CatalogMedia
			placement             string
			width, height         sql.NullInt64
			createdAt             int64
			courseID, communityID sql.NullInt64
		)
		if err := rows.Scan(&placement, &item.TargetID, &item.TargetDeleted,
			&item.Media.ID, &item.Media.StorageKey, &item.Media.ContentType, &width, &height, &createdAt,
			&item.Uploader.ID, &item.Uploader.Name, &item.Uploader.AccountID,
			&item.PlaceName, &courseID, &communityID); err != nil {
			return nil, 0, err
		}
		item.Placement = model.MediaPlacement(placement)
		item.Media.UploaderUserID = item.Uploader.ID
		item.Media.CreatedAt = time.Unix(createdAt, 0)
		if width.Valid {
			w := int(width.Int64)
			item.Media.Width = &w
		}
		if height.Valid {
			h := int(height.Int64)
			item.Media.Height = &h
		}
		if courseID.Valid {
			id := courseID.Int64
			item.CourseID = &id
		}
		if communityID.Valid {
			id := communityID.Int64
			item.CommunityID = &id
		}
		items = append(items, &item)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	if err := r.fillReportCounts(ctx, items); err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

// fillReportCounts は各項目の付いている先への通報の件数を1回の問い合わせで入れる。
// target_id は文字列で持っているので、文字列で比べる。
func (r *MySQLMediaCatalogRepository) fillReportCounts(ctx context.Context, items []*model.CatalogMedia) error {
	if len(items) == 0 {
		return nil
	}
	type key struct {
		targetType model.ReportTargetType
		targetID   string
	}
	conds := make([]string, 0, len(items))
	args := make([]any, 0, len(items)*2)
	for _, item := range items {
		conds = append(conds, `(target_type = ? AND target_id = ?)`)
		args = append(args, string(item.Placement.ReportTarget()), strconv.FormatInt(item.TargetID, 10))
	}
	rows, err := r.DB.QueryContext(ctx, `SELECT target_type, target_id, COUNT(*) FROM user_reports WHERE `+
		strings.Join(conds, ` OR `)+` GROUP BY target_type, target_id`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	counts := map[key]int{}
	for rows.Next() {
		var (
			targetType, targetID string
			n                    int
		)
		if err := rows.Scan(&targetType, &targetID, &n); err != nil {
			return err
		}
		counts[key{model.ReportTargetType(targetType), targetID}] = n
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, item := range items {
		item.ReportCount = counts[key{item.Placement.ReportTarget(), strconv.FormatInt(item.TargetID, 10)}]
	}
	return nil
}

func (r *MySQLMediaCatalogRepository) ListImages(ctx context.Context, filter repository.MediaCatalogFilter, limit, offset int) ([]*model.CatalogMedia, int, error) {
	union, args := catalogUnion(imageSelects, model.MediaPlacements, filter)
	return r.list(ctx, union, args, limit, offset)
}

func (r *MySQLMediaCatalogRepository) ListVideos(ctx context.Context, filter repository.MediaCatalogFilter, limit, offset int) ([]*model.CatalogMedia, int, error) {
	union, args := catalogUnion(videoSelects, model.VideoPlacements, filter)
	items, total, err := r.list(ctx, union, args, limit, offset)
	if err != nil || len(items) == 0 {
		return items, total, err
	}
	ids := make([]any, len(items))
	for i, item := range items {
		ids[i] = item.Media.ID
	}
	rows, err := r.DB.QueryContext(ctx, `
		SELECT `+videoColumns+`, `+videoParentDeleted+`
		FROM video_assets va
		JOIN media m ON m.id = va.media_id`+videoParentJoins+`
		WHERE va.media_id IN (?`+strings.Repeat(",?", len(ids)-1)+`)`, ids...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	videos := map[int64]*model.Video{}
	for rows.Next() {
		var deleted bool
		v, err := scanVideo(rows, &deleted)
		if err != nil {
			return nil, 0, err
		}
		v.ParentDeleted = deleted
		videos[v.MediaID] = v
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	for _, item := range items {
		item.Video = videos[item.Media.ID]
	}
	return items, total, nil
}
