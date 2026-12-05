package ffmpeg

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
)

// AI による判定（docs/content-moderation.md）のために、動画からコマを JPEG で抜き出す。
//
// 渡すのは作り直し済みの動画（サーバーが書き出した H.264 の MP4）だけ。読み方は作り直しと
// 同じく絞る（形式・デコーダーの固定、読み先はファイルだけ、prlimit、優先度を下げる）。

const (
	// FrameInterval は一定の間隔で抜き出す秒数。
	FrameInterval = 2.0
	// frameSceneThreshold は場面の切り替わりとみなす変化の大きさ（0〜1）。
	frameSceneThreshold = "0.4"
	// frameSceneMinGap は切り替わりで抜き出すときに、前のコマから空ける秒数（点滅の多い
	// 動画でコマが溢れないように）。
	frameSceneMinGap = "0.5"
	// maxRawFrames は ffmpeg に書き出させる上限。これを超えたものは捨てる。
	maxRawFrames = 120
	// MaxFrames は判定に送るコマの上限。超えたら時間の上で均等に間引く。
	MaxFrames = 40
	// FrameMaxSide はコマの長辺（判定のモデルは 224px で見るので、余裕を持たせて 512px）。
	FrameMaxSide = 512
)

func (t *Transcoder) frameArgs() []string {
	side := strconv.Itoa(FrameMaxSide)
	// 最初のコマ・前に抜いてから FrameInterval 秒経ったコマ・場面が切り替わったコマを抜く。
	sel := fmt.Sprintf("select='isnan(prev_selected_t)+gte(t-prev_selected_t\\,%g)+gt(scene\\,%s)*gte(t-prev_selected_t\\,%s)'",
		FrameInterval, frameSceneThreshold, frameSceneMinGap)
	scale := "scale='min(" + side + "\\,iw)':'min(" + side + "\\,ih)':force_original_aspect_ratio=decrease"
	return []string{
		"-nostdin", "-hide_banner", "-nostats", "-loglevel", "error",
		"-protocol_whitelist", "file", "-enable_drefs", "0",
		"-threads", strconv.Itoa(t.threads),
		"-f", "mp4", "-c:v", "h264",
		"-i", "in.mp4",
		"-map", "0:v:0", "-an", "-sn", "-dn", "-map_metadata", "-1",
		"-vf", sel + "," + scale,
		"-fps_mode", "vfr",
		"-frames:v", strconv.Itoa(maxRawFrames),
		"-c:v", "mjpeg", "-q:v", "4", "-pix_fmt", "yuvj420p",
		"-f", "image2", "f%04d.jpg",
	}
}

// ExtractFrames は動画から判定用のコマ（JPEG、長辺 FrameMaxSide 以下、最大 MaxFrames 枚）を
// 時間の順に返す。
func (t *Transcoder) ExtractFrames(ctx context.Context, src []byte) ([][]byte, error) {
	dir, err := os.MkdirTemp("", "space-frames-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	if err := os.WriteFile(filepath.Join(dir, "in.mp4"), src, 0o600); err != nil {
		return nil, err
	}
	cmd := t.command(ctx, dir, t.frameArgs())
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start ffmpeg: %w", err)
	}
	_ = syscall.Setpriority(syscall.PRIO_PROCESS, cmd.Process.Pid, niceness)
	if err := cmd.Wait(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("ffmpeg: %w: %s", err, tail(stderr.String()))
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "f") && strings.HasSuffix(e.Name(), ".jpg") {
			names = append(names, e.Name())
		}
	}
	if len(names) == 0 {
		return nil, fmt.Errorf("ffmpeg wrote no frames")
	}
	sort.Strings(names)
	names = spreadEvenly(names, MaxFrames)
	frames := make([][]byte, 0, len(names))
	for _, n := range names {
		b, err := os.ReadFile(filepath.Join(dir, n))
		if err != nil {
			return nil, err
		}
		frames = append(frames, b)
	}
	return frames, nil
}

// spreadEvenly は items から最大 n 件を、最初と最後を含めて均等な間隔で選ぶ。
func spreadEvenly[T any](items []T, n int) []T {
	if len(items) <= n || n <= 0 {
		return items
	}
	if n == 1 {
		return items[:1]
	}
	out := make([]T, 0, n)
	for i := range n {
		out = append(out, items[i*(len(items)-1)/(n-1)])
	}
	return out
}
