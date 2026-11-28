package graph

import (
	"context"

	"github.com/Cityboypenguin/SPACE-server/internal/apperr"
)

func (r *Resolver) ensureTimetableEnabled(ctx context.Context) error {
	claims, err := requireAuth(ctx)
	if err != nil {
		return err
	}
	if isAdminRole(claims.Role) {
		return nil
	}

	enabled, err := r.ManageSystemSettingUsecase.IsTimetableEnabled(ctx)
	if err != nil {
		return err
	}
	if !enabled {
		return apperr.Forbidden("時間割はメンテナンス中のため、この操作はできません。")
	}
	return nil
}
