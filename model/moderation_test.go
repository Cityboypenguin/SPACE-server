package model

import "testing"

func ptr(v float64) *float64 { return &v }

func frame(no int, sexual float64) ModerationFrame {
	return ModerationFrame{FrameNo: no, Scores: map[string]float64{"sexual": sexual}}
}

func TestSummarizeModeration(t *testing.T) {
	frames := []ModerationFrame{
		{FrameNo: 0, Scores: map[string]float64{"sexual": 0.2}, Detail: map[string]float64{"a": 0.1}},
		{FrameNo: 1, Scores: map[string]float64{"sexual": 0.9}, Detail: map[string]float64{"a": 0.7}},
		{FrameNo: 2, Scores: map[string]float64{"sexual": 0.85}, Detail: map[string]float64{"a": 0.8}},
	}
	s := SummarizeModeration(frames, map[string]float64{"sexual": 0.8})
	if s.Scores["sexual"] != 0.9 || s.TopFrame["sexual"] != 1 {
		t.Fatalf("max = %v at %v, want 0.9 at 1", s.Scores["sexual"], s.TopFrame["sexual"])
	}
	if s.FramesOver["sexual"] != 2 {
		t.Fatalf("frames over = %d, want 2", s.FramesOver["sexual"])
	}
	if s.Detail["a"] != 0.8 {
		t.Fatalf("detail max = %v, want 0.8", s.Detail["a"])
	}
}

func TestDecideModeration(t *testing.T) {
	base := ModerationPolicy{MediaKind: ModerationVideo, Category: "sexual", Mode: ModerationReview,
		NotifyThreshold: 0.8, HoldThreshold: 0.95, MinFrames: 1}
	withMode := func(m ModerationMode) ModerationPolicy { p := base; p.Mode = m; return p }
	withMin := func(n int) ModerationPolicy { p := base; p.MinFrames = n; return p }
	auto := base
	auto.Mode = ModerationAuto
	auto.AutoThreshold = ptr(0.99)
	autoNoThreshold := base
	autoNoThreshold.Mode = ModerationAuto

	tests := []struct {
		name      string
		policy    ModerationPolicy
		kind      ModerationMediaKind
		frames    []ModerationFrame
		want      ModerationAction
		effective bool
	}{
		{"低い点数は何もしない", base, ModerationVideo, []ModerationFrame{frame(1, 0.5)}, ModerationActionNone, false},
		{"通知のしきい値ちょうど", base, ModerationVideo, []ModerationFrame{frame(1, 0.8)}, ModerationActionNotify, true},
		{"保留のしきい値以上", base, ModerationVideo, []ModerationFrame{frame(1, 0.96)}, ModerationActionHold, true},
		{"shadow は記録するが起こさない", withMode(ModerationShadow), ModerationVideo, []ModerationFrame{frame(1, 0.96)}, ModerationActionHold, false},
		{"off は判定しない", withMode(ModerationOff), ModerationVideo, []ModerationFrame{frame(1, 0.99)}, ModerationActionNone, false},
		{"種類が違うポリシーは使わない", base, ModerationImage, []ModerationFrame{frame(1, 0.99)}, ModerationActionNone, false},
		{"超えたコマが足りない", withMin(2), ModerationVideo, []ModerationFrame{frame(1, 0.99), frame(2, 0.1)}, ModerationActionNone, false},
		{"超えたコマが足りる", withMin(2), ModerationVideo, []ModerationFrame{frame(1, 0.99), frame(2, 0.81)}, ModerationActionHold, true},
		{"auto のしきい値以上は自動の処分", auto, ModerationVideo, []ModerationFrame{frame(1, 0.995)}, ModerationActionAutoRemove, true},
		{"auto でもしきい値未満は保留", auto, ModerationVideo, []ModerationFrame{frame(1, 0.97)}, ModerationActionHold, true},
		{"auto でしきい値が無ければ自動にしない", autoNoThreshold, ModerationVideo, []ModerationFrame{frame(1, 0.999)}, ModerationActionHold, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			policies := []ModerationPolicy{tt.policy}
			s := SummarizeModeration(tt.frames, NotifyThresholds(tt.kind, policies))
			got := DecideModeration(tt.kind, policies, s)
			if got.Action != tt.want {
				t.Fatalf("action = %s, want %s", got.Action, tt.want)
			}
			if got.Effective() != tt.effective {
				t.Fatalf("effective = %v, want %v", got.Effective(), tt.effective)
			}
		})
	}
}

func TestDecideModerationPicksHeaviest(t *testing.T) {
	policies := []ModerationPolicy{
		{MediaKind: ModerationImage, Category: "sexual", Mode: ModerationReview, NotifyThreshold: 0.5, HoldThreshold: 0.8, MinFrames: 1},
		{MediaKind: ModerationImage, Category: "violence", Mode: ModerationReview, NotifyThreshold: 0.5, HoldThreshold: 0.99, MinFrames: 1},
	}
	frames := []ModerationFrame{{FrameNo: 1, Scores: map[string]float64{"sexual": 0.9, "violence": 0.95}}}
	got := DecideModeration(ModerationImage, policies, SummarizeModeration(frames, NotifyThresholds(ModerationImage, policies)))
	if got.Action != ModerationActionHold || got.Category != "sexual" {
		t.Fatalf("got %+v, want hold by sexual (heavier than violence's notify)", got)
	}
}

// shadow のカテゴリの重い結果が、review のカテゴリの通知を消さない。
func TestDecideModerationPrefersEffectiveOverShadow(t *testing.T) {
	policies := []ModerationPolicy{
		{MediaKind: ModerationImage, Category: "sexual", Mode: ModerationReview, NotifyThreshold: 0.5, HoldThreshold: 0.99, MinFrames: 1},
		{MediaKind: ModerationImage, Category: "violence", Mode: ModerationShadow, NotifyThreshold: 0.5, HoldThreshold: 0.7, MinFrames: 1},
	}
	frames := []ModerationFrame{{FrameNo: 1, Scores: map[string]float64{"sexual": 0.9, "violence": 0.8}}}
	got := DecideModeration(ModerationImage, policies, SummarizeModeration(frames, NotifyThresholds(ModerationImage, policies)))
	if got.Action != ModerationActionNotify || got.Category != "sexual" || !got.Effective() {
		t.Fatalf("got %+v, want an effective notify by sexual", got)
	}

	// review のカテゴリが何も当たらなければ、shadow の結果を記録のために返す（起こさない）。
	frames = []ModerationFrame{{FrameNo: 1, Scores: map[string]float64{"sexual": 0.1, "violence": 0.8}}}
	got = DecideModeration(ModerationImage, policies, SummarizeModeration(frames, NotifyThresholds(ModerationImage, policies)))
	if got.Action != ModerationActionHold || got.Category != "violence" || got.Effective() {
		t.Fatalf("got %+v, want a recorded (not effective) hold by violence", got)
	}
}
