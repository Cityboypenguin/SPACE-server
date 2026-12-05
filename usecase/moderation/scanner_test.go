package moderation

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/color/palette"
	"image/gif"
	"image/jpeg"
	"image/png"
	"testing"
	"time"

	"github.com/Cityboypenguin/SPACE-server/model"
)

// --- 偽物 ---------------------------------------------------------------------------

type fakeRepo struct {
	policies   []model.ModerationPolicy
	candidates map[model.ModerationMediaKind][]model.ModerationCandidate
	saved      []model.ModerationScan
	savedFr    [][]model.ModerationFrame
	failures   []string
}

func (r *fakeRepo) ListModerationPolicies(context.Context) ([]model.ModerationPolicy, error) {
	return r.policies, nil
}

func (r *fakeRepo) ListModerationCandidates(_ context.Context, kind model.ModerationMediaKind, _ string, _ time.Time, _, limit int) ([]model.ModerationCandidate, error) {
	cs := r.candidates[kind]
	r.candidates[kind] = nil
	return cs[:min(len(cs), limit)], nil
}

func (r *fakeRepo) SaveModerationScan(_ context.Context, scan model.ModerationScan, frames []model.ModerationFrame, _ time.Time) error {
	r.saved = append(r.saved, scan)
	r.savedFr = append(r.savedFr, frames)
	return nil
}

func (r *fakeRepo) RecordModerationFailure(_ context.Context, c model.ModerationCandidate, _, msg string, _, _ time.Time) error {
	r.failures = append(r.failures, fmt.Sprintf("%d: %s", c.MediaID, msg))
	return nil
}

func (r *fakeRepo) ModerationActivity(context.Context, time.Time, int) (map[model.ModerationMediaKind]model.ModerationActivity, error) {
	return map[model.ModerationMediaKind]model.ModerationActivity{model.ModerationImage: {Scanned: 3, GaveUp: 1}}, nil
}

// fakeSwitches は管理画面のスイッチ。reads を数え、flipAfter 回目の読み込みの後に画像を止める。
type fakeSwitches struct {
	on        map[string]bool
	reads     int
	flipAfter int
	updatedAt int64
}

func (s *fakeSwitches) GetBool(_ context.Context, key string) (bool, error) {
	s.reads++
	v := s.on[key]
	if s.flipAfter > 0 && s.reads == s.flipAfter {
		s.on[SettingImageEnabled] = false
	}
	return v, nil
}

func (s *fakeSwitches) Update(_ context.Context, key, value string, at int64) error {
	s.on[key] = value == "true"
	s.updatedAt = at
	return nil
}

// fakeClassifier は送られた JPEG の、左上の画素の赤の強さを点数にする（赤いほど高い）。
type fakeClassifier struct {
	version     string
	unavailable bool
	calls       [][][]byte
}

func (c *fakeClassifier) ModelVersion(context.Context) (string, error) {
	if c.unavailable {
		return "", fmt.Errorf("%w: connection refused", ErrUnavailable)
	}
	return c.version, nil
}

func (c *fakeClassifier) Classify(_ context.Context, jpegs [][]byte) (Classification, error) {
	c.calls = append(c.calls, jpegs)
	if c.unavailable {
		return Classification{}, fmt.Errorf("%w: connection refused", ErrUnavailable)
	}
	out := Classification{ModelVersion: c.version}
	for _, j := range jpegs {
		img, err := jpeg.Decode(bytes.NewReader(j))
		if err != nil {
			return Classification{}, fmt.Errorf("not a JPEG: %w", err)
		}
		r, _, _, _ := img.At(0, 0).RGBA()
		score := float64(r>>8) / 255
		out.Frames = append(out.Frames, ClassifiedFrame{
			Scores: map[string]float64{"sexual": score}, Detail: map[string]float64{"fake": score},
			PDQ: make([]byte, 32), PDQQuality: 100, Embedding: make([]byte, 1024),
		})
	}
	return out, nil
}

type fakeFrames struct{ frames [][]byte }

func (f *fakeFrames) ExtractFrames(context.Context, []byte) ([][]byte, error) { return f.frames, nil }

func solid(t *testing.T, c color.Color, w, h int) image.Image {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.Set(x, y, c)
		}
	}
	return img
}

func jpegOf(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func pngOf(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

var (
	red   = color.RGBA{255, 0, 0, 255}
	black = color.RGBA{0, 0, 0, 255}
)

func shadowPolicies() []model.ModerationPolicy {
	return []model.ModerationPolicy{
		{MediaKind: model.ModerationVideo, Category: "sexual", Mode: model.ModerationShadow, NotifyThreshold: 0.8, HoldThreshold: 0.95, MinFrames: 1},
		{MediaKind: model.ModerationImage, Category: "sexual", Mode: model.ModerationShadow, NotifyThreshold: 0.8, HoldThreshold: 0.95, MinFrames: 1},
	}
}

// --- テスト -------------------------------------------------------------------------

func TestSweep_ScansImagesAndVideos(t *testing.T) {
	files := map[string][]byte{
		"media/1/red.png":          pngOf(t, solid(t, red, 1200, 800)),
		"videos/1/v.mp4":           []byte("video"),
		"video-thumbnails/1/t.jpg": jpegOf(t, solid(t, black, 64, 36)),
	}
	repo := &fakeRepo{
		policies: shadowPolicies(),
		candidates: map[model.ModerationMediaKind][]model.ModerationCandidate{
			model.ModerationImage: {{MediaID: 1, Kind: model.ModerationImage, Placement: model.MediaPlacementPost, TargetID: 9,
				StorageKey: "media/1/red.png", ContentType: "image/png"}},
			model.ModerationVideo: {{MediaID: 2, Kind: model.ModerationVideo, Placement: model.MediaPlacementPost, TargetID: 10,
				StorageKey: "videos/1/v.mp4", ContentType: "video/mp4", ThumbnailKey: "video-thumbnails/1/t.jpg"}},
		},
	}
	cls := &fakeClassifier{version: "v1"}
	s := NewScanner(Deps{
		Repo: repo, Classifier: cls,
		Frames: &fakeFrames{frames: [][]byte{jpegOf(t, solid(t, black, 32, 32)), jpegOf(t, solid(t, red, 32, 32))}},
		Read: func(_ context.Context, key string, _ int64) ([]byte, error) {
			if b, ok := files[key]; ok {
				return b, nil
			}
			return nil, errors.New("not found")
		},
		MaxVideoBytes: 1 << 20, MaxImageBytes: 1 << 20, MaxThumbnailBytes: 1 << 20,
	})
	if n := s.Sweep(context.Background()); n != 2 {
		t.Fatalf("scanned %d, want 2", n)
	}
	if len(repo.failures) != 0 {
		t.Fatalf("failures: %v", repo.failures)
	}
	// 動画が先（種類の順）。サムネイルが 0 番、コマが 1 番から。2 番のコマが赤い。
	video, frames := repo.saved[0], repo.savedFr[0]
	if video.Candidate.MediaID != 2 || video.FrameCount != 3 || frames[0].FrameNo != 0 || frames[2].FrameNo != 2 {
		t.Fatalf("video scan = %+v, frames = %d", video, len(frames))
	}
	if video.Summary.TopFrame["sexual"] != 2 || video.Outcome.Action != model.ModerationActionHold || video.Outcome.Effective() {
		t.Fatalf("video outcome = %+v (top frame %d), want a recorded hold on frame 2", video.Outcome, video.Summary.TopFrame["sexual"])
	}
	// 画像は長辺 512 に縮めて送る。
	image := repo.saved[1]
	if image.Candidate.MediaID != 1 || image.FrameCount != 1 || repo.savedFr[1][0].FrameNo != 1 {
		t.Fatalf("image scan = %+v", image)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(cls.calls[1][0]))
	if err != nil || cfg.Width != 512 || cfg.Height != 341 {
		t.Fatalf("sent image = %dx%d (%v), want 512x341", cfg.Width, cfg.Height, err)
	}
}

func TestSweep_SkipsWhenModeratorIsDown(t *testing.T) {
	repo := &fakeRepo{policies: shadowPolicies(), candidates: map[model.ModerationMediaKind][]model.ModerationCandidate{
		model.ModerationImage: {{MediaID: 1, Kind: model.ModerationImage, StorageKey: "k", ContentType: "image/png"}},
	}}
	s := NewScanner(Deps{Repo: repo, Classifier: &fakeClassifier{unavailable: true},
		Read: func(context.Context, string, int64) ([]byte, error) { return nil, nil }})
	if n := s.Sweep(context.Background()); n != 0 {
		t.Fatalf("scanned %d, want 0", n)
	}
	if len(repo.failures) != 0 || len(repo.saved) != 0 {
		t.Fatal("an unreachable moderator must not be recorded as a failure")
	}
}

func TestSweep_OffPoliciesDoNothing(t *testing.T) {
	policies := shadowPolicies()
	for i := range policies {
		policies[i].Mode = model.ModerationOff
	}
	cls := &fakeClassifier{version: "v1"}
	repo := &fakeRepo{policies: policies, candidates: map[model.ModerationMediaKind][]model.ModerationCandidate{}}
	if n := NewScanner(Deps{Repo: repo, Classifier: cls}).Sweep(context.Background()); n != 0 || len(cls.calls) != 0 {
		t.Fatalf("scanned %d with %d calls, want nothing", n, len(cls.calls))
	}
}

func TestScanOne_RecordsFailures(t *testing.T) {
	repo := &fakeRepo{policies: shadowPolicies()}
	s := NewScanner(Deps{Repo: repo, Classifier: &fakeClassifier{version: "v1"},
		Read:          func(context.Context, string, int64) ([]byte, error) { return []byte("not an image"), nil },
		MaxImageBytes: 1 << 20})
	c := model.ModerationCandidate{MediaID: 7, Kind: model.ModerationImage, StorageKey: "k", ContentType: "image/png"}
	if err := s.ScanOne(context.Background(), repo.policies, "v1", c); err == nil {
		t.Fatal("want an error for a broken image")
	}
	if len(repo.failures) != 1 {
		t.Fatalf("failures = %v, want 1", repo.failures)
	}
}

func TestScanOne_RejectsOversizedFiles(t *testing.T) {
	repo := &fakeRepo{policies: shadowPolicies()}
	s := NewScanner(Deps{Repo: repo, Classifier: &fakeClassifier{version: "v1"},
		Read:          func(_ context.Context, _ string, limit int64) ([]byte, error) { return make([]byte, limit), nil },
		MaxImageBytes: 10})
	c := model.ModerationCandidate{MediaID: 7, Kind: model.ModerationImage, StorageKey: "k", ContentType: "image/png"}
	if err := s.ScanOne(context.Background(), repo.policies, "v1", c); err == nil || len(repo.failures) != 1 {
		t.Fatalf("err = %v, failures = %v; want an oversized file to fail", err, repo.failures)
	}
}

func TestImageFrames_AnimatedGIF(t *testing.T) {
	g := &gif.GIF{}
	for i := range 25 {
		frame := image.NewPaletted(image.Rect(0, 0, 40, 30), palette.Plan9)
		c := black
		if i == 24 {
			// 最後のコマにだけ赤（後ろに隠したものを見落とさない）。
			c = red
		}
		for y := range 30 {
			for x := range 40 {
				frame.Set(x, y, c)
			}
		}
		g.Image = append(g.Image, frame)
		g.Delay = append(g.Delay, 10)
	}
	var buf bytes.Buffer
	if err := gif.EncodeAll(&buf, g); err != nil {
		t.Fatal(err)
	}
	frames, err := ImageFrames("image/gif", buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if len(frames) != maxGIFFrames {
		t.Fatalf("got %d frames, want %d", len(frames), maxGIFFrames)
	}
	last, err := jpeg.Decode(bytes.NewReader(frames[len(frames)-1]))
	if err != nil {
		t.Fatal(err)
	}
	if r, _, _, _ := last.At(5, 5).RGBA(); r>>8 < 200 {
		t.Fatalf("the last frame must be included (red = %d)", r>>8)
	}
}

func TestImageFrames_RejectsUnsupported(t *testing.T) {
	if _, err := ImageFrames("image/svg+xml", []byte("<svg/>")); !errors.Is(err, errUnsupportedImage) {
		t.Fatalf("err = %v, want errUnsupportedImage", err)
	}
}

func TestKeepTopEmbeddings(t *testing.T) {
	frames := make([]model.ModerationFrame, 8)
	for i := range frames {
		frames[i] = model.ModerationFrame{FrameNo: i, Scores: map[string]float64{"sexual": float64(i) / 10}, Embedding: []byte{1}}
	}
	keepTopEmbeddings(frames, 3)
	for i, f := range frames {
		if kept := f.Embedding != nil; kept != (i >= 5) {
			t.Fatalf("frame %d kept=%v", i, kept)
		}
	}
}
