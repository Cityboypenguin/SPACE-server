// Package moderator は判定サービス（moderator/、docs/content-moderation.md）を呼ぶ
// （usecase/moderation.Classifier）。
//
// moderator は Docker の内部ネットワークにだけあり、共有の秘密（MODERATOR_TOKEN）で呼ぶ。
// 届かない・起動中・止まっているときは moderation.ErrUnavailable を包んで返し、
// 判定の失敗としては数えさせない。
package moderator

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/Cityboypenguin/SPACE-server/usecase/moderation"
)

const (
	// maxResponseBytes は応答の上限（48枚 × 埋め込み 1.4KB ＋点数で、十分に余裕がある）。
	maxResponseBytes = 8 << 20
	// pdqBytes・embeddingBytes は1枚ぶんの PDQ と埋め込み（float16 × 512）の大きさ。
	pdqBytes       = 32
	embeddingBytes = 1024
)

type Client struct {
	baseURL string
	token   string
	http    *http.Client
}

// New は moderator の口を作る。baseURL は http://moderator:8090 のような形。
func New(baseURL, token string) *Client {
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		token:   token,
		// 1件の判定は数秒〜十数秒。時間の上限は呼ぶ側の ctx でも付ける。
		http: &http.Client{Timeout: 3 * time.Minute},
	}
}

func (c *Client) do(ctx context.Context, method, path string, body []byte, out any) error {
	var r io.Reader
	if body != nil {
		r = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, r)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// 時間切れは、その画像・動画の判定の失敗として数える。届かないと扱うと、
		// 毎回時間切れになるものが列の先頭に残り、後ろの判定がすべて止まるため。
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			return fmt.Errorf("the moderator timed out: %w", err)
		}
		// 接続できない・途中で切れた。moderator の側の不調なので数えない。
		return fmt.Errorf("%w: %v", moderation.ErrUnavailable, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return fmt.Errorf("%w: read the response: %v", moderation.ErrUnavailable, err)
	}
	if len(data) > maxResponseBytes {
		return fmt.Errorf("the moderator response is larger than %d bytes", maxResponseBytes)
	}
	switch {
	case resp.StatusCode == http.StatusOK:
	case resp.StatusCode == http.StatusUnauthorized:
		// 設定の誤り。直るまで判定できないので、失敗として数えない。
		return fmt.Errorf("%w: unauthorized (check MODERATOR_TOKEN)", moderation.ErrUnavailable)
	case resp.StatusCode >= 500 && resp.StatusCode != http.StatusInternalServerError:
		// 502・503・504 は手前で止まっている（起動中など）。
		return fmt.Errorf("%w: status %d", moderation.ErrUnavailable, resp.StatusCode)
	default:
		return fmt.Errorf("the moderator returned %d: %s", resp.StatusCode, snippet(data))
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("decode the moderator response: %w", err)
	}
	return nil
}

func snippet(b []byte) string {
	s := strings.TrimSpace(string(b))
	if len(s) > 200 {
		s = s[:200] + "…"
	}
	return s
}

// ModelVersion は今のモデルの版を返す。
func (c *Client) ModelVersion(ctx context.Context) (string, error) {
	var resp struct {
		ModelVersion string `json:"model_version"`
	}
	if err := c.do(ctx, http.MethodGet, "/v1/models", nil, &resp); err != nil {
		return "", err
	}
	if resp.ModelVersion == "" {
		return "", errors.New("the moderator returned no model version")
	}
	return resp.ModelVersion, nil
}

type scanFrame struct {
	Scores     map[string]float64 `json:"scores"`
	Detail     map[string]float64 `json:"detail"`
	PDQ        string             `json:"pdq"`
	PDQQuality int                `json:"pdq_quality"`
	Embedding  string             `json:"embedding"`
}

// Classify は JPEG を判定する。
func (c *Client) Classify(ctx context.Context, jpegs [][]byte) (moderation.Classification, error) {
	images := make([]string, len(jpegs))
	for i, j := range jpegs {
		images[i] = base64.StdEncoding.EncodeToString(j)
	}
	body, err := json.Marshal(map[string]any{"images": images})
	if err != nil {
		return moderation.Classification{}, err
	}
	var resp struct {
		ModelVersion string      `json:"model_version"`
		Frames       []scanFrame `json:"frames"`
	}
	if err := c.do(ctx, http.MethodPost, "/v1/scan", body, &resp); err != nil {
		return moderation.Classification{}, err
	}
	out := moderation.Classification{ModelVersion: resp.ModelVersion}
	for i, f := range resp.Frames {
		pdq, err := hex.DecodeString(f.PDQ)
		if err != nil || len(pdq) != pdqBytes {
			return moderation.Classification{}, fmt.Errorf("frame %d: bad PDQ", i)
		}
		emb, err := base64.StdEncoding.DecodeString(f.Embedding)
		if err != nil || len(emb) != embeddingBytes {
			return moderation.Classification{}, fmt.Errorf("frame %d: bad embedding", i)
		}
		for cat, v := range f.Scores {
			if v < 0 || v > 1 {
				return moderation.Classification{}, fmt.Errorf("frame %d: score %s=%v is out of range", i, cat, v)
			}
		}
		out.Frames = append(out.Frames, moderation.ClassifiedFrame{
			Scores: f.Scores, Detail: f.Detail, PDQ: pdq, PDQQuality: f.PDQQuality, Embedding: emb,
		})
	}
	return out, nil
}
