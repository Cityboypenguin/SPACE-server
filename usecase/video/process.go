package video

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/Cityboypenguin/SPACE-server/internal/logger"
	"github.com/Cityboypenguin/SPACE-server/model"
	"github.com/Cityboypenguin/SPACE-server/repository"
)

// サーバーでの作り直し（デコードして H.264/AAC で書き直す）。
//
// 受け入れの検査（internal/upload.InspectMP4Full）は「怪しい形」を見つける方式で、
// 映像のデータの先頭を正しく書いたうえで中身を加工して埋め込まれたものは見分けられない。
// 作り直せば、デコードした絵と音だけから新しいファイルができるので、元のファイルの
// どこに何を仕込んでいても残らない。
//
// 作り直しには 60秒・720p で十数秒〜数十秒かかり、要求の打ち切り（30秒）に収まらない
// ことがあるので、投稿の保存とは切り離して裏で行う。保存した直後の動画は「処理中」で、
// 作り直す前のファイルは誰にも配らない（管理者にも。model.Video.Playable）。

// Transcoder は作り直しの口（infra/ffmpeg が実装する）。
type Transcoder interface {
	// Transcode は src を作り直したファイルと、その中身から読んだ実測値を返す。
	// 返すファイルは受け入れと同じ検査を通ったもの。
	Transcode(ctx context.Context, src []byte, in model.VideoProbe) ([]byte, model.VideoProbe, error)
}

// ProcessStore は作り直しで使う置き場の口（動画用のコンテナー）。
type ProcessStore interface {
	ObjectHead(ctx context.Context, objectKey string, limit int64) ([]byte, string, error)
	PutObject(ctx context.Context, objectKey, contentType string, body []byte) error
	DeleteObject(ctx context.Context, objectKey string) error
}

// ProcessorVideos は作り直しが使うリポジトリの口。
type ProcessorVideos interface {
	GetVideo(ctx context.Context, mediaID int64) (*model.Video, *model.VideoParent, error)
	repository.VideoProcessingRepository
}

type ProcessorDeps struct {
	Videos     ProcessorVideos
	Store      ProcessStore
	Transcoder Transcoder
	// NewKey は作り直したファイルを置くキーを作る（internal/upload.ReencodedVideoKeyFor）。
	NewKey func(oldKey string) (string, error)
	// MaxBytes は元のファイルとして読む大きさの上限（受け入れの上限と同じ）。
	MaxBytes int64
	// Workers は同時に作り直す本数。0 以下なら 1。CPU を食うので小さく保つ。
	Workers int
	Now     func() time.Time
}

const (
	// processMaxAttempts は作り直しを試す回数。これだけ失敗したら作り直せなかった状態にする。
	processMaxAttempts = 3
	// processRetryDelay は失敗した後に次に試すまでの間隔（回数に比例して延ばす）。
	processRetryDelay = 2 * time.Minute
	// processTimeout は1本の作り直し（読み込み・変換・書き込み）にかけてよい時間。
	processTimeout = 5 * time.Minute
	// processSweepInterval は「処理中」の動画を拾い直す間隔。保存の直後に積み損ねたもの・
	// サーバーの再起動で途中になったもの・やり直しの時刻が来たものを拾う。
	processSweepInterval = time.Minute
	processQueueSize     = 64
)

// Processor は作り直しを裏で順番に行う。cmd/server で1つ作り、Run を回す。
type Processor struct {
	d     ProcessorDeps
	queue chan int64

	mu       sync.Mutex
	inFlight map[int64]bool
}

func NewProcessor(d ProcessorDeps) *Processor {
	if d.Workers <= 0 {
		d.Workers = 1
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	return &Processor{d: d, queue: make(chan int64, processQueueSize), inFlight: map[int64]bool{}}
}

// Enqueue は保存が確定した動画を作り直しの列に積む。列が埋まっていれば積まずに戻る
// （次の見回りで拾われる）。要求の処理を待たせないため、ここでは待たない。
func (p *Processor) Enqueue(mediaID int64) {
	select {
	case p.queue <- mediaID:
	default:
	}
}

// Run は ctx が終わるまで作り直しを回す。終わるときは作業中のものを打ち切って戻る
// （打ち切ったものは失敗として数えず、次に起動したときの見回りで拾い直す）。
func (p *Processor) Run(ctx context.Context) {
	var wg sync.WaitGroup
	for range p.d.Workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-ctx.Done():
					return
				case id := <-p.queue:
					p.handle(ctx, id)
				}
			}
		}()
	}
	p.sweep(ctx)
	t := time.NewTicker(processSweepInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			wg.Wait()
			return
		case <-t.C:
			p.sweep(ctx)
		}
	}
}

func (p *Processor) sweep(ctx context.Context) {
	ids, err := p.d.Videos.ListVideosToProcess(ctx, p.d.Now(), processQueueSize)
	if err != nil {
		if ctx.Err() == nil {
			logger.Log.Error().Err(err).Str("component", "video_process").Msg("failed to list videos to process")
		}
		return
	}
	for _, id := range ids {
		p.Enqueue(id)
	}
}

// handle は同じ動画を2つの作業で同時に扱わないようにして ProcessOne を呼ぶ
// （保存の直後に積んだものと、見回りで拾ったものが重なりうる）。
func (p *Processor) handle(ctx context.Context, id int64) {
	p.mu.Lock()
	if p.inFlight[id] {
		p.mu.Unlock()
		return
	}
	p.inFlight[id] = true
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		delete(p.inFlight, id)
		p.mu.Unlock()
	}()
	_ = p.ProcessOne(ctx, id)
}

// ProcessOne は動画1本を作り直す。失敗は記録してから返す（Run からは結果を見ない）。
func (p *Processor) ProcessOne(ctx context.Context, mediaID int64) error {
	log := logger.Log.With().Str("component", "video_process").Int64("media_id", mediaID).Logger()
	v, _, err := p.d.Videos.GetVideo(ctx, mediaID)
	if err != nil {
		log.Error().Err(err).Msg("failed to load a video to process")
		return err
	}
	// 消えた・既に済んだ・外された・実体を消したものは作り直さない。
	if v == nil || v.Processing != model.VideoPending || v.RemovedAt != nil || v.PurgedAt != nil {
		return nil
	}
	start := p.d.Now()
	newKey, err := p.process(ctx, v)
	if err == nil {
		if newKey == "" {
			return nil
		}
		log.Info().Str("storage_key", newKey).Dur("took", p.d.Now().Sub(start)).Msg("re-encoded a video")
		return nil
	}
	if ctx.Err() != nil {
		// サーバーの停止で打ち切った。失敗として数えず、次の起動で拾い直す。
		return ctx.Err()
	}
	failed, recErr := p.d.Videos.RecordVideoProcessFailure(ctx, mediaID, err.Error(),
		p.d.Now().Add(processRetryDelay), processMaxAttempts)
	if recErr != nil {
		log.Error().Err(recErr).Msg("failed to record a video processing failure")
	}
	if failed {
		log.Error().Err(err).Msg("gave up re-encoding a video; it will not be playable")
	} else {
		log.Warn().Err(err).Msg("failed to re-encode a video; will retry")
	}
	return err
}

// errSourceChanged は読んだ元のファイルが登録した大きさと違うこと。
var errSourceChanged = errors.New("the source video does not match the recorded size")

// process は読み込み・作り直し・書き込み・差し替えを行い、新しいキーを返す。
func (p *Processor) process(ctx context.Context, v *model.Video) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, processTimeout)
	defer cancel()
	// 元のキーは最初に控える（差し替えた後に消すのは、読んだ元のファイルでなければならない）。
	oldKey := v.StorageKey

	src, _, err := p.d.Store.ObjectHead(ctx, oldKey, p.d.MaxBytes+1)
	if err != nil {
		return "", fmt.Errorf("read the source video: %w", err)
	}
	if int64(len(src)) != v.SizeBytes {
		return "", errSourceChanged
	}
	out, probe, err := p.d.Transcoder.Transcode(ctx, src, model.VideoProbe{
		SizeBytes: v.SizeBytes, DurationMs: v.DurationMs, Width: v.Width, Height: v.Height,
		FPSMilli: v.FPSMilli, HasAudio: v.HasAudio,
	})
	if err != nil {
		return "", fmt.Errorf("re-encode: %w", err)
	}
	probe.SizeBytes = int64(len(out))

	newKey, err := p.d.NewKey(oldKey)
	if err != nil {
		return "", fmt.Errorf("make a key for the re-encoded video: %w", err)
	}
	if err := p.d.Store.PutObject(ctx, newKey, "video/mp4", out); err != nil {
		// 途中まで書けていることがあるので消しておく。
		_ = p.d.Store.DeleteObject(context.WithoutCancel(ctx), newKey)
		return "", fmt.Errorf("store the re-encoded video: %w", err)
	}
	ok, err := p.d.Videos.MarkVideoProcessed(ctx, v.MediaID, oldKey, repository.VideoProcessed{StorageKey: newKey, Probe: probe})
	if err != nil || !ok {
		// 差し替えなかったので、作ったファイルはどこからも参照されない。
		_ = p.d.Store.DeleteObject(context.WithoutCancel(ctx), newKey)
		if err != nil {
			return "", fmt.Errorf("record the re-encoded video: %w", err)
		}
		// その間に外された・消された。作り直す必要は無くなったので失敗としない。
		return "", nil
	}
	// 作り直す前のファイルは用済み。消せなくても差し替えは成立している（参照されない
	// ファイルが残るだけ）ので、ログに残して先へ進む。
	if err := p.d.Store.DeleteObject(context.WithoutCancel(ctx), oldKey); err != nil {
		logger.Log.Error().Err(err).Str("component", "video_process").Int64("media_id", v.MediaID).
			Str("storage_key", oldKey).Msg("failed to delete the original video after re-encoding; the file is now unreferenced")
	}
	return newKey, nil
}
