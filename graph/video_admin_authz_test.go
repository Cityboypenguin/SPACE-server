package graph

import (
	"context"
	"testing"

	"github.com/Cityboypenguin/SPACE-server/internal/apperr"
	"github.com/Cityboypenguin/SPACE-server/internal/auth"
)

// 管理者用の動画の操作は、動画IDの中身より先に管理者かどうかで拒否する。
// ID の解釈が先に動くと、一般ユーザーに「invalid video id」が返り、拒否の理由が
// 権限なのかIDなのか分からなくなる（SEC-023）。VideoService は nil のまま
// ――権限の確認が先に働くので、サービスには届かない。
func TestAdminVideoResolvers_RefuseNonAdminsBeforeLookingAtInput(t *testing.T) {
	r := &Resolver{}
	user := auth.WithClaims(context.Background(), &auth.Claims{ID: 1, Role: "user"})
	for name, ctx := range map[string]context.Context{"user": user, "anonymous": context.Background()} {
		for _, id := range []string{"not-an-id", "", encodeGraphID(videoIDKind, 1)} {
			if _, err := (&mutationResolver{r}).AdminRemoveVideo(ctx, id); err == nil || apperr.CodeOf(err) == apperr.CodeInvalidInput || err.Error() == "invalid video id" {
				t.Errorf("%s/adminRemoveVideo(%q): err = %v, want a permission error", name, id, err)
			}
		}
		if _, err := (&mutationResolver{r}).AdminUpdateVideoRetention(ctx, 30, 0); err == nil {
			t.Errorf("%s/adminUpdateVideoRetention: no error", name)
		}
		if _, err := (&mutationResolver{r}).AdminSetVideoSuspended(ctx, true); err == nil {
			t.Errorf("%s/adminSetVideoSuspended: no error", name)
		}
		if _, err := (&queryResolver{r}).AdminVideoStorageStats(ctx); err == nil {
			t.Errorf("%s/adminVideoStorageStats: no error", name)
		}
	}
	if _, err := (&mutationResolver{r}).AdminRemoveVideo(user, "not-an-id"); apperr.CodeOf(err) != apperr.CodeForbidden {
		t.Errorf("user with a bad id: code = %v, want forbidden", apperr.CodeOf(err))
	}
}
