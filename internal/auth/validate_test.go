package auth

import (
	"context"
	"testing"

	"github.com/Cityboypenguin/SPACE-server/model"
	"github.com/Cityboypenguin/SPACE-server/repository"
)

type testRevokedTokens struct {
	repository.RevokedTokenRepository
}

func (*testRevokedTokens) IsRevoked(context.Context, string) (bool, error) { return false, nil }

type testUsers struct {
	repository.UserRepository
	user    *model.User
	version int64
}

func (r *testUsers) GetUserByID(context.Context, int64) (*model.User, error) { return r.user, nil }
func (r *testUsers) GetCredentialsVersionByID(context.Context, int64) (int64, error) {
	return r.version, nil
}

type testAdministrators struct {
	repository.AdministratorRepository
	admin *model.Administrator
}

func (r *testAdministrators) GetAdministratorByID(context.Context, int64) (*model.Administrator, error) {
	return r.admin, nil
}

func TestAccessTokenRejectsDeletedAdministrator(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-signing-secret")
	token, err := GenerateAccessToken(7, "administrator")
	if err != nil {
		t.Fatal(err)
	}
	admins := &testAdministrators{admin: &model.Administrator{ID: 7}}
	if _, err := ValidateAndVerifyToken(context.Background(), token, &testRevokedTokens{}, &testUsers{}, admins); err != nil {
		t.Fatalf("existing administrator rejected: %v", err)
	}
	admins.admin = nil
	if _, err := ValidateAndVerifyToken(context.Background(), token, &testRevokedTokens{}, &testUsers{}, admins); err == nil {
		t.Fatal("deleted administrator's access token remained valid")
	}
}

func TestAccessTokenRejectsPreviousCredentialsVersion(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-signing-secret")
	users := &testUsers{user: &model.User{ID: 7, Status: model.UserStatusActive}, version: 0}
	token, err := GenerateUserAccessToken(7, "user", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ValidateAndVerifyToken(context.Background(), token, &testRevokedTokens{}, users, &testAdministrators{}); err != nil {
		t.Fatalf("current token rejected: %v", err)
	}
	users.version = 1
	if _, err := ValidateAndVerifyToken(context.Background(), token, &testRevokedTokens{}, users, &testAdministrators{}); err == nil {
		t.Fatal("old token remained valid after credentials changed")
	}
	legacyToken, err := GenerateAccessToken(7, "user")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ValidateAndVerifyToken(context.Background(), legacyToken, &testRevokedTokens{}, users, &testAdministrators{}); err == nil {
		t.Fatal("legacy token without a credentials version remained valid")
	}
}

func TestTokensHaveUniqueJWTIDs(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-signing-secret")
	seen := make(map[string]bool)
	for i := 0; i < 32; i++ {
		token, err := GenerateUserAccessToken(7, "user", 0)
		if err != nil {
			t.Fatal(err)
		}
		claims, err := ValidateAccessToken(token)
		if err != nil {
			t.Fatal(err)
		}
		if claims.RegisteredClaims.ID == "" || seen[claims.RegisteredClaims.ID] {
			t.Fatal("JWT ID is empty or repeated")
		}
		seen[claims.RegisteredClaims.ID] = true
	}
}

// 管理者のトークンは ctx に載ると ID が 0 になり、番号は AdministratorID へ移る。
// administrators 表と users 表は番号が重なるので、ID のままだと同じ番号の利用者として
// 扱われてしまう。
func TestAdministratorClaimsDoNotCarryAUserID(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-signing-secret")
	token, err := GenerateAccessToken(7, RoleAdministrator)
	if err != nil {
		t.Fatal(err)
	}
	admins := &testAdministrators{admin: &model.Administrator{ID: 7}}
	claims, err := ValidateAndVerifyToken(context.Background(), token, &testRevokedTokens{}, &testUsers{}, admins)
	if err != nil {
		t.Fatal(err)
	}
	if claims.ID != 0 || claims.AdministratorID != 7 || claims.ActorID() != 7 {
		t.Fatalf("validated claims: ID %d, AdministratorID %d", claims.ID, claims.AdministratorID)
	}

	// WithClaims は何度通しても同じ形になり、ctx に直接載せた claims も同じ形になる。
	for _, in := range []*Claims{claims, {ID: 7, Role: RoleAdministrator}} {
		got, _ := ClaimsFromContext(WithClaims(context.Background(), in))
		if got.ID != 0 || got.AdministratorID != 7 {
			t.Fatalf("claims in ctx: ID %d, AdministratorID %d", got.ID, got.AdministratorID)
		}
	}
	// 呼び出し側が持っている claims は書き換えない。
	raw := &Claims{ID: 7, Role: RoleAdministrator}
	WithClaims(context.Background(), raw)
	if raw.ID != 7 {
		t.Fatal("WithClaims modified the caller's claims")
	}

	// 利用者（管理権限つきの "admin" も）は users 表の ID のまま。
	for _, role := range []string{"user", "admin"} {
		got, _ := ClaimsFromContext(WithClaims(context.Background(), &Claims{ID: 7, Role: role}))
		if got.ID != 7 || got.AdministratorID != 0 || got.ActorID() != 7 {
			t.Fatalf("%s claims in ctx: ID %d, AdministratorID %d", role, got.ID, got.AdministratorID)
		}
	}
}
