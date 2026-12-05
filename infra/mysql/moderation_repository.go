package mysql

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/Cityboypenguin/SPACE-server/model"
	"github.com/Cityboypenguin/SPACE-server/repository"
)

var _ repository.ModerationRepository = &MySQLModerationRepository{}

type MySQLModerationRepository struct {
	DB *sql.DB
}

func NewMySQLModerationRepository(db *sql.DB) *MySQLModerationRepository {
	return &MySQLModerationRepository{DB: db}
}

func (r *MySQLModerationRepository) ListModerationPolicies(ctx context.Context) ([]model.ModerationPolicy, error) {
	rows, err := r.DB.QueryContext(ctx, `
		SELECT media_kind, category, mode, notify_threshold, hold_threshold, auto_threshold,
		       min_frames, daily_notify_limit, updated_at
		FROM moderation_policies ORDER BY media_kind, category`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.ModerationPolicy
	for rows.Next() {
		var (
			p         model.ModerationPolicy
			kind      string
			mode      string
			auto      sql.NullFloat64
			updatedAt int64
		)
		if err := rows.Scan(&kind, &p.Category, &mode, &p.NotifyThreshold, &p.HoldThreshold, &auto,
			&p.MinFrames, &p.DailyNotifyLimit, &updatedAt); err != nil {
			return nil, err
		}
		p.MediaKind = model.ModerationMediaKind(kind)
		p.Mode = model.ModerationMode(mode)
		if auto.Valid {
			v := auto.Float64
			p.AutoThreshold = &v
		}
		p.UpdatedAt = time.Unix(updatedAt, 0)
		out = append(out, p)
	}
	return out, rows.Err()
}

// 判定を待っているものの選び方。
//
// 場所の分け方と DM の除き方は管理画面の一覧（media_catalog_repository.go）と同じにする
// （courseRoom・communityRoom・catalogMessageRoomJoins を共有する）。一覧と違い、名前や通報の
// 件数は要らないので列を絞り、まだ判定していないものだけを各 SELECT の中で絞る
// （外で絞ると、全部を集めてからになる）。
const moderationNotScanned = ` AND NOT EXISTS (
	SELECT 1 FROM moderation_scans s
	WHERE s.media_id = md.id AND s.model_version = ?
	  AND (s.status = 'done' OR s.attempts >= ? OR s.next_attempt_at > ?))`

func moderationSelect(placement model.MediaPlacement, target, thumbnail, from, where string) string {
	return `SELECT '` + string(placement) + `' AS placement, ` + target + ` AS target_id, md.id AS id, ` +
		`md.storage_key AS storage_key, md.content_type AS content_type, ` + thumbnail + ` AS thumbnail_key, ` +
		`COALESCE(s0.attempts, 0) AS attempts, md.created_at AS created_at ` +
		from + `
		LEFT JOIN moderation_scans s0 ON s0.media_id = md.id AND s0.model_version = ? AND s0.status = 'failed'
		WHERE ` + where + moderationNotScanned
}

// moderationImageTypes は判定できる画像の形式（usecase/moderation の ImageFrames と同じ）。
// SVG は絵に描かないと判定できないので、今は対象にしない（docs/content-moderation.md の限界）。
const moderationImageTypes = `('image/jpeg', 'image/png', 'image/gif', 'image/webp')`

var moderationImageSelects = []string{
	moderationSelect(model.MediaPlacementPost, `p.id`, `''`,
		`FROM post_media link JOIN posts p ON p.id = link.post_id JOIN media md ON md.id = link.media_id`,
		`p.deleted_at IS NULL AND md.content_type IN `+moderationImageTypes),
	moderationSelect(model.MediaPlacementCommunityChat, `m.id`, `''`,
		`FROM message_media link`+catalogMessageRoomJoins+` JOIN media md ON md.id = link.media_id`,
		communityRoom+` AND m.deleted_at IS NULL AND md.content_type IN `+moderationImageTypes),
	moderationSelect(model.MediaPlacementCourseChat, `m.id`, `''`,
		`FROM message_media link`+catalogMessageRoomJoins+` JOIN media md ON md.id = link.media_id`,
		courseRoom+` AND m.deleted_at IS NULL AND md.content_type IN `+moderationImageTypes),
	moderationSelect(model.MediaPlacementQuestion, `q.id`, `''`,
		`FROM question_media link
		JOIN questions q ON q.id = link.question_id
		JOIN rooms r ON r.id = q.room_id
		LEFT JOIN rooms pr ON pr.id = r.parent_room_id
		JOIN media md ON md.id = link.media_id`,
		courseRoom+` AND md.content_type IN `+moderationImageTypes),
	moderationSelect(model.MediaPlacementAnswer, `a.id`, `''`,
		`FROM answer_media link
		JOIN answers a ON a.id = link.answer_id
		JOIN questions q ON q.id = a.question_id
		JOIN rooms r ON r.id = q.room_id
		LEFT JOIN rooms pr ON pr.id = r.parent_room_id
		JOIN media md ON md.id = link.media_id`,
		courseRoom+` AND md.content_type IN `+moderationImageTypes),
	moderationSelect(model.MediaPlacementProfileAvatar, `pf.user_id`, `''`,
		`FROM profiles pf JOIN media md ON md.id = pf.avatar_media_id`,
		`md.content_type IN `+moderationImageTypes),
	moderationSelect(model.MediaPlacementCommunityIcon, `cm.id`, `''`,
		`FROM communities cm JOIN media md ON md.id = cm.avatar_media_id`,
		`md.content_type IN `+moderationImageTypes),
}

const moderationVideoReady = ` AND va.processing_state = 'ready' AND va.removed_at IS NULL AND va.purged_at IS NULL`

var moderationVideoSelects = []string{
	moderationSelect(model.MediaPlacementPost, `p.id`, `va.thumbnail_key`,
		`FROM post_videos link JOIN posts p ON p.id = link.post_id JOIN media md ON md.id = link.media_id
		JOIN video_assets va ON va.media_id = md.id`,
		`p.deleted_at IS NULL`+moderationVideoReady),
	moderationSelect(model.MediaPlacementCommunityChat, `m.id`, `va.thumbnail_key`,
		`FROM message_videos link`+catalogMessageRoomJoins+`
		JOIN media md ON md.id = link.media_id JOIN video_assets va ON va.media_id = md.id`,
		communityRoom+` AND m.deleted_at IS NULL`+moderationVideoReady),
	moderationSelect(model.MediaPlacementCourseChat, `m.id`, `va.thumbnail_key`,
		`FROM message_videos link`+catalogMessageRoomJoins+`
		JOIN media md ON md.id = link.media_id JOIN video_assets va ON va.media_id = md.id`,
		courseRoom+` AND m.deleted_at IS NULL`+moderationVideoReady),
}

func (r *MySQLModerationRepository) ListModerationCandidates(ctx context.Context, kind model.ModerationMediaKind, modelVersion string, now time.Time, maxAttempts, limit int) ([]model.ModerationCandidate, error) {
	var selects []string
	switch kind {
	case model.ModerationImage:
		selects = moderationImageSelects
	case model.ModerationVideo:
		selects = moderationVideoSelects
	default:
		return nil, fmt.Errorf("unknown moderation media kind: %s", kind)
	}
	var args []any
	for range selects {
		// LEFT JOIN の版、NOT EXISTS の版・回数・時刻の順。
		args = append(args, modelVersion, modelVersion, maxAttempts, now.Unix())
	}
	args = append(args, limit)
	// 同じ media が2つの場所に付くこと（同じ画像をアバターと投稿に使うなど）は無い作りだが、
	// もしあっても二重に判定しないよう、外で media ごとに1件にする。
	rows, err := r.DB.QueryContext(ctx, `
		SELECT MIN(placement), MIN(target_id), id, MIN(storage_key), MIN(content_type), MIN(thumbnail_key),
		       MAX(attempts), MAX(created_at) AS created_at
		FROM (`+strings.Join(selects, " UNION ALL ")+`) t
		GROUP BY id
		ORDER BY created_at DESC, id DESC
		LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.ModerationCandidate
	for rows.Next() {
		var (
			c         model.ModerationCandidate
			placement string
			createdAt int64
		)
		if err := rows.Scan(&placement, &c.TargetID, &c.MediaID, &c.StorageKey, &c.ContentType, &c.ThumbnailKey,
			&c.Attempts, &createdAt); err != nil {
			return nil, err
		}
		c.Kind = kind
		c.Placement = model.MediaPlacement(placement)
		out = append(out, c)
	}
	return out, rows.Err()
}

func (r *MySQLModerationRepository) SaveModerationScan(ctx context.Context, scan model.ModerationScan, frames []model.ModerationFrame, now time.Time) error {
	doc := map[string]any{"scores": scan.Summary.Scores, "detail": scan.Summary.Detail}
	if len(scan.Classifiers) > 0 {
		doc["classifiers"] = scan.Classifiers // どの重みの点数か（学び直した後に比べるため）
	}
	scores, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	over, err := json.Marshal(scan.Summary.FramesOver)
	if err != nil {
		return err
	}
	top, err := json.Marshal(scan.Summary.TopFrame)
	if err != nil {
		return err
	}
	tx, err := r.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // Commit の後は何もしない
	c := scan.Candidate
	var category sql.NullString
	if scan.Outcome.Category != "" {
		category = sql.NullString{String: scan.Outcome.Category, Valid: true}
	}
	var mode sql.NullString
	if scan.Outcome.Mode != "" {
		mode = sql.NullString{String: string(scan.Outcome.Mode), Valid: true}
	}
	// 失敗の記録があれば上書きする（回数は残す）。
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO moderation_scans
		  (media_id, media_kind, placement, target_id, model_version, status, attempts,
		   scores, frames_over, top_frame, frame_count, action, action_category, effective_mode, took_ms,
		   created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, 'done', 0, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON DUPLICATE KEY UPDATE
		  status = 'done', next_attempt_at = NULL, last_error = NULL,
		  placement = VALUES(placement), target_id = VALUES(target_id),
		  scores = VALUES(scores), frames_over = VALUES(frames_over), top_frame = VALUES(top_frame),
		  frame_count = VALUES(frame_count), action = VALUES(action), action_category = VALUES(action_category),
		  effective_mode = VALUES(effective_mode), took_ms = VALUES(took_ms), updated_at = VALUES(updated_at)`,
		c.MediaID, string(c.Kind), string(c.Placement), c.TargetID, scan.ModelVersion,
		scores, over, top, scan.FrameCount, string(scan.Outcome.Action), category, mode,
		scan.Took.Milliseconds(), now.Unix(), now.Unix()); err != nil {
		return err
	}
	var scanID int64
	if err := tx.QueryRowContext(ctx, `SELECT id FROM moderation_scans WHERE media_id = ? AND model_version = ?`,
		c.MediaID, scan.ModelVersion).Scan(&scanID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM moderation_scan_frames WHERE scan_id = ?`, scanID); err != nil {
		return err
	}
	if len(frames) > 0 {
		var (
			ph   []string
			args []any
		)
		for _, f := range frames {
			fs, err := json.Marshal(map[string]any{"scores": f.Scores, "detail": f.Detail})
			if err != nil {
				return err
			}
			var emb any
			if len(f.Embedding) > 0 {
				emb = f.Embedding
			}
			ph = append(ph, `(?, ?, ?, ?, ?, ?)`)
			args = append(args, scanID, f.FrameNo, fs, f.PDQ, f.PDQQuality, emb)
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO moderation_scan_frames (scan_id, frame_no, scores, pdq, pdq_quality, embedding)
			VALUES `+strings.Join(ph, ", "), args...); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (r *MySQLModerationRepository) RecordModerationFailure(ctx context.Context, c model.ModerationCandidate, modelVersion, message string, now, nextAttempt time.Time) error {
	if len(message) > 255 {
		message = message[:255]
	}
	_, err := r.DB.ExecContext(ctx, `
		INSERT INTO moderation_scans
		  (media_id, media_kind, placement, target_id, model_version, status, attempts, next_attempt_at, last_error,
		   created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, 'failed', 1, ?, ?, ?, ?)
		ON DUPLICATE KEY UPDATE
		  attempts = IF(status = 'failed', attempts + 1, attempts),
		  next_attempt_at = IF(status = 'failed', VALUES(next_attempt_at), next_attempt_at),
		  last_error = IF(status = 'failed', VALUES(last_error), last_error),
		  updated_at = VALUES(updated_at)`,
		c.MediaID, string(c.Kind), string(c.Placement), c.TargetID, modelVersion,
		nextAttempt.Unix(), message, now.Unix(), now.Unix())
	return err
}

func (r *MySQLModerationRepository) ModerationActivity(ctx context.Context, since time.Time, maxAttempts int) (map[model.ModerationMediaKind]model.ModerationActivity, error) {
	rows, err := r.DB.QueryContext(ctx, `
		SELECT media_kind,
		       COALESCE(SUM(status = 'done' AND updated_at >= ?), 0),
		       COALESCE(SUM(status = 'failed' AND attempts >= ?), 0),
		       COALESCE(MAX(CASE WHEN status = 'done' THEN updated_at END), 0)
		FROM moderation_scans
		GROUP BY media_kind`, since.Unix(), maxAttempts)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[model.ModerationMediaKind]model.ModerationActivity{}
	for rows.Next() {
		var (
			kind     string
			a        model.ModerationActivity
			lastUnix int64
		)
		if err := rows.Scan(&kind, &a.Scanned, &a.GaveUp, &lastUnix); err != nil {
			return nil, err
		}
		if lastUnix > 0 {
			a.LastScannedAt = time.Unix(lastUnix, 0)
		}
		out[model.ModerationMediaKind(kind)] = a
	}
	return out, rows.Err()
}
