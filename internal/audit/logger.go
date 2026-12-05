package audit

import (
	"context"
	"time"

	"github.com/Cityboypenguin/SPACE-server/internal/auth"
	"github.com/Cityboypenguin/SPACE-server/internal/clientip"
	"github.com/Cityboypenguin/SPACE-server/internal/logger"
	"github.com/rs/zerolog"
)

// WithActor enriches a zerolog event with actor identity fields from the request context.
func WithActor(ev *zerolog.Event, ctx context.Context) *zerolog.Event {
	if claims, ok := auth.ClaimsFromContext(ctx); ok {
		// 管理者は administrators 表の ID を残す。actor_role で表を見分ける。
		return ev.Int64("actor_id", claims.ActorID()).Str("actor_role", claims.Role)
	}
	return ev.Str("actor_id", "anonymous").Str("actor_role", "anonymous")
}

func LogDenied(ctx context.Context, action string, target string, targetID int64, reason string) {
	WithActor(logger.Log.Warn().
		Str("event", "audit_denied").
		Str("action", action).
		Str("target", target).
		Int64("target_id", targetID).
		Str("reason", reason), ctx).Send()
}

// LogMessageDeleted records a successful message deletion for later audit review:
// who deleted it (via WithActor), when (log timestamp), and which message/room.
func LogMessageDeleted(ctx context.Context, roomID int64, messageID int64) {
	WithActor(logger.Log.Info().
		Str("event", "message_deleted").
		Int64("room_id", roomID).
		Int64("message_id", messageID), ctx).Send()
}

// LogThreadDeleted records an administrator deleting a chat thread together with all of its messages.
func LogThreadDeleted(ctx context.Context, parentRoomID int64, threadRoomID int64) {
	WithActor(logger.Log.Info().
		Str("event", "chat_thread_deleted").
		Int64("parent_room_id", parentRoomID).
		Int64("thread_room_id", threadRoomID), ctx).Send()
}

// LogCourseChatImageDeleted records an administrator deleting an image from the course chat
// (message / question / answer attachment): who (via WithActor), which media, and where it was attached.
func LogCourseChatImageDeleted(ctx context.Context, mediaID int64, source string, targetID int64, uploaderID int64, removedKey string) {
	WithActor(logger.Log.Info().
		Str("event", "course_chat_image_deleted").
		Int64("media_id", mediaID).
		Str("source", source).
		Int64("target_id", targetID).
		Int64("uploader_id", uploaderID).
		Str("removed_key", removedKey), ctx).Send()
}

// LogCourseChatImageRestored records an administrator putting a removed image back.
func LogCourseChatImageRestored(ctx context.Context, mediaID int64, source string, targetID int64) {
	WithActor(logger.Log.Info().
		Str("event", "course_chat_image_restored").
		Int64("media_id", mediaID).
		Str("source", source).
		Int64("target_id", targetID), ctx).Send()
}

// LogAddendumDeleted records an administrator deleting one addendum of a question or an answer.
func LogAddendumDeleted(ctx context.Context, kind string, addendumID int64, targetID int64) {
	WithActor(logger.Log.Info().
		Str("event", "addendum_deleted").
		Str("kind", kind).
		Int64("addendum_id", addendumID).
		Int64("target_id", targetID), ctx).Send()
}

func LogProbe(ctx context.Context, action string, target string, suppliedID string, reason string) {
	WithActor(logger.Log.Warn().
		Str("event", "audit_probe").
		Str("action", action).
		Str("target", target).
		Str("supplied_id", suppliedID).
		Str("reason", reason), ctx).Send()
}

// LogStampSaved retains the editable values so later changes do not erase the audit record.
func LogStampSaved(ctx context.Context, id string, version int64, before, after map[string]any) {
	WithActor(logger.Log.Info().Str("event", "chat_stamp_saved").Str("stamp_id", id).Int64("version", version).Interface("before", before).Interface("after", after), ctx).Send()
}

func LogStampsReordered(ctx context.Context, reaction bool, ids []string) {
	WithActor(logger.Log.Info().Str("event", "chat_stamps_reordered").Bool("reaction", reaction).Strs("ids", ids), ctx).Send()
}

// LogVideoPlaybackIssued records that someone was given a playback URL for a video.
//
// 再生用URLは署名だけで読めるので、抜き出して外へ流されたときに「誰が、いつ、どこから
// 取ったか」を後から絞り込めるよう、発行のたびに残す（集計の video_daily_stats は
// 日ごとの合計しか持たない）。parentKind は "post" / "message" / "report"。
func LogVideoPlaybackIssued(ctx context.Context, mediaID int64, parentKind string, parentID int64, expiresAt time.Time) {
	WithActor(logger.Log.Info().
		Str("event", "video_playback_issued").
		Int64("media_id", mediaID).
		Str("parent_kind", parentKind).
		Int64("parent_id", parentID).
		Str("ip", clientip.FromContext(ctx)).
		Time("url_expires_at", expiresAt), ctx).Send()
}

// LogModerationSwitched records an administrator starting or stopping AI moderation for videos or images.
func LogModerationSwitched(ctx context.Context, kind string, enabled bool) {
	WithActor(logger.Log.Info().
		Str("event", "moderation_switched").
		Str("kind", kind).
		Bool("enabled", enabled), ctx).Send()
}
