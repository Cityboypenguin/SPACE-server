package moderation

import (
	"context"
	"testing"
	"time"

	"github.com/Cityboypenguin/SPACE-server/model"
)

func imageCandidates(t *testing.T, n int) (map[model.ModerationMediaKind][]model.ModerationCandidate, ReadObject) {
	t.Helper()
	img := pngOf(t, solid(t, black, 16, 16))
	cs := make([]model.ModerationCandidate, n)
	for i := range cs {
		cs[i] = model.ModerationCandidate{MediaID: int64(i + 1), Kind: model.ModerationImage, StorageKey: "k", ContentType: "image/png"}
	}
	read := func(context.Context, string, int64) ([]byte, error) { return img, nil }
	return map[model.ModerationMediaKind][]model.ModerationCandidate{model.ModerationImage: cs}, read
}

func TestSweep_SwitchedOffDoesNothing(t *testing.T) {
	cands, read := imageCandidates(t, 2)
	repo := &fakeRepo{policies: shadowPolicies(), candidates: cands}
	cls := &fakeClassifier{version: "v1"}
	sw := &fakeSwitches{on: map[string]bool{SettingImageEnabled: false, SettingVideoEnabled: true}}
	s := NewScanner(Deps{Repo: repo, Classifier: cls, Switches: sw, Read: read, MaxImageBytes: 1 << 20})
	if n := s.Sweep(context.Background()); n != 0 {
		t.Fatalf("scanned %d, want 0", n)
	}
	if len(cls.calls) != 0 {
		t.Fatal("the moderator must not be called while switched off")
	}
}

func TestSweep_StopsMidwayWhenSwitchedOff(t *testing.T) {
	cands, read := imageCandidates(t, 5)
	repo := &fakeRepo{policies: shadowPolicies(), candidates: cands}
	// 1回目（見回りの始め）は入っていて、2回目（2件目の前）に読んだ後で止められる。
	sw := &fakeSwitches{on: map[string]bool{SettingImageEnabled: true}, flipAfter: 2}
	s := NewScanner(Deps{Repo: repo, Classifier: &fakeClassifier{version: "v1"}, Switches: sw, Read: read, MaxImageBytes: 1 << 20})
	if n := s.Sweep(context.Background()); n != 2 {
		t.Fatalf("scanned %d, want 2 (the switch is read before each item)", n)
	}
}

func TestAdmin_StatusAndSwitch(t *testing.T) {
	repo := &fakeRepo{}
	sw := &fakeSwitches{on: map[string]bool{}}
	a := NewAdmin(repo, sw, &fakeClassifier{version: "s1-abc"}, false)
	a.now = func() time.Time { return time.Unix(1_800_000_000, 0) }
	if err := a.SetEnabled(context.Background(), model.ModerationImage, true); err != nil {
		t.Fatal(err)
	}
	if sw.updatedAt != 1_800_000_000 {
		t.Fatalf("updated_at = %d", sw.updatedAt)
	}
	st, err := a.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !st.Configured || !st.Reachable || st.ModelVersion != "s1-abc" || len(st.Kinds) != 2 {
		t.Fatalf("status = %+v", st)
	}
	video, image := st.Kinds[0], st.Kinds[1]
	if video.Enabled || video.Ready {
		t.Fatalf("video = %+v, want off and not ready without ffmpeg", video)
	}
	if !image.Enabled || !image.Ready || image.Scanned != 3 || image.GaveUp != 1 {
		t.Fatalf("image = %+v", image)
	}
	if err := a.SetEnabled(context.Background(), "AUDIO", true); err == nil {
		t.Fatal("an unknown kind must be refused")
	}
}

func TestAdmin_NotConfiguredOrDown(t *testing.T) {
	sw := &fakeSwitches{on: map[string]bool{SettingImageEnabled: true}}
	st, err := NewAdmin(&fakeRepo{}, sw, nil, true).Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if st.Configured || st.Reachable || st.Kinds[1].Ready || !st.Kinds[1].Enabled {
		t.Fatalf("status = %+v, want not configured, image switched on but not ready", st)
	}
	st, err = NewAdmin(&fakeRepo{}, sw, &fakeClassifier{unavailable: true}, true).Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !st.Configured || st.Reachable || st.ModelVersion != "" {
		t.Fatalf("status = %+v, want configured but unreachable", st)
	}
}
