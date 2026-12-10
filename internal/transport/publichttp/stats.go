// Package publichttp は、ログインなしで外のサイトから呼ばれる HTTP の入口。
//
// GraphQL（/query）に混ぜていないのは、次の理由から。
//   - 外のサイトに開くのはこの入口だけにしたい。/query を開くには ALLOWED_ORIGINS
//     （API 全体と WebSocket の Origin 確認にかかる）へそのサイトを足すことになる。
//   - ここは資格情報を受け取らないので、CORS を「どこからでも可・資格情報なし」に
//     できる。ALLOWED_ORIGINS を変えずに済む。
package publichttp

import (
	"net/http"
	"time"

	"github.com/Cityboypenguin/SPACE-server/internal/logger"
	"github.com/Cityboypenguin/SPACE-server/usecase/publicstats"
	"github.com/labstack/echo/v4"
)

// StatsPath は公開の数字を返す道。全体の CORS をこの道だけ外すのに使う。
const StatsPath = "/public/stats"

// browserMaxAge はブラウザーに使い回させる時間。サーバー側の守りは
// publicstats のキャッシュが持つので、こちらは通信を減らすためのおまけ。
const browserMaxAge = "public, max-age=300"

var jst = time.FixedZone("Asia/Tokyo", 9*60*60)

type statsResponse struct {
	Users       int    `json:"users"`
	ActiveUsers int    `json:"activeUsers"`
	Posts       int    `json:"posts"`
	Likes       int    `json:"likes"`
	Communities int    `json:"communities"`
	AsOf        string `json:"asOf"` // RFC 3339、日本時間
}

// NewStatsHandler は GET /public/stats のハンドラーを返す。
func NewStatsHandler(uc publicstats.UseCase) echo.HandlerFunc {
	return func(c echo.Context) error {
		h := c.Response().Header()
		// 資格情報（Cookie・Authorization）は使わないので、どこからでも読ませてよい。
		// Allow-Credentials は付けない（付けると * と組み合わせられない上、要らない）。
		h.Set("Access-Control-Allow-Origin", "*")
		h.Set("X-Content-Type-Options", "nosniff")

		s, err := uc.Execute(c.Request().Context())
		if err != nil {
			logger.Log.Error().Err(err).Str("component", "public_stats").Msg("failed to compute public stats")
			h.Set("Cache-Control", "no-store")
			return c.JSON(http.StatusServiceUnavailable, map[string]string{"message": "unavailable"})
		}
		h.Set("Cache-Control", browserMaxAge)
		return c.JSON(http.StatusOK, statsResponse{
			Users:       s.Users,
			ActiveUsers: s.ActiveUsers,
			Posts:       s.Posts,
			Likes:       s.Likes,
			Communities: s.Communities,
			AsOf:        s.AsOf.In(jst).Format(time.RFC3339),
		})
	}
}
