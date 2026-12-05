package graph

import (
	"time"

	"github.com/Cityboypenguin/SPACE-server/graph/model"
	moderationusecase "github.com/Cityboypenguin/SPACE-server/usecase/moderation"
)

func toGraphModerationStatus(st moderationusecase.AdminStatus) *model.ModerationStatus {
	out := &model.ModerationStatus{Configured: st.Configured, Reachable: st.Reachable, Kinds: []*model.ModerationKindStatus{}}
	if st.ModelVersion != "" {
		v := st.ModelVersion
		out.ModelVersion = &v
	}
	for _, k := range st.Kinds {
		ks := &model.ModerationKindStatus{
			Kind:           model.ModerationMediaKind(k.Kind),
			Enabled:        k.Enabled,
			Ready:          k.Ready,
			ScannedLast24h: int32(k.Scanned),
			GaveUp:         int32(k.GaveUp),
		}
		if !k.LastScannedAt.IsZero() {
			s := k.LastScannedAt.UTC().Format(time.RFC3339)
			ks.LastScannedAt = &s
		}
		out.Kinds = append(out.Kinds, ks)
	}
	return out
}
