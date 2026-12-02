package video

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Cityboypenguin/SPACE-server/internal/apperr"
	"github.com/Cityboypenguin/SPACE-server/model"
	"github.com/Cityboypenguin/SPACE-server/repository"
)

// --- 作り直しの偽物 ------------------------------------------------------------

// processVideos は作り直しが使うリポジトリの口の偽物。
type processVideos struct {
	mu       sync.Mutex
	byID     map[int64]*model.Video
	toList   []int64
	attempts map[int64]int
	lastErr  map[int64]string
	// markResult が偽なら MarkVideoProcessed は書き換えない（その間に外された・消された）。
	markResult bool
	markErr    error
}

func newProcessVideos() *processVideos {
	return &processVideos{byID: map[int64]*model.Video{}, attempts: map[int64]int{}, lastErr: map[int64]string{}, markResult: true}
}

func (f *processVideos) GetVideo(_ context.Context, id int64) (*model.Video, *model.VideoParent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.byID[id], &model.VideoParent{Kind: model.VideoParentPost, ID: 1}, nil
}
func (f *processVideos) ListVideosToProcess(context.Context, time.Time, int) ([]int64, error) {
	return f.toList, nil
}
func (f *processVideos) MarkVideoProcessed(_ context.Context, id int64, oldKey string, p repository.VideoProcessed) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.markErr != nil {
		return false, f.markErr
	}
	v := f.byID[id]
	if !f.markResult || v == nil || v.StorageKey != oldKey || v.Processing != model.VideoPending {
		return false, nil
	}
	v.StorageKey = p.StorageKey
	v.SizeBytes = p.Probe.SizeBytes
	v.Width, v.Height = p.Probe.Width, p.Probe.Height
	v.Processing = model.VideoReady
	return true, nil
}
func (f *processVideos) RecordVideoProcessFailure(_ context.Context, id int64, msg string, _ time.Time, maxAttempts int) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.attempts[id]++
	f.lastErr[id] = msg
	if f.attempts[id] >= maxAttempts {
		f.byID[id].Processing = model.VideoFailed
		return true, nil
	}
	return false, nil
}

type processStore struct {
	mu      sync.Mutex
	objects map[string][]byte
	deleted []string
	putErr  error
}

func (s *processStore) ObjectHead(_ context.Context, key string, limit int64) ([]byte, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.objects[key]
	if !ok {
		return nil, "", errors.New("not found")
	}
	if int64(len(b)) > limit {
		b = b[:limit]
	}
	return bytes.Clone(b), "etag", nil
}
func (s *processStore) PutObject(_ context.Context, key, _ string, body []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.putErr != nil {
		return s.putErr
	}
	s.objects[key] = bytes.Clone(body)
	return nil
}
func (s *processStore) DeleteObject(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deleted = append(s.deleted, key)
	delete(s.objects, key)
	return nil
}

// fakeTranscoder は元のファイルの前に印を付けて返す（「作り直したもの」と区別できるように）。
type fakeTranscoder struct {
	mu    sync.Mutex
	calls int
	err   error
	// block が閉じられるまで返さない（ctx が終われば返す）。
	block chan struct{}
}

func (t *fakeTranscoder) Transcode(ctx context.Context, src []byte, in model.VideoProbe) ([]byte, model.VideoProbe, error) {
	t.mu.Lock()
	t.calls++
	t.mu.Unlock()
	if t.block != nil {
		select {
		case <-t.block:
		case <-ctx.Done():
			return nil, model.VideoProbe{}, ctx.Err()
		}
	}
	if t.err != nil {
		return nil, model.VideoProbe{}, t.err
	}
	out := append([]byte("reencoded:"), src...)
	return out, model.VideoProbe{DurationMs: in.DurationMs, Width: 1280, Height: 720, FPSMilli: 30_000, HasAudio: in.HasAudio}, nil
}

type processHarness struct {
	p          *Processor
	videos     *processVideos
	store      *processStore
	transcoder *fakeTranscoder
}

func newProcessHarness() *processHarness {
	h := &processHarness{videos: newProcessVideos(), store: &processStore{objects: map[string][]byte{}}, transcoder: &fakeTranscoder{}}
	n := 0
	h.p = NewProcessor(ProcessorDeps{
		Videos:     h.videos,
		Store:      h.store,
		Transcoder: h.transcoder,
		NewKey: func(old string) (string, error) {
			n++
			return strings.TrimSuffix(old, ".mp4") + "-re" + string(rune('0'+n)) + ".mp4", nil
		},
		MaxBytes: 25_000_000,
		Now:      func() time.Time { return testNow },
	})
	return h
}

// addPending は作り直す前の動画と、その元のファイルを置く。
func (h *processHarness) addPending(id int64) *model.Video {
	src := []byte("original-upload-bytes")
	v := &model.Video{MediaID: id, StorageKey: "videos/1/orig.mp4", SizeBytes: int64(len(src)),
		DurationMs: 10_000, Width: 1280, Height: 720, HasAudio: true, Processing: model.VideoPending}
	h.videos.byID[id] = v
	h.store.objects[v.StorageKey] = src
	return v
}

// --- 作り直し ------------------------------------------------------------------

func TestProcessOne_ReplacesTheFileAndDeletesTheOriginal(t *testing.T) {
	h := newProcessHarness()
	v := h.addPending(1)
	if err := h.p.ProcessOne(context.Background(), 1); err != nil {
		t.Fatalf("ProcessOne: %v", err)
	}
	if v.Processing != model.VideoReady || v.StorageKey != "videos/1/orig-re1.mp4" {
		t.Fatalf("video = %+v", v)
	}
	if got := string(h.store.objects[v.StorageKey]); got != "reencoded:original-upload-bytes" {
		t.Errorf("stored = %q", got)
	}
	if v.SizeBytes != int64(len("reencoded:original-upload-bytes")) {
		t.Errorf("size = %d; must be the size of the re-encoded file", v.SizeBytes)
	}
	if _, ok := h.store.objects["videos/1/orig.mp4"]; ok {
		t.Error("the original upload was kept")
	}
}

func TestProcessOne_SkipsVideosThatNeedNoWork(t *testing.T) {
	removed := testNow
	cases := map[string]func(v *model.Video){
		"already ready": func(v *model.Video) { v.Processing = model.VideoReady },
		"failed":        func(v *model.Video) { v.Processing = model.VideoFailed },
		"removed":       func(v *model.Video) { v.RemovedAt = &removed },
		"purged":        func(v *model.Video) { v.PurgedAt = &removed },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			h := newProcessHarness()
			mutate(h.addPending(1))
			if err := h.p.ProcessOne(context.Background(), 1); err != nil {
				t.Fatalf("ProcessOne: %v", err)
			}
			if h.transcoder.calls != 0 {
				t.Error("re-encoded a video that needs no work")
			}
		})
	}
	h := newProcessHarness()
	if err := h.p.ProcessOne(context.Background(), 404); err != nil || h.transcoder.calls != 0 {
		t.Errorf("missing video: err=%v calls=%d", err, h.transcoder.calls)
	}
}

// 失敗したら記録して、元のファイルは残す（やり直せるように）。決まった回数で諦める。
func TestProcessOne_RecordsFailuresAndGivesUp(t *testing.T) {
	h := newProcessHarness()
	v := h.addPending(1)
	h.transcoder.err = errors.New("ffmpeg: invalid data")
	for i := 1; i <= processMaxAttempts; i++ {
		if err := h.p.ProcessOne(context.Background(), 1); err == nil {
			t.Fatalf("attempt %d: want an error", i)
		}
		wantState := model.VideoPending
		if i == processMaxAttempts {
			wantState = model.VideoFailed
		}
		if v.Processing != wantState {
			t.Fatalf("attempt %d: state = %s, want %s", i, v.Processing, wantState)
		}
	}
	if !strings.Contains(h.videos.lastErr[1], "invalid data") {
		t.Errorf("last error = %q", h.videos.lastErr[1])
	}
	if _, ok := h.store.objects["videos/1/orig.mp4"]; !ok {
		t.Error("the original was deleted although re-encoding failed")
	}
	// 諦めた後は作り直さない。
	h.transcoder.err = nil
	if err := h.p.ProcessOne(context.Background(), 1); err != nil || h.transcoder.calls != processMaxAttempts {
		t.Errorf("after giving up: err=%v calls=%d", err, h.transcoder.calls)
	}
}

// 元のファイルが登録した大きさと違えば（差し替えられた・欠けた）作り直さない。
func TestProcessOne_RejectsASourceOfTheWrongSize(t *testing.T) {
	h := newProcessHarness()
	v := h.addPending(1)
	h.store.objects[v.StorageKey] = []byte("swapped")
	if err := h.p.ProcessOne(context.Background(), 1); !errors.Is(err, errSourceChanged) {
		t.Fatalf("err = %v, want errSourceChanged", err)
	}
	if h.transcoder.calls != 0 || h.videos.attempts[1] != 1 {
		t.Errorf("calls=%d attempts=%d", h.transcoder.calls, h.videos.attempts[1])
	}
}

// 作り直している間に外された・消された（書き換えられなかった）ら、作ったファイルを消し、
// 元のファイルには触らない（退会で残した記録が元のキーを指していることがある）。
func TestProcessOne_DiscardsTheResultWhenTheRowChanged(t *testing.T) {
	h := newProcessHarness()
	h.addPending(1)
	h.videos.markResult = false
	if err := h.p.ProcessOne(context.Background(), 1); err != nil {
		t.Fatalf("ProcessOne: %v", err)
	}
	if _, ok := h.store.objects["videos/1/orig-re1.mp4"]; ok {
		t.Error("the unused re-encoded file was kept")
	}
	if _, ok := h.store.objects["videos/1/orig.mp4"]; !ok {
		t.Error("the original was deleted although the row was not updated")
	}
	if h.videos.attempts[1] != 0 {
		t.Error("counted as a failure")
	}
}

func TestProcessOne_DiscardsTheResultWhenRecordingFails(t *testing.T) {
	h := newProcessHarness()
	h.addPending(1)
	h.videos.markErr = errors.New("db down")
	if err := h.p.ProcessOne(context.Background(), 1); err == nil {
		t.Fatal("want an error")
	}
	if _, ok := h.store.objects["videos/1/orig-re1.mp4"]; ok {
		t.Error("the unused re-encoded file was kept")
	}
	if _, ok := h.store.objects["videos/1/orig.mp4"]; !ok {
		t.Error("the original was deleted")
	}
	if h.videos.attempts[1] != 1 {
		t.Errorf("attempts = %d, want 1", h.videos.attempts[1])
	}
}

// サーバーの停止で打ち切ったものは失敗として数えない（次の起動で拾い直す）。
func TestProcessOne_ShutdownIsNotAFailure(t *testing.T) {
	h := newProcessHarness()
	h.addPending(1)
	h.transcoder.block = make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- h.p.ProcessOne(ctx, 1) }()
	time.Sleep(20 * time.Millisecond)
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if h.videos.attempts[1] != 0 {
		t.Error("shutdown was counted as a failure")
	}
}

// Run は見回りで拾ったものを作り直し、ctx が終われば戻る。
func TestProcessor_RunPicksUpPendingVideos(t *testing.T) {
	h := newProcessHarness()
	v := h.addPending(1)
	h.videos.toList = []int64{1, 1} // 重なって積まれても1回だけ作り直す
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() { h.p.Run(ctx); close(stopped) }()
	deadline := time.Now().Add(2 * time.Second)
	for {
		h.videos.mu.Lock()
		ready := v.Processing == model.VideoReady
		h.videos.mu.Unlock()
		if ready || time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-stopped
	if v.Processing != model.VideoReady {
		t.Fatal("the pending video was not re-encoded")
	}
	if h.transcoder.calls != 1 {
		t.Errorf("transcoded %d times, want 1", h.transcoder.calls)
	}
}

// --- 作り直す前の動画の見せ方 ----------------------------------------------------

func TestRecordSaved_QueuesTheVideoForReencoding(t *testing.T) {
	var queued []int64
	h := newHarness()
	h.svc.d.Enqueue = func(id int64) { queued = append(queued, id) }
	h.svc.RecordSaved(userCtx(), &model.Video{MediaID: 7, SizeBytes: 10})
	if len(queued) != 1 || queued[0] != 7 {
		t.Fatalf("queued = %v", queued)
	}
}

// 作り直す前・作り直せなかった動画は、利用者にも管理者にも再生用URLを出さない。
func TestRequestPlayback_RefusesUnprocessedVideos(t *testing.T) {
	for _, tc := range []struct {
		state model.VideoProcessingState
		want  string
	}{
		{model.VideoPending, "処理しています"},
		{model.VideoFailed, "処理できなかった"},
	} {
		h := newHarness()
		v := h.addVideo(1, testNow.Add(-time.Hour))
		v.Processing = tc.state
		for name, ctx := range map[string]context.Context{"user": userCtx(), "admin": adminCtx()} {
			_, err := h.svc.RequestPlayback(ctx, 1)
			if apperr.CodeOf(err) != apperr.CodeNotFound || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("%s/%s: err = %v", tc.state, name, err)
			}
		}
		if len(h.store.signed) != 0 {
			t.Errorf("%s: signed %v", tc.state, h.store.signed)
		}
	}
}

// 処理中はサムネイルを見せる（何が投稿されたか分かるように）。処理できなかったものは見せない。
func TestViewOf_ProcessingShowsTheThumbnail(t *testing.T) {
	h := newHarness()
	v := h.addVideo(1, testNow.Add(-time.Hour))
	v.Processing = model.VideoPending
	view, err := h.svc.ViewOf(userCtx(), v)
	if err != nil || view.Status != model.VideoProcessing || view.ThumbnailURL == "" {
		t.Fatalf("pending: view = %+v, err = %v", view, err)
	}
	v.Processing = model.VideoFailed
	view, err = h.svc.ViewOf(userCtx(), v)
	if err != nil || view.Status != model.VideoProcessingFailed || view.ThumbnailURL != "" {
		t.Fatalf("failed: view = %+v, err = %v", view, err)
	}
}

// 状態の優先順: 外した > 期限 > 作り直しの状態。読み忘れ（空）は処理中として扱う。
func TestVideoStatus_ProcessingStates(t *testing.T) {
	retention := 90 * 24 * time.Hour
	created := testNow.Add(-time.Hour)
	removed := testNow
	cases := []struct {
		name string
		v    model.Video
		now  time.Time
		want model.VideoStatus
	}{
		{"pending", model.Video{CreatedAt: created, Processing: model.VideoPending}, testNow, model.VideoProcessing},
		{"empty state is not playable", model.Video{CreatedAt: created}, testNow, model.VideoProcessing},
		{"failed", model.Video{CreatedAt: created, Processing: model.VideoFailed}, testNow, model.VideoProcessingFailed},
		{"ready", model.Video{CreatedAt: created, Processing: model.VideoReady}, testNow, model.VideoAvailable},
		{"removed wins", model.Video{CreatedAt: created, Processing: model.VideoPending, RemovedAt: &removed}, testNow, model.VideoRemoved},
		{"expiry wins", model.Video{CreatedAt: created, Processing: model.VideoPending}, created.Add(retention), model.VideoExpired},
	}
	for _, c := range cases {
		if got := c.v.Status(c.now, retention); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
}

// 通報の写しは通報した時点のキーを持つ。作り直した後は今のキーで再生し、作り直す前なら断る。
func TestRequestReportedPlayback_UsesTheCurrentFile(t *testing.T) {
	h := newHarness()
	v := h.addVideo(4, testNow.Add(-time.Hour))
	rv := &model.ReportedContentVideo{MediaID: 4, StorageKey: "videos/1/before-reencode.mp4", ThumbnailKey: v.ThumbnailKey}

	v.Processing = model.VideoPending
	if _, err := h.svc.RequestReportedPlayback(adminCtx(), rv); apperr.CodeOf(err) != apperr.CodeNotFound {
		t.Fatalf("pending: err = %v, want NOT_FOUND", err)
	}
	view, err := h.svc.ViewReportedVideo(adminCtx(), rv)
	if err != nil || view.Available || view.ThumbnailURL == "" {
		t.Fatalf("pending view = %+v, %v", view, err)
	}

	v.Processing = model.VideoReady
	v.StorageKey = "videos/1/after-reencode.mp4"
	if _, err := h.svc.RequestReportedPlayback(adminCtx(), rv); err != nil {
		t.Fatalf("ready: %v", err)
	}
	if _, ok := h.store.signed["videos/1/after-reencode.mp4"]; !ok {
		t.Errorf("signed %v; want the current key", h.store.signed)
	}
	if _, ok := h.store.signed["videos/1/before-reencode.mp4"]; ok {
		t.Error("signed the key recorded in the report (deleted after re-encoding)")
	}
}
