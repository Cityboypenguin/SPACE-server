// Package moderation は投稿された画像・動画を AI で判定し、記録する（docs/content-moderation.md）。
//
// 第1段階（試作）では判定して記録するだけで、利用者の見え方は変えない。ポリシーを
// review・auto にしても、通知・保留・処分はまだ行わない（段階 1.5 で作る。その旨をログに残す）。
//
// 判定は moderator（別のコンテナー）が行う。ここでは判定を待っているものを選び、
// 動画からコマを抜き、画像を JPEG にして送り、結果をポリシーに照らして保存する。
// 動画の作り直しと同じく、裏で1件ずつ順に行い、見回りで拾い直す。
package moderation

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/Cityboypenguin/SPACE-server/internal/logger"
	"github.com/Cityboypenguin/SPACE-server/model"
	"github.com/Cityboypenguin/SPACE-server/repository"
)

// ErrUnavailable は moderator に届かない（起動していない・止まっている）こと。
// このときは失敗として数えず、次の見回りまで待つ。
var ErrUnavailable = errors.New("the moderator is unavailable")

// ClassifiedFrame は moderator が返した1枚ぶんの結果。
type ClassifiedFrame struct {
	Scores     map[string]float64
	Detail     map[string]float64
	PDQ        []byte
	PDQQuality int
	Embedding  []byte
}

// Classification は moderator の判定の結果。Frames は送った順。
type Classification struct {
	ModelVersion string
	Frames       []ClassifiedFrame
}

// Classifier は moderator の口（infra/moderator が実装する）。
type Classifier interface {
	// ModelVersion は今のモデルの版。届かなければ ErrUnavailable を包んで返す。
	ModelVersion(ctx context.Context) (string, error)
	// Classify は JPEG を判定する。届かなければ ErrUnavailable を包んで返す。
	Classify(ctx context.Context, jpegs [][]byte) (Classification, error)
}

// FrameExtractor は動画からコマを抜き出す口（infra/ffmpeg が実装する）。
type FrameExtractor interface {
	ExtractFrames(ctx context.Context, src []byte) ([][]byte, error)
}

// ReadObject はキーのファイルを最大 limit バイト読む。画像・動画で置き場が違うので、
// どの置き場から読むかは呼ぶ側（cmd/server）がキーで決める。
type ReadObject func(ctx context.Context, key string, limit int64) ([]byte, error)

type Deps struct {
	Repo       repository.ModerationRepository
	Classifier Classifier
	// Trained は学習した分類器（classifiers.go）。nil か、版の合うものが無ければ moderator の点数を使う。
	Trained ClassifierSource
	// Switches は管理画面のスイッチ（動画・画像ごとに止める・動かす）。判定の1件ごとに読み直す。
	// nil なら常に動かす（試験用）。
	Switches Switches
	// Frames が nil なら動画は判定しない（ffmpeg が無い開発環境）。
	Frames FrameExtractor
	Read   ReadObject
	// MaxVideoBytes・MaxImageBytes・MaxThumbnailBytes は読む大きさの上限（受け入れの上限と同じ）。
	MaxVideoBytes     int64
	MaxImageBytes     int64
	MaxThumbnailBytes int64
	// BatchSize は1回の見回りで種類ごとに拾う件数。0 以下なら 10。
	BatchSize int
	// Interval は待っているものが無いときの見回りの間隔。0 以下なら1分。
	Interval time.Duration
	Now      func() time.Time
}

const (
	// maxAttempts は判定を試す回数。これだけ失敗したら、モデルの版が変わるまで判定しない。
	maxAttempts = 3
	// retryDelay は失敗した後に次に試すまでの間隔（回数に比例して延ばす）。
	retryDelay = 2 * time.Minute
	// scanTimeout は1件の判定（読み込み・コマの抜き出し・判定・保存）にかけてよい時間。
	scanTimeout = 5 * time.Minute
	// keepEmbeddings は特徴量を保存するコマの数（点数の高い順）。
	keepEmbeddings = 5
	// backlogPause は待っているものが続くときの、見回りの間の休み（API に CPU を譲る）。
	backlogPause = 2 * time.Second
)

// Scanner は判定を裏で順に行う。cmd/server で1つ作り、Run を回す。
type Scanner struct {
	d Deps
}

func NewScanner(d Deps) *Scanner {
	if d.BatchSize <= 0 {
		d.BatchSize = 10
	}
	if d.Interval <= 0 {
		d.Interval = time.Minute
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	return &Scanner{d: d}
}

// Run は ctx が終わるまで見回りを続ける。
func (s *Scanner) Run(ctx context.Context) {
	for {
		n := s.Sweep(ctx)
		wait := s.d.Interval
		if n > 0 {
			wait = backlogPause
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// Sweep は判定を待っているものを種類ごとに最大 BatchSize 件判定し、判定した件数を返す。
func (s *Scanner) Sweep(ctx context.Context) int {
	log := logger.Log.With().Str("component", "moderation").Logger()
	policies, err := s.d.Repo.ListModerationPolicies(ctx)
	if err != nil {
		if ctx.Err() == nil {
			log.Error().Err(err).Msg("failed to load the moderation policies")
		}
		return 0
	}
	kinds := []model.ModerationMediaKind{}
	for _, k := range []model.ModerationMediaKind{model.ModerationVideo, model.ModerationImage} {
		if !model.ModerationEnabled(k, policies) || (k == model.ModerationVideo && s.d.Frames == nil) {
			continue
		}
		on, err := s.switchedOn(ctx, k)
		if err != nil {
			if ctx.Err() == nil {
				log.Error().Err(err).Str("kind", string(k)).Msg("failed to read the moderation switch")
			}
			continue
		}
		if on {
			kinds = append(kinds, k)
		}
	}
	if len(kinds) == 0 {
		return 0
	}
	version, err := s.d.Classifier.ModelVersion(ctx)
	if err != nil {
		if ctx.Err() == nil {
			log.Warn().Err(err).Msg("the moderator is not reachable; skipping this round")
		}
		return 0
	}
	done := 0
	for _, kind := range kinds {
		candidates, err := s.d.Repo.ListModerationCandidates(ctx, kind, version, s.d.Now(), maxAttempts, s.d.BatchSize)
		if err != nil {
			if ctx.Err() == nil {
				log.Error().Err(err).Str("kind", string(kind)).Msg("failed to list media to scan")
			}
			return done
		}
		for i, c := range candidates {
			if ctx.Err() != nil {
				return done
			}
			// 管理画面で止められたら、判定中の1件が終わったところで止める。
			if i > 0 {
				if on, err := s.switchedOn(ctx, kind); err != nil || !on {
					break
				}
			}
			err := s.ScanOne(ctx, policies, version, c)
			if errors.Is(err, ErrUnavailable) {
				return done
			}
			done++
		}
	}
	return done
}

// ScanOne は1件を判定して保存する。失敗は記録してから返す（届かないときは記録しない）。
func (s *Scanner) ScanOne(ctx context.Context, policies []model.ModerationPolicy, version string, c model.ModerationCandidate) error {
	log := logger.Log.With().Str("component", "moderation").Int64("media_id", c.MediaID).Str("kind", string(c.Kind)).Logger()
	start := s.d.Now()
	scan, frames, err := s.scan(ctx, policies, version, c)
	if err == nil {
		scan.Took = s.d.Now().Sub(start)
		if err = s.d.Repo.SaveModerationScan(ctx, scan, frames, s.d.Now()); err == nil {
			ev := log.Info()
			if scan.Outcome.Effective() {
				// 段階 1.5（通知・保留・処分）はまだ無い。設定だけ先に変えられたときに気付けるように。
				ev = log.Warn().Bool("not_implemented", true)
			}
			ev.Str("action", string(scan.Outcome.Action)).Str("category", scan.Outcome.Category).
				Str("mode", string(scan.Outcome.Mode)).Int("frames", scan.FrameCount).
				Dur("took", scan.Took).Msg("scanned")
			return nil
		}
	}
	if errors.Is(err, ErrUnavailable) || ctx.Err() != nil {
		// 届かない・サーバーの停止で打ち切った。失敗として数えず、次の見回りで拾い直す。
		return err
	}
	next := s.d.Now().Add(retryDelay * time.Duration(c.Attempts+1))
	if recErr := s.d.Repo.RecordModerationFailure(ctx, c, version, err.Error(), s.d.Now(), next); recErr != nil {
		log.Error().Err(recErr).Msg("failed to record a moderation failure")
	}
	log.Warn().Err(err).Int("attempt", c.Attempts+1).Msg("failed to scan")
	return err
}

func (s *Scanner) scan(ctx context.Context, policies []model.ModerationPolicy, version string, c model.ModerationCandidate) (model.ModerationScan, []model.ModerationFrame, error) {
	ctx, cancel := context.WithTimeout(ctx, scanTimeout)
	defer cancel()

	jpegs, firstFrameNo, err := s.frames(ctx, c)
	if err != nil {
		return model.ModerationScan{}, nil, err
	}
	result, err := s.d.Classifier.Classify(ctx, jpegs)
	if err != nil {
		return model.ModerationScan{}, nil, fmt.Errorf("classify: %w", err)
	}
	if len(result.Frames) != len(jpegs) {
		return model.ModerationScan{}, nil, fmt.Errorf("the moderator returned %d results for %d images", len(result.Frames), len(jpegs))
	}
	if result.ModelVersion != version {
		// 見回りの途中で moderator が別のモデルで起動し直した。次の見回りで新しい版として拾い直す。
		return model.ModerationScan{}, nil, fmt.Errorf("%w: the model version changed from %s to %s", ErrUnavailable, version, result.ModelVersion)
	}

	var trained map[string]string
	if s.d.Trained != nil {
		set := s.d.Trained.Classifiers()
		warnStaleClassifiers(set, version)
		if trained, err = applyClassifiers(result.Frames, set, version); err != nil {
			// 特徴量が読めない（moderator の不具合）。学習した分類器は使わずに記録する。
			logger.Log.Warn().Err(err).Str("component", "moderation").Int64("media_id", c.MediaID).
				Msg("could not apply the trained classifiers; using the moderator's scores")
			trained = nil
		}
	}

	frames := make([]model.ModerationFrame, len(result.Frames))
	for i, f := range result.Frames {
		frames[i] = model.ModerationFrame{
			FrameNo: firstFrameNo + i, Scores: f.Scores, Detail: f.Detail,
			PDQ: f.PDQ, PDQQuality: f.PDQQuality, Embedding: f.Embedding,
		}
	}
	keepTopEmbeddings(frames, keepEmbeddings)

	summary := model.SummarizeModeration(frames, model.NotifyThresholds(c.Kind, policies))
	return model.ModerationScan{
		Candidate:    c,
		ModelVersion: version,
		Summary:      summary,
		FrameCount:   len(frames),
		Classifiers:  trained,
		Outcome:      model.DecideModeration(c.Kind, policies, summary),
	}, frames, nil
}

// frames は判定に送る JPEG と、最初のコマの番号を返す。
// 動画はサムネイルを 0 番、抜き出したコマを 1 番から。画像は 1 番から。
func (s *Scanner) frames(ctx context.Context, c model.ModerationCandidate) ([][]byte, int, error) {
	switch c.Kind {
	case model.ModerationImage:
		data, err := s.read(ctx, c.StorageKey, s.d.MaxImageBytes)
		if err != nil {
			return nil, 0, err
		}
		jpegs, err := ImageFrames(c.ContentType, data)
		if err != nil {
			return nil, 0, fmt.Errorf("prepare the image: %w", err)
		}
		return jpegs, 1, nil
	case model.ModerationVideo:
		if s.d.Frames == nil {
			return nil, 0, fmt.Errorf("%w: ffmpeg is not available", ErrUnavailable)
		}
		video, err := s.read(ctx, c.StorageKey, s.d.MaxVideoBytes)
		if err != nil {
			return nil, 0, err
		}
		frames, err := s.d.Frames.ExtractFrames(ctx, video)
		if err != nil {
			return nil, 0, fmt.Errorf("extract frames: %w", err)
		}
		// サムネイルは端末が作った画像で、動画の1コマである保証が無いので必ず見る。
		// 読めなくてもコマの判定は続ける（サムネイルは無しで 1 番から）。
		if c.ThumbnailKey != "" {
			thumb, err := s.read(ctx, c.ThumbnailKey, s.d.MaxThumbnailBytes)
			if err == nil {
				var tj [][]byte
				if tj, err = ImageFrames("image/jpeg", thumb); err == nil && len(tj) == 1 {
					return append([][]byte{tj[0]}, frames...), 0, nil
				}
			}
			logger.Log.Warn().Err(err).Str("component", "moderation").Int64("media_id", c.MediaID).
				Msg("could not scan the video thumbnail; scanning the frames only")
		}
		return frames, 1, nil
	}
	return nil, 0, fmt.Errorf("unknown kind: %s", c.Kind)
}

func (s *Scanner) read(ctx context.Context, key string, limit int64) ([]byte, error) {
	data, err := s.d.Read(ctx, key, limit+1)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", key, err)
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%s is larger than %d bytes", key, limit)
	}
	return data, nil
}

// keepTopEmbeddings は特徴量を点数（カテゴリの最大）の高い n コマぶんだけ残す。
func keepTopEmbeddings(frames []model.ModerationFrame, n int) {
	idx := make([]int, len(frames))
	for i := range idx {
		idx[i] = i
	}
	top := func(f model.ModerationFrame) float64 {
		best := 0.0
		for _, v := range f.Scores {
			best = max(best, v)
		}
		return best
	}
	sort.SliceStable(idx, func(a, b int) bool { return top(frames[idx[a]]) > top(frames[idx[b]]) })
	for rank, i := range idx {
		if rank >= n {
			frames[i].Embedding = nil
		}
	}
}
