package moderator

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Cityboypenguin/SPACE-server/usecase/moderation"
)

func frameJSON() map[string]any {
	return map[string]any{
		"scores": map[string]float64{"sexual": 0.42}, "detail": map[string]float64{"falconsai_nsfw": 0.42},
		"pdq": strings.Repeat("ab", 32), "pdq_quality": 87,
		"embedding": base64.StdEncoding.EncodeToString(make([]byte, 1024)),
	}
}

func TestClassify(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var body struct{ Images []string }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Images) != 2 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"model_version": "s1-x", "frames": []any{frameJSON(), frameJSON()}})
	}))
	defer srv.Close()

	got, err := New(srv.URL, "secret").Classify(context.Background(), [][]byte{{1}, {2}})
	if err != nil {
		t.Fatal(err)
	}
	if got.ModelVersion != "s1-x" || len(got.Frames) != 2 || got.Frames[0].Scores["sexual"] != 0.42 ||
		len(got.Frames[0].PDQ) != 32 || len(got.Frames[0].Embedding) != 1024 || got.Frames[0].PDQQuality != 87 {
		t.Fatalf("got %+v", got)
	}

	if _, err := New(srv.URL, "wrong").Classify(context.Background(), [][]byte{{1}, {2}}); !errors.Is(err, moderation.ErrUnavailable) {
		t.Fatalf("a wrong token must be treated as unavailable (not counted as a failure), got %v", err)
	}
}

func TestClassify_Errors(t *testing.T) {
	for _, tc := range []struct {
		name        string
		status      int
		body        any
		unavailable bool
	}{
		{"bad request is a failure", http.StatusBadRequest, map[string]string{"error": "image is not a JPEG"}, false},
		{"scan failure is a failure", http.StatusInternalServerError, map[string]string{"error": "scan failed"}, false},
		{"starting up is unavailable", http.StatusServiceUnavailable, map[string]string{}, true},
		{"bad PDQ is a failure", http.StatusOK, map[string]any{"model_version": "v", "frames": []any{
			map[string]any{"scores": map[string]float64{}, "pdq": "zz", "embedding": ""}}}, false},
		{"score out of range is a failure", http.StatusOK, map[string]any{"model_version": "v", "frames": []any{
			func() map[string]any { f := frameJSON(); f["scores"] = map[string]float64{"sexual": 1.5}; return f }()}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_ = json.NewEncoder(w).Encode(tc.body)
			}))
			defer srv.Close()
			_, err := New(srv.URL, "t").Classify(context.Background(), [][]byte{{1}})
			if err == nil {
				t.Fatal("want an error")
			}
			if errors.Is(err, moderation.ErrUnavailable) != tc.unavailable {
				t.Fatalf("unavailable = %v, want %v (%v)", errors.Is(err, moderation.ErrUnavailable), tc.unavailable, err)
			}
		})
	}
}

// つながった後の時間切れは失敗として数える（届かないと扱うと、列の先頭に残り続ける）。
func TestClassify_TimeoutIsAFailure(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { <-release }))
	defer srv.Close()
	defer close(release)
	c := New(srv.URL, "t")
	c.http.Timeout = 100 * time.Millisecond
	_, err := c.Classify(context.Background(), [][]byte{{1}})
	if err == nil || errors.Is(err, moderation.ErrUnavailable) {
		t.Fatalf("err = %v, want a failure that is not ErrUnavailable", err)
	}
}

func TestModelVersion_Unreachable(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	if _, err := New(url, "t").ModelVersion(context.Background()); !errors.Is(err, moderation.ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
}
