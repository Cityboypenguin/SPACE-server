package ffmpeg

import (
	"bytes"
	"context"
	"image/jpeg"
	"testing"
	"time"
)

// 判定用のコマ: 縦横どちらの動画でも、長辺が FrameMaxSide 以下の JPEG が時間の順に出て、
// 60 秒の動画でも MaxFrames を超えない。
func TestExtractFrames(t *testing.T) {
	tr := newTestTranscoder(t)
	for _, tc := range []struct {
		name      string
		minFrames int
	}{
		{"landscape.mp4", 1},
		{"portrait.mp4", 1},
		{"hd720.mp4", 1},
		// 60 秒: 2 秒ごとで 30 枚ほど＋場面の切り替わり。上限は MaxFrames。
		{"d60.mp4", 25},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src, in := readFixture(t, uploadFixture(tc.name))
			start := time.Now()
			frames, err := tr.ExtractFrames(context.Background(), src)
			if err != nil {
				t.Fatalf("ExtractFrames: %v", err)
			}
			t.Logf("%s (%dx%d, %dms): %d frames in %s", tc.name, in.Width, in.Height, in.DurationMs, len(frames), time.Since(start))
			if len(frames) < tc.minFrames || len(frames) > MaxFrames {
				t.Fatalf("got %d frames, want %d..%d", len(frames), tc.minFrames, MaxFrames)
			}
			for i, f := range frames {
				cfg, err := jpeg.DecodeConfig(bytes.NewReader(f))
				if err != nil {
					t.Fatalf("frame %d is not a JPEG: %v", i, err)
				}
				if max(cfg.Width, cfg.Height) > FrameMaxSide {
					t.Fatalf("frame %d is %dx%d, larger than %d", i, cfg.Width, cfg.Height, FrameMaxSide)
				}
			}
		})
	}
}

func TestSpreadEvenly(t *testing.T) {
	items := []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9}
	if got := spreadEvenly(items, 20); len(got) != 10 {
		t.Fatalf("fewer than n must be kept as is, got %v", got)
	}
	got := spreadEvenly(items, 4)
	want := []int{0, 3, 6, 9}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v (first and last included)", got, want)
		}
	}
}
