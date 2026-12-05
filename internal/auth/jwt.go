package auth

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"strconv"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// RoleAdministrator は administrators 表のアカウントのロール。
// "admin" は users 表の利用者に管理権限が付いたもので、別物。
const RoleAdministrator = "administrator"

type Claims struct {
	// ID はトークンに入っている番号。ただし ctx に載った後（WithClaims を通った後）は
	// 常に users 表の ID で、管理者（RoleAdministrator）なら 0 になる。
	// administrators 表と users 表は番号が重なるので、管理者の番号をそのまま
	// 利用者の ID として使うと、同じ番号の利用者として DM を読んだり、その人の名前で
	// 送信したりできてしまう。0 にしておけば、どの利用者とも一致しない。
	ID                 int64  `json:"id"`
	Role               string `json:"role"`
	TokenType          string `json:"tokenType"`
	CredentialsVersion *int64 `json:"credentialsVersion,omitempty"`
	// AdministratorID は administrators 表の ID。ctx に載った管理者のトークンだけが持つ。
	// トークンには書き込まない（ID から移すだけ）。
	AdministratorID int64 `json:"-"`
	jwt.RegisteredClaims
}

// IsAdministrator は administrators 表のアカウントのトークンか。
func (c *Claims) IsAdministrator() bool {
	return c.Role == RoleAdministrator
}

// ActorID は操作した本人の ID。管理者なら administrators 表の ID、それ以外は users 表の ID。
// 管理者の操作の記録（削除した人・承認した人など）だけに使い、利用者の ID が要るところでは
// 使わないこと（そちらは ID を使う）。
func (c *Claims) ActorID() int64 {
	if c.IsAdministrator() {
		return c.AdministratorID
	}
	return c.ID
}

// asContextClaims は ctx に載せる形にした写しを返す。管理者なら番号を AdministratorID へ
// 移して ID を 0 にする。既にその形なら何もしないので、何度通してもよい。
func asContextClaims(c *Claims) *Claims {
	if c == nil || !c.IsAdministrator() || c.ID == 0 {
		return c
	}
	cp := *c
	cp.AdministratorID = c.ID
	cp.ID = 0
	return &cp
}

func jwtSecret() []byte {
	secret := os.Getenv("JWT_SECRET")
	if secret == "" {
		return nil
	}
	return []byte(secret)
}

func tokenExpirationMinutes(envKey string, defaultMinutes int) int {
	if envExp := os.Getenv(envKey); envExp != "" {
		if parsed, err := strconv.Atoi(envExp); err == nil && parsed > 0 {
			return parsed
		}
	}
	return defaultMinutes
}

func jwtIssuer() string   { return os.Getenv("JWT_ISSUER") }
func jwtAudience() string { return os.Getenv("JWT_AUDIENCE") }

func generateTokenWithType(id int64, role string, tokenType string, expirationMinutes int, credentialsVersion *int64) (string, error) {
	secret := jwtSecret()
	if len(secret) == 0 {
		return "", errors.New("JWT_SECRET environment variable must be set")
	}

	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", err
	}
	registered := jwt.RegisteredClaims{
		ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Duration(expirationMinutes) * time.Minute)),
		IssuedAt:  jwt.NewNumericDate(time.Now()),
		ID:        hex.EncodeToString(nonce[:]),
	}
	if iss := jwtIssuer(); iss != "" {
		registered.Issuer = iss
	}
	if aud := jwtAudience(); aud != "" {
		registered.Audience = jwt.ClaimStrings{aud}
	}

	claims := Claims{
		ID:                 id,
		Role:               role,
		TokenType:          tokenType,
		CredentialsVersion: credentialsVersion,
		RegisteredClaims:   registered,
	}

	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return token.SignedString(secret)
}

func validateTokenWithType(tokenString string, expectedType string) (*Claims, error) {
	claims, err := ValidateToken(tokenString)
	if err != nil {
		return nil, err
	}

	actualType := claims.TokenType
	if actualType == "" {
		actualType = "access"
	}
	if actualType != expectedType {
		return nil, errors.New("invalid token type")
	}

	return claims, nil
}

func GenerateAccessToken(id int64, role string) (string, error) {
	expirationMinutes := tokenExpirationMinutes("JWT_EXPIRATION_MINUTES", 60)
	return generateTokenWithType(id, role, "access", expirationMinutes, nil)
}

func GenerateRefreshToken(id int64, role string) (string, error) {
	expirationMinutes := tokenExpirationMinutes("JWT_REFRESH_EXPIRATION_MINUTES", 60*24*30)
	return generateTokenWithType(id, role, "refresh", expirationMinutes, nil)
}

func GenerateUserAccessToken(id int64, role string, version int64) (string, error) {
	return generateTokenWithType(id, role, "access", tokenExpirationMinutes("JWT_EXPIRATION_MINUTES", 60), &version)
}

func GenerateUserRefreshToken(id int64, role string, version int64) (string, error) {
	return generateTokenWithType(id, role, "refresh", tokenExpirationMinutes("JWT_REFRESH_EXPIRATION_MINUTES", 60*24*30), &version)
}

func ValidateAccessToken(tokenString string) (*Claims, error) {
	return validateTokenWithType(tokenString, "access")
}

func ValidateRefreshToken(tokenString string) (*Claims, error) {
	return validateTokenWithType(tokenString, "refresh")
}

func ValidateToken(tokenString string) (*Claims, error) {
	secret := jwtSecret()
	if len(secret) == 0 {
		return nil, errors.New("JWT_SECRET environment variable must be set")
	}

	parserOpts := []jwt.ParserOption{}
	if iss := jwtIssuer(); iss != "" {
		parserOpts = append(parserOpts, jwt.WithIssuer(iss))
	}
	if aud := jwtAudience(); aud != "" {
		parserOpts = append(parserOpts, jwt.WithAudience(aud))
	}

	token, err := jwt.ParseWithClaims(tokenString, &Claims{}, func(token *jwt.Token) (interface{}, error) {
		if _, ok := token.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, errors.New("unexpected signing method")
		}
		return secret, nil
	}, parserOpts...)
	if err != nil {
		return nil, err
	}

	claims, ok := token.Claims.(*Claims)
	if !ok || !token.Valid {
		return nil, errors.New("invalid token")
	}

	return claims, nil
}
