package ffmpeg

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/Cityboypenguin/SPACE-server/internal/upload"
	"github.com/Cityboypenguin/SPACE-server/model"
)

// 実物の ffmpeg で書き直す。ffmpeg が無い環境では飛ばす（CI は入れて走らせる）。

func newTestTranscoder(t *testing.T) *Transcoder {
	t.Helper()
	tr, err := New(2)
	if err != nil {
		t.Skipf("ffmpeg is not usable here: %v", err)
	}
	return tr
}

func readFixture(t *testing.T, path string) ([]byte, model.VideoProbe) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	probe, err := upload.InspectMP4Full(b)
	if err != nil {
		t.Fatalf("%s does not pass the upload checks: %v", path, err)
	}
	probe.SizeBytes = int64(len(b))
	return b, probe
}

func uploadFixture(name string) string {
	return filepath.Join("..", "..", "internal", "upload", "testdata", "video", name)
}

// 端末の書き出しと ffmpeg で作った正しい動画は、書き直しても受け入れの検査を通り、
// 長さ・縦横・音声の有無が変わらない。
func TestTranscode_KeepsTheVideo(t *testing.T) {
	tr := newTestTranscoder(t)
	for _, name := range []string{"landscape.mp4", "portrait.mp4", "noaudio.mp4", "hd720.mp4", "d60.mp4", "browser_360p_audio.mp4", "browser_4k_to_720p_noaudio.mp4"} {
		t.Run(name, func(t *testing.T) {
			src, in := readFixture(t, uploadFixture(name))
			out, got, err := tr.Transcode(context.Background(), src, in)
			if err != nil {
				t.Fatalf("Transcode: %v", err)
			}
			if bytes.Equal(out, src) {
				t.Fatal("output is the same as the input")
			}
			if _, err := upload.InspectMP4Full(out); err != nil {
				t.Fatalf("output does not pass the upload checks: %v", err)
			}
			if got.Width != in.Width || got.Height != in.Height || got.HasAudio != in.HasAudio {
				t.Errorf("got %dx%d audio=%v, want %dx%d audio=%v", got.Width, got.Height, got.HasAudio, in.Width, in.Height, in.HasAudio)
			}
			if d := got.DurationMs - in.DurationMs; d < -150 || d > 150 {
				t.Errorf("duration %d ms, want about %d ms", got.DurationMs, in.DurationMs)
			}
			if got.SizeBytes != int64(len(out)) {
				t.Errorf("size = %d, want %d", got.SizeBytes, len(out))
			}
		})
	}
}

// 受け入れの検査を通るよう映像のサンプルの中に入れたデータは、書き直すと消える。
func TestTranscode_RemovesDataHiddenInSamples(t *testing.T) {
	tr := newTestTranscoder(t)
	src, in := readFixture(t, filepath.Join("testdata", "hidden_marker.mp4"))
	marker := []byte("SECRET-MARKER")
	if !bytes.Contains(src, marker) {
		t.Fatal("fixture has no marker")
	}
	out, _, err := tr.Transcode(context.Background(), src, in)
	if err != nil {
		t.Fatalf("Transcode: %v", err)
	}
	if bytes.Contains(out, marker) {
		t.Fatal("the hidden data survived re-encoding")
	}
}

// 書き直したファイルに、元の書き出しの道具の名前などのメタデータを残さない。
func TestTranscode_DropsMetadata(t *testing.T) {
	tr := newTestTranscoder(t)
	src, in := readFixture(t, uploadFixture("landscape.mp4"))
	out, _, err := tr.Transcode(context.Background(), src, in)
	if err != nil {
		t.Fatalf("Transcode: %v", err)
	}
	// udta/meta/ilst の空の入れ物は ffmpeg が必ず書くが、中のタグ（書き出しの道具の名前 ©too など）は無いこと。
	for _, s := range []string{"Lavf", "\xa9too", "\xa9nam", "\xa9xyz"} {
		if bytes.Contains(out, []byte(s)) {
			t.Errorf("output contains %q", s)
		}
	}
}

// 壊れた入力はエラーになる（ffmpeg の出力の末尾を添える）。
func TestTranscode_FailsOnBrokenInput(t *testing.T) {
	tr := newTestTranscoder(t)
	src, in := readFixture(t, uploadFixture("landscape.mp4"))
	broken := slices.Clone(src[:len(src)/3])
	if _, _, err := tr.Transcode(context.Background(), broken, in); err == nil {
		t.Fatal("want an error for a truncated file")
	}
}

// 打ち切られたら ffmpeg を止めて ctx のエラーを返す（失敗として数えないため）。
func TestTranscode_StopsWhenCanceled(t *testing.T) {
	tr := newTestTranscoder(t)
	src, in := readFixture(t, uploadFixture("hd720.mp4"))
	ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond)
	defer cancel()
	time.Sleep(2 * time.Millisecond)
	if _, _, err := tr.Transcode(ctx, src, in); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want context.DeadlineExceeded", err)
	}
}

// 書き出しの上限のビットレートは、元の平均ビットレートを超えず、幅の中に収まる。
func TestVideoBitrate(t *testing.T) {
	cases := []struct {
		name string
		in   model.VideoProbe
		want int64
	}{
		{"2.5Mbps with audio", model.VideoProbe{SizeBytes: 20_000_000, DurationMs: 60_000, HasAudio: true}, 20_000_000*8/60 - audioBitrate},
		{"tiny file", model.VideoProbe{SizeBytes: 10_000, DurationMs: 60_000}, minVideoBitrate},
		{"huge claimed bitrate", model.VideoProbe{SizeBytes: 25_000_000, DurationMs: 1_000}, maxVideoBitrate},
		{"zero duration is measured as one second", model.VideoProbe{SizeBytes: 100_000, DurationMs: 0}, 800_000},
	}
	for _, c := range cases {
		if got := videoBitrate(c.in); got != c.want {
			t.Errorf("%s: %d, want %d", c.name, got, c.want)
		}
	}
}

// 引数で、読む形式・デコーダー・読み先を固定している。
func TestArgs_LockDownTheInput(t *testing.T) {
	tr := &Transcoder{threads: 2}
	args := tr.args(model.VideoProbe{SizeBytes: 1_000_000, DurationMs: 10_000, HasAudio: true})
	iIdx := slices.Index(args, "-i")
	before := args[:iIdx]
	for _, pair := range [][2]string{{"-protocol_whitelist", "file"}, {"-enable_drefs", "0"}, {"-f", "mp4"}, {"-c:v", "h264"}, {"-c:a", "aac"}} {
		j := slices.Index(before, pair[0])
		if j < 0 || j+1 >= len(before) || before[j+1] != pair[1] {
			t.Errorf("input option %s %s is missing: %v", pair[0], pair[1], before)
		}
	}
	for _, want := range []string{"-map_metadata", "-sn", "-dn"} {
		if !slices.Contains(args, want) {
			t.Errorf("missing %s", want)
		}
	}
}
