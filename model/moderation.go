package model

import (
	"sort"
	"time"
)

// AI による判定（docs/content-moderation.md）。
//
// モデルは点数を出すだけで、公開・通知・保留・処分のどれにするかはポリシー
// （ModerationPolicy）で決める。自動化はポリシーを変えるだけでできるようにし、
// 判定のコードを変えない。

// ModerationMediaKind は判定する対象の種類。ポリシーは種類ごとに持つ。
type ModerationMediaKind string

const (
	ModerationVideo ModerationMediaKind = "VIDEO"
	ModerationImage ModerationMediaKind = "IMAGE"
)

// ModerationMode はポリシーの動かし方。
type ModerationMode string

const (
	// ModerationOff は判定しない。
	ModerationOff ModerationMode = "off"
	// ModerationShadow は判定して記録するだけで、何も起こさない。
	ModerationShadow ModerationMode = "shadow"
	// ModerationReview は管理者に回す（通知・保留）。
	ModerationReview ModerationMode = "review"
	// ModerationAuto は auto_threshold 以上を自動で処分する。
	ModerationAuto ModerationMode = "auto"
)

// ModerationAction は判定の結果、取る扱い。重い順に AutoRemove > Hold > Notify > None。
type ModerationAction string

const (
	ModerationActionNone       ModerationAction = "none"
	ModerationActionNotify     ModerationAction = "notify"
	ModerationActionHold       ModerationAction = "hold"
	ModerationActionAutoRemove ModerationAction = "auto_remove"
)

func (a ModerationAction) weight() int {
	switch a {
	case ModerationActionNotify:
		return 1
	case ModerationActionHold:
		return 2
	case ModerationActionAutoRemove:
		return 3
	}
	return 0
}

// ModerationPolicy は「種類 × カテゴリ」ごとの扱いの決まり。
type ModerationPolicy struct {
	MediaKind       ModerationMediaKind
	Category        string
	Mode            ModerationMode
	NotifyThreshold float64
	HoldThreshold   float64
	// AutoThreshold は auto のときだけ使う。nil なら自動の処分はしない。
	AutoThreshold *float64
	// MinFrames は、NotifyThreshold 以上のコマがこれ以上あるときだけ扱う（動画の1コマだけの誤検出を減らす）。
	MinFrames        int
	DailyNotifyLimit int
	UpdatedAt        time.Time
}

// ModerationFrame は判定した1コマ（画像なら1枚）。
type ModerationFrame struct {
	// FrameNo は 0 がサムネイル（動画のとき）、1 から順にコマ。
	FrameNo int
	// Scores はカテゴリ（理由のコード）ごとの点数（0〜1）。
	Scores map[string]float64
	// Detail はモデルごとの生の点数（試作で比べるため）。
	Detail map[string]float64
	// PDQ は知覚ハッシュ（32 バイト）。PDQQuality は 0〜100。
	PDQ        []byte
	PDQQuality int
	// Embedding は CLIP の特徴量（float16 × 512）。保存するコマだけ入れる。
	Embedding []byte
}

// ModerationSummary は全コマをまとめた点数。
type ModerationSummary struct {
	// Scores はカテゴリごとの全コマの最大値。
	Scores map[string]float64
	// Detail はモデルごとの全コマの最大値。
	Detail map[string]float64
	// FramesOver はカテゴリごとの、そのカテゴリの NotifyThreshold 以上のコマの数。
	FramesOver map[string]int
	// TopFrame はカテゴリごとの、最大値のコマの FrameNo。
	TopFrame map[string]int
}

// ModerationOutcome はポリシーに照らした結果。
type ModerationOutcome struct {
	Action ModerationAction
	// Category は扱いを決めたカテゴリ（Action が none なら空）。
	Category string
	// Mode は扱いを決めたポリシーの動かし方。shadow なら Action は記録するだけ。
	Mode ModerationMode
}

// Effective は、その扱いを実際に起こすか（shadow・off は記録だけ）。
func (o ModerationOutcome) Effective() bool {
	return o.Action != ModerationActionNone && (o.Mode == ModerationReview || o.Mode == ModerationAuto)
}

// SummarizeModeration は全コマの点数をまとめる。thresholds はカテゴリごとの NotifyThreshold
// （FramesOver を数えるため）。
func SummarizeModeration(frames []ModerationFrame, thresholds map[string]float64) ModerationSummary {
	s := ModerationSummary{
		Scores: map[string]float64{}, Detail: map[string]float64{},
		FramesOver: map[string]int{}, TopFrame: map[string]int{},
	}
	for _, f := range frames {
		for cat, v := range f.Scores {
			if best, ok := s.Scores[cat]; !ok || v > best {
				s.Scores[cat] = v
				s.TopFrame[cat] = f.FrameNo
			}
			if th, ok := thresholds[cat]; ok && v >= th {
				s.FramesOver[cat]++
			}
		}
		for name, v := range f.Detail {
			if v > s.Detail[name] {
				s.Detail[name] = v
			}
		}
	}
	return s
}

// DecideModeration は、まとめた点数を種類 kind のポリシーに照らして扱いを決める。
// 複数のカテゴリに当たったら、いちばん重い扱いを採る（同じ重さなら点数の高い方）。
// off のポリシーと、点数の無いカテゴリは見ない。
//
// 実際に起こす（review・auto の）結果を先に採る。shadow の結果はそれが無いときだけ返す
// （記録のため）。shadow のカテゴリの重い結果が、review のカテゴリの通知を消さないように。
func DecideModeration(kind ModerationMediaKind, policies []ModerationPolicy, s ModerationSummary) ModerationOutcome {
	if o := decideModeration(kind, policies, s, true); o.Action != ModerationActionNone {
		return o
	}
	return decideModeration(kind, policies, s, false)
}

func decideModeration(kind ModerationMediaKind, policies []ModerationPolicy, s ModerationSummary, effectiveOnly bool) ModerationOutcome {
	best := ModerationOutcome{Action: ModerationActionNone}
	bestScore := -1.0
	// 結果がポリシーの並びに左右されないよう、カテゴリの順で見る。
	sorted := append([]ModerationPolicy(nil), policies...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Category < sorted[j].Category })
	for _, p := range sorted {
		if p.MediaKind != kind || p.Mode == ModerationOff || p.Mode == "" {
			continue
		}
		if effectiveOnly && p.Mode != ModerationReview && p.Mode != ModerationAuto {
			continue
		}
		score, ok := s.Scores[p.Category]
		if !ok {
			continue
		}
		action := ModerationActionNone
		switch {
		case s.FramesOver[p.Category] < max(p.MinFrames, 1):
			// しきい値を超えたコマが足りない。
		case p.Mode == ModerationAuto && p.AutoThreshold != nil && score >= *p.AutoThreshold:
			action = ModerationActionAutoRemove
		case score >= p.HoldThreshold:
			action = ModerationActionHold
		case score >= p.NotifyThreshold:
			action = ModerationActionNotify
		}
		if action == ModerationActionNone {
			continue
		}
		if action.weight() > best.Action.weight() || (action.weight() == best.Action.weight() && score > bestScore) {
			best = ModerationOutcome{Action: action, Category: p.Category, Mode: p.Mode}
			bestScore = score
		}
	}
	return best
}

// NotifyThresholds は種類 kind の、動いているポリシーのカテゴリごとの NotifyThreshold。
func NotifyThresholds(kind ModerationMediaKind, policies []ModerationPolicy) map[string]float64 {
	m := map[string]float64{}
	for _, p := range policies {
		if p.MediaKind == kind && p.Mode != ModerationOff && p.Mode != "" {
			m[p.Category] = p.NotifyThreshold
		}
	}
	return m
}

// ModerationEnabled は種類 kind に、判定を行うポリシーが1つでもあるか。
func ModerationEnabled(kind ModerationMediaKind, policies []ModerationPolicy) bool {
	return len(NotifyThresholds(kind, policies)) > 0
}

// ModerationCandidate は判定を待っている画像・動画1件。
type ModerationCandidate struct {
	MediaID   int64
	Kind      ModerationMediaKind
	Placement MediaPlacement
	TargetID  int64
	// StorageKey は画像、または作り直し済みの動画のキー。
	StorageKey  string
	ContentType string
	// ThumbnailKey は動画のサムネイル（画像なら空）。
	ThumbnailKey string
	// Attempts はこれまでに失敗した回数。
	Attempts int
}

// ModerationScan は判定1件の結果（moderation_scans の行）。
type ModerationScan struct {
	Candidate    ModerationCandidate
	ModelVersion string
	Summary      ModerationSummary
	FrameCount   int
	// Classifiers は点数に使った学習した分類器の版（カテゴリ → 版）。無ければ moderator の点数そのまま。
	Classifiers map[string]string
	Outcome     ModerationOutcome
	Took        time.Duration
}

// ModerationActivity は種類ごとの判定の様子（管理画面に出す）。
type ModerationActivity struct {
	// Scanned は since より後に判定できた件数。
	Scanned int
	// GaveUp は判定できずに、やり直しの回数を使い切ったもの（全期間）。
	GaveUp int
	// LastScannedAt は最後に判定できた時刻。まだ無ければゼロ値。
	LastScannedAt time.Time
}
