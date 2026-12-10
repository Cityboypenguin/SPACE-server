package publichttp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Cityboypenguin/SPACE-server/usecase/publicstats"
	"github.com/labstack/echo/v4"
)

type stubUC struct {
	s   publicstats.Stats
	err error
}

func (u stubUC) Execute(context.Context) (publicstats.Stats, error) { return u.s, u.err }

func serve(t *testing.T, uc publicstats.UseCase) *httptest.ResponseRecorder {
	t.Helper()
	e := echo.New()
	e.GET(StatsPath, NewStatsHandler(uc))
	req := httptest.NewRequest(http.MethodGet, StatsPath, nil)
	req.Header.Set("Origin", "https://example.com")
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	return rec
}

func TestStats_OK(t *testing.T) {
	rec := serve(t, stubUC{s: publicstats.Stats{
		Users: 546, ActiveUsers: 63, Posts: 2895, Likes: 10636, Communities: 47,
		AsOf: time.Date(2026, 12, 3, 15, 30, 0, 0, time.UTC),
	}})
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	h := rec.Header()
	if got := h.Get("Access-Control-Allow-Origin"); got != "*" {
		t.Errorf("Allow-Origin = %q", got)
	}
	if h.Get("Access-Control-Allow-Credentials") != "" {
		t.Error("資格情報を許してはいけない")
	}
	if got := h.Get("Cache-Control"); got != browserMaxAge {
		t.Errorf("Cache-Control = %q", got)
	}

	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"users": 546.0, "activeUsers": 63.0, "posts": 2895.0, "likes": 10636.0, "communities": 47.0,
		// 日本時間で返す（UTC の 15:30 は翌日 0:30。日付が1日ずれないこと）
		"asOf": "2026-12-04T00:30:00+09:00",
	}
	if len(body) != len(want) {
		t.Errorf("余計な項目がある: %v", body)
	}
	for k, v := range want {
		if body[k] != v {
			t.Errorf("%s = %v, want %v", k, body[k], v)
		}
	}
}

func TestStats_Error(t *testing.T) {
	rec := serve(t, stubUC{err: errors.New("db down: secret detail")})
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status %d", rec.Code)
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Error("失敗をブラウザーに覚えさせてはいけない")
	}
	if rec.Header().Get("Access-Control-Allow-Origin") != "*" {
		t.Error("失敗も読めないと、サイト側が固定の数字に切り替えられない")
	}
	if got := rec.Body.String(); got != "{\"message\":\"unavailable\"}\n" {
		t.Errorf("中身の詳細を外へ出している: %s", got)
	}
}
