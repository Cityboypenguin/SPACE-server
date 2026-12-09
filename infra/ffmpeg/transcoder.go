// Package ffmpeg は、受け入れた動画を ffmpeg でデコードして書き直す（usecase/video.Transcoder）。
//
// 書き直すと、デコードした絵と音だけから新しいファイルができる。元のファイルの映像・音声の
// データの中に何を仕込んでいても残らない（docs/video-posts.md の「作り直し」）。
//
// ffmpeg は利用者が置いたファイルを読むので、それ自体が攻撃の入口になりうる。次のように絞る。
//   - 受け入れの検査（internal/upload.InspectMP4Full）を通ったファイルだけを渡す。
//   - 読む形式を MP4、デコーダーを H.264 と AAC に固定する（他の形式・コーデックの
//     パーサーを動かさない）。ファイル以外の読み先（ネットワークなど）を許さない。
//   - 一時ディレクトリの中で、環境変数を空にして動かす。時間（ctx）・メモリ・CPU 時間・
//     書けるファイルの大きさに上限を付ける（prlimit がある環境で）。優先度を下げ、
//     API の応答を食わないようにする。
//   - 書き出したファイルも受け入れと同じ検査に通す。
package ffmpeg

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Cityboypenguin/SPACE-server/internal/upload"
	"github.com/Cityboypenguin/SPACE-server/model"
)

const (
	// crf は画質の目安（小さいほど高画質）。端末で 2.5Mbps 前後に圧縮した後の2回目なので、
	// 見た目の劣化が分からない程度に高めにとる。
	crf = "20"
	// preset は速さと圧縮率の兼ね合い。2コアの VM で 60秒・720p を数十秒で終えるため速い側にする。
	preset = "veryfast"
	// audioBitrate は音声のビットレート。端末の書き出し（128kbps）と同じ。
	audioBitrate = 128_000
	// 映像のビットレートの上限の幅。元のファイルの平均ビットレートを上限にして、
	// 書き直しで大きくならない（25MB を超えない）ようにする。
	minVideoBitrate = 400_000
	maxVideoBitrate = 3_000_000

	// 子プロセスの上限（prlimit）。720p の H.264 を veryfast で書き直すのに必要な量に幅を持たせてある。
	limitAddressSpace = 2 << 30          // 2GiB
	limitCPUSeconds   = 600              // 2スレッドで5分ぶん
	limitFileBytes    = 40 * 1000 * 1000 // 書き出しは 25MB 以内のはず
	limitOpenFiles    = 64
	// niceness は優先度の下げ幅（大きいほど後回し）。
	niceness = 10
	// maxStderr はエラーに添える ffmpeg の出力の長さ。
	maxStderr = 400
)

// Transcoder は ffmpeg を呼ぶ。New で作る。
type Transcoder struct {
	bin     string
	prlimit string
	threads int
	// inspect は書き出したファイルの検査（既定は upload.InspectMP4Full）。
	inspect func([]byte) (model.VideoProbe, error)
}

// New は ffmpeg を探し、H.264（libx264）と AAC で書き出せることを確かめる。
// threads は1本の書き直しに使うスレッド数（0 以下なら 2）。
func New(threads int) (*Transcoder, error) {
	bin, err := exec.LookPath("ffmpeg")
	if err != nil {
		return nil, fmt.Errorf("ffmpeg is not installed: %w", err)
	}
	out, err := exec.Command(bin, "-hide_banner", "-encoders").Output()
	if err != nil {
		return nil, fmt.Errorf("run ffmpeg -encoders: %w", err)
	}
	for _, enc := range []string{"libx264", " aac "} {
		if !bytes.Contains(out, []byte(enc)) {
			return nil, fmt.Errorf("ffmpeg has no %s encoder", strings.TrimSpace(enc))
		}
	}
	if threads <= 0 {
		threads = 2
	}
	t := &Transcoder{bin: bin, threads: threads, inspect: upload.InspectMP4Full}
	// prlimit は Linux（util-linux）にしか無い。無ければ上限は時間（ctx）だけになる。
	if p, err := exec.LookPath("prlimit"); err == nil {
		t.prlimit = p
	}
	return t, nil
}

// videoBitrate は元のファイルの平均ビットレートから、映像のビットレートの上限を決める。
func videoBitrate(in model.VideoProbe) int64 {
	durMs := max(in.DurationMs, 1000)
	total := in.SizeBytes * 8 * 1000 / durMs
	if in.HasAudio {
		total -= audioBitrate
	}
	return min(max(total, minVideoBitrate), maxVideoBitrate)
}

// args は ffmpeg の引数（入力・出力は作業ディレクトリの中の相対パス）。
func (t *Transcoder) args(in model.VideoProbe) []string {
	rate := videoBitrate(in)
	threads := strconv.Itoa(t.threads)
	a := []string{
		"-nostdin", "-hide_banner", "-nostats", "-loglevel", "error",
		// 読み先はファイルだけ。MP4 の外部参照（dref）も辿らない。
		"-protocol_whitelist", "file", "-enable_drefs", "0",
		"-threads", threads,
		// 形式とデコーダーを固定する（受け入れで H.264/AAC の MP4 と確かめてある）。
		"-f", "mp4", "-c:v", "h264",
	}
	if in.HasAudio {
		a = append(a, "-c:a", "aac")
	}
	a = append(a,
		"-i", "in.mp4",
		// 映像1本と、あれば音声1本だけ。メタデータ・チャプター・字幕・データの流れは捨てる。
		"-map", "0:v:0", "-map", "0:a:0?",
		"-map_metadata", "-1", "-map_chapters", "-1", "-sn", "-dn",
		// 時刻はそのまま（端末の可変フレームレートを、余計なフレームを足して固定にしない）。
		"-fps_mode", "passthrough",
		// libx264 の yuv420p は縦横が偶数でないと書けない。
		"-vf", "scale=trunc(iw/2)*2:trunc(ih/2)*2,format=yuv420p",
		"-c:v", "libx264", "-preset", preset, "-crf", crf,
		"-maxrate", strconv.FormatInt(rate, 10), "-bufsize", strconv.FormatInt(rate*2, 10),
		"-profile:v", "high", "-g", "60", "-threads", threads,
	)
	if in.HasAudio {
		a = append(a, "-c:a", "aac", "-b:a", strconv.Itoa(audioBitrate))
	}
	return append(a,
		// 書き出しの道具の名前などを入れない。再生を始めやすいよう moov を先頭に置く。
		"-fflags", "+bitexact", "-flags:v", "+bitexact", "-flags:a", "+bitexact",
		"-movflags", "+faststart",
		"-f", "mp4", "out.mp4",
	)
}

// command は上限を付けた ffmpeg のコマンドを組む。
func (t *Transcoder) command(ctx context.Context, dir string, args []string) *exec.Cmd {
	name, full := t.bin, args
	if t.prlimit != "" {
		name = t.prlimit
		full = append([]string{
			"--as=" + strconv.Itoa(limitAddressSpace),
			"--cpu=" + strconv.Itoa(limitCPUSeconds),
			"--fsize=" + strconv.Itoa(limitFileBytes),
			"--nofile=" + strconv.Itoa(limitOpenFiles),
			"--", t.bin,
		}, args...)
	}
	cmd := exec.CommandContext(ctx, name, full...)
	cmd.Dir = dir
	cmd.Env = []string{}
	// 打ち切ったのに子が出力を握ったまま終わらない場合でも、Wait が戻るようにする。
	cmd.WaitDelay = 5 * time.Second
	return cmd
}

// errOutputRejected は書き出したファイルが受け入れの検査を通らなかったこと。
var errOutputRejected = errors.New("the re-encoded video did not pass the upload checks")

// Transcode は src を書き直したファイルとその実測値を返す。
func (t *Transcoder) Transcode(ctx context.Context, src []byte, in model.VideoProbe) ([]byte, model.VideoProbe, error) {
	dir, err := os.MkdirTemp("", "space-video-*")
	if err != nil {
		return nil, model.VideoProbe{}, err
	}
	defer os.RemoveAll(dir)
	if err := os.WriteFile(filepath.Join(dir, "in.mp4"), src, 0o600); err != nil {
		return nil, model.VideoProbe{}, err
	}

	cmd := t.command(ctx, dir, t.args(in))
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return nil, model.VideoProbe{}, fmt.Errorf("start ffmpeg: %w", err)
	}
	// 優先度を下げる（失敗しても書き直しは続ける）。
	_ = syscall.Setpriority(syscall.PRIO_PROCESS, cmd.Process.Pid, niceness)
	if err := cmd.Wait(); err != nil {
		if ctx.Err() != nil {
			return nil, model.VideoProbe{}, ctx.Err()
		}
		return nil, model.VideoProbe{}, fmt.Errorf("ffmpeg: %w: %s", err, tail(stderr.String()))
	}

	outPath := filepath.Join(dir, "out.mp4")
	st, err := os.Stat(outPath)
	if err != nil {
		return nil, model.VideoProbe{}, fmt.Errorf("ffmpeg wrote no output: %w", err)
	}
	if st.Size() > upload.VideoMaxBytes {
		return nil, model.VideoProbe{}, fmt.Errorf("%w: %d bytes", errOutputRejected, st.Size())
	}
	out, err := os.ReadFile(outPath)
	if err != nil {
		return nil, model.VideoProbe{}, err
	}
	probe, err := t.inspect(out)
	if err != nil {
		return nil, model.VideoProbe{}, fmt.Errorf("%w: %v", errOutputRejected, err)
	}
	probe.SizeBytes = int64(len(out))
	return out, probe, nil
}

// tail はエラーに添える ffmpeg の出力の末尾。
func tail(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > maxStderr {
		s = "…" + s[len(s)-maxStderr:]
	}
	return s
}
