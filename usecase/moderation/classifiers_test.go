package moderation

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"image/color"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Cityboypenguin/SPACE-server/model"
)

// 試験用の重み（本物の重みは公開しないので、ここには入れない）。

func classifierJSON(t *testing.T, cat, version, modelVersion string, features []string, weights []float64, bias float64) []byte {
	t.Helper()
	b, err := json.Marshal(map[string]any{
		"format": 1, "category": cat, "version": version, "model_version": modelVersion,
		"features": features, "weights": weights, "bias": bias, "source": "trained", "notes": "試験用",
	})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func float64ToFloat16(f float64) uint16 {
	// 試験の値（|x| < 2、無限大・NaN を使わない）を、最も近い float16 にする。
	var sign uint16
	if math.Signbit(f) {
		sign, f = 0x8000, -f
	}
	if f < math.Ldexp(1, -14) { // 非正規化数（0 を含む）
		return sign | uint16(math.RoundToEven(f/math.Ldexp(1, -24)))
	}
	frac, exp := math.Frexp(f) // f = frac × 2^exp、frac は [0.5, 1)
	mant := uint16(math.RoundToEven((frac*2 - 1) * 1024))
	e := exp - 1 + 15
	if mant == 1024 {
		mant, e = 0, e+1
	}
	return sign | uint16(e)<<10 | mant
}

func embeddingBytes(vals []float64) []byte {
	b := make([]byte, 2*len(vals))
	for i, v := range vals {
		binary.LittleEndian.PutUint16(b[2*i:], float64ToFloat16(v))
	}
	return b
}

func TestParseTrainedClassifier(t *testing.T) {
	clip := make([]float64, EmbeddingDim)
	ok := classifierJSON(t, "violence", "violence-20261205T070035Z-zeroshot", "s1-34be0efa9ab9", []string{"clip"}, clip, 0)
	c, err := ParseTrainedClassifier(ok)
	if err != nil {
		t.Fatalf("valid classifier rejected: %v", err)
	}
	if c.Category != "violence" || c.Version != "violence-20261205T070035Z-zeroshot" || len(c.Weights) != EmbeddingDim {
		t.Fatalf("parsed wrongly: %+v", c)
	}
	// 学習で作る版には後ろの印が無い。
	if _, err := ParseTrainedClassifier(classifierJSON(t, "sexual", "sexual-20261206T010203Z", "s1-x", []string{"clip", "logit:sexual"}, append(clip, 1), 0)); err != nil {
		t.Fatalf("trained version rejected: %v", err)
	}

	bad := map[string][]byte{
		"weights short":     classifierJSON(t, "violence", "violence-20261205T070035Z", "s1-x", []string{"clip"}, clip[:511], 0),
		"unknown feature":   classifierJSON(t, "violence", "violence-20261205T070035Z", "s1-x", []string{"pixels"}, []float64{1}, 0),
		"bad logit key":     classifierJSON(t, "violence", "violence-20261205T070035Z", "s1-x", []string{"logit:Sexual!"}, []float64{1}, 0),
		"duplicate feature": classifierJSON(t, "violence", "violence-20261205T070035Z", "s1-x", []string{"logit:sexual", "logit:sexual"}, []float64{1, 1}, 0),
		"version category":  classifierJSON(t, "violence", "sexual-20261205T070035Z", "s1-x", []string{"clip"}, clip, 0),
		"no model version":  classifierJSON(t, "violence", "violence-20261205T070035Z", "", []string{"clip"}, clip, 0),
		"bad category":      classifierJSON(t, "Violence", "Violence-20261205T070035Z", "s1-x", []string{"clip"}, clip, 0),
		"format":            []byte(`{"format":2,"category":"violence","version":"violence-20261205T070035Z","model_version":"s1-x","features":["logit:sexual"],"weights":[1],"bias":0}`),
		"not json":          []byte(`{`),
	}
	for name, b := range bad {
		if _, err := ParseTrainedClassifier(b); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// 学習（train/classifier.py）と同じ点数になること。期待値は Python で出した:
//
//	w = [((i%7)-3)/10 for i in range(512)] + [1.5]
//	e = np.array([((i%11)-5)/40 for i in range(512)], dtype=np.float16)
//	sigmoid(w · feature_row(["clip","logit:sexual"], e, {"sexual": p}) - 0.2)
func TestPredictMatchesTraining(t *testing.T) {
	w := make([]float64, EmbeddingDim+1)
	e := make([]float64, EmbeddingDim)
	for i := range EmbeddingDim {
		w[i] = float64((i%7)-3) / 10
		e[i] = float64((i%11)-5) / 40
	}
	w[EmbeddingDim] = 1.5
	c, err := ParseTrainedClassifier(classifierJSON(t, "sexual", "sexual-20261206T010203Z", "s1-x", []string{"clip", "logit:sexual"}, w, -0.2))
	if err != nil {
		t.Fatal(err)
	}
	emb, err := DecodeEmbedding(embeddingBytes(e))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ score, want float64 }{
		{0.3, 0.18191364481892433},
		{1.0, 0.999998738075724}, // 1 ちょうどでも無限にならない（1-1e-4 に収める）
	} {
		got, ok := c.Predict(emb, map[string]float64{"sexual": tc.score})
		if !ok || math.Abs(got-tc.want) > 1e-9 {
			t.Errorf("score %v: got %v (ok=%v), want %v", tc.score, got, ok, tc.want)
		}
	}
	if _, ok := c.Predict(emb, map[string]float64{"other": 0.3}); ok {
		t.Error("predicted without the score the classifier needs")
	}
}

func TestDecodeEmbedding(t *testing.T) {
	b := make([]byte, EmbeddingDim*2)
	binary.LittleEndian.PutUint16(b[0:], 0x3c00) // 1
	binary.LittleEndian.PutUint16(b[2:], 0xc000) // -2
	binary.LittleEndian.PutUint16(b[4:], 0x0001) // 2^-24（非正規化数）
	binary.LittleEndian.PutUint16(b[6:], 0x3555) // 0.333251953125
	got, err := DecodeEmbedding(b)
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []float64{1, -2, math.Ldexp(1, -24), 0.333251953125} {
		if got[i] != want {
			t.Errorf("[%d] = %v, want %v", i, got[i], want)
		}
	}
	binary.LittleEndian.PutUint16(b[8:], 0x7c00) // 無限大
	if _, err := DecodeEmbedding(b); err == nil {
		t.Error("infinite embedding accepted")
	}
	if _, err := DecodeEmbedding(b[:100]); err == nil {
		t.Error("short embedding accepted")
	}
}

func TestDirClassifiersReloads(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, b []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("violence.json", classifierJSON(t, "violence", "violence-20261205T070035Z-zeroshot", "s1-a", []string{"logit:sexual"}, []float64{1}, 0))
	write("sexual.json", []byte("{broken"))                                                                                     // 読めない → 使わない
	write("weapon.json", classifierJSON(t, "drug", "drug-20261205T070035Z", "s1-a", []string{"logit:sexual"}, []float64{1}, 0)) // ファイル名と違う → 使わない
	write("notes.txt", []byte("ignored"))

	d := NewDirClassifiers(dir)
	got := d.Classifiers()
	if len(got) != 1 || got["violence"] == nil || got["violence"].Version != "violence-20261205T070035Z-zeroshot" {
		t.Fatalf("loaded %v", got)
	}

	// 差し替えたら、再起動しなくても読み直す。
	write("violence.json", classifierJSON(t, "violence", "violence-20261206T000000Z", "s1-a", []string{"logit:sexual"}, []float64{2}, 0))
	future := time.Now().Add(time.Minute)
	if err := os.Chtimes(filepath.Join(dir, "violence.json"), future, future); err != nil {
		t.Fatal(err)
	}
	if got := d.Classifiers(); got["violence"].Version != "violence-20261206T000000Z" {
		t.Fatalf("not reloaded: %v", got["violence"].Version)
	}

	// 置き場が空でも動く。
	if got := NewDirClassifiers(filepath.Join(dir, "missing")).Classifiers(); len(got) != 0 {
		t.Fatalf("missing dir: %v", got)
	}
}

type fixedClassifiers map[string]*TrainedClassifier

func (f fixedClassifiers) Classifiers() map[string]*TrainedClassifier { return f }

func mustClassifier(t *testing.T, b []byte) *TrainedClassifier {
	t.Helper()
	c, err := ParseTrainedClassifier(b)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestScannerUsesTrainedClassifiers(t *testing.T) {
	// fakeClassifier は sexual に左上の赤の強さを返し、特徴量は 0 の並び。
	// sexual: 元の点数のロジットに 1 を掛けるだけ（＝元の点数と同じ）＋ bias -100 で 0 近くに。
	// violence: bias 1 だけ（どのコマも sigmoid(1) ≈ 0.73、通知のしきい値 0.8 の下）。
	// weapon: moderator の版が違うので使わない。
	set := fixedClassifiers{
		"sexual":   mustClassifier(t, classifierJSON(t, "sexual", "sexual-20261206T000000Z", "v1", []string{"clip", "logit:sexual"}, append(make([]float64, EmbeddingDim), 1), -100)),
		"violence": mustClassifier(t, classifierJSON(t, "violence", "violence-20261206T000000Z", "v1", []string{"clip"}, make([]float64, EmbeddingDim), 1)),
		"weapon":   mustClassifier(t, classifierJSON(t, "weapon", "weapon-20261206T000000Z", "v0", []string{"clip"}, make([]float64, EmbeddingDim), 5)),
	}
	repo := &fakeRepo{
		policies: []model.ModerationPolicy{
			{MediaKind: model.ModerationImage, Category: "sexual", Mode: model.ModerationShadow, NotifyThreshold: 0.8, HoldThreshold: 0.95, MinFrames: 1},
			{MediaKind: model.ModerationImage, Category: "violence", Mode: model.ModerationShadow, NotifyThreshold: 0.8, HoldThreshold: 0.95, MinFrames: 1},
		},
		candidates: map[model.ModerationMediaKind][]model.ModerationCandidate{
			model.ModerationImage: {{MediaID: 1, Kind: model.ModerationImage, StorageKey: "a.png", ContentType: "image/png"}},
		},
	}
	png := pngOf(t, solid(t, color.RGBA{R: 255, A: 255}, 8, 8))
	s := NewScanner(Deps{
		Repo: repo, Classifier: &fakeClassifier{version: "v1"}, Trained: set,
		Read:          func(context.Context, string, int64) ([]byte, error) { return png, nil },
		MaxImageBytes: 1 << 20,
	})
	if n := s.Sweep(context.Background()); n != 1 || len(repo.saved) != 1 {
		t.Fatalf("scanned %d, saved %d, failures %v", n, len(repo.saved), repo.failures)
	}
	scan := repo.saved[0]
	if scan.Classifiers["sexual"] != "sexual-20261206T000000Z" || scan.Classifiers["violence"] != "violence-20261206T000000Z" || len(scan.Classifiers) != 2 {
		t.Fatalf("classifiers recorded: %v", scan.Classifiers)
	}
	if v := scan.Summary.Scores["violence"]; math.Abs(v-1/(1+math.Exp(-1))) > 1e-12 {
		t.Errorf("violence = %v", v)
	}
	if v := scan.Summary.Scores["sexual"]; v > 1e-6 {
		t.Errorf("sexual = %v, want the trained score (near 0), not the moderator's", v)
	}
	if _, ok := scan.Summary.Scores["weapon"]; ok {
		t.Error("used a classifier trained for another moderator version")
	}
	// moderator の元の点数は Detail に残る。
	if v := scan.Summary.Detail["fake"]; v < 0.99 {
		t.Errorf("detail lost: %v", scan.Summary.Detail)
	}
	if scan.Outcome.Action != model.ModerationActionNone {
		t.Errorf("violence %.2f should be under the notify threshold: %+v", scan.Summary.Scores["violence"], scan.Outcome)
	}
}

func TestScannerWithoutTrainedClassifiers(t *testing.T) {
	// 版の合う分類器が無ければ、moderator の点数のまま（これまでどおり）。
	frames := []ClassifiedFrame{{Scores: map[string]float64{"sexual": 0.7}, Embedding: make([]byte, 1024)}}
	used, err := applyClassifiers(frames, fixedClassifiers{
		"sexual": mustClassifier(t, classifierJSON(t, "sexual", "sexual-20261206T000000Z", "old", []string{"logit:sexual"}, []float64{3}, 0)),
	}, "new")
	if err != nil || used != nil || frames[0].Scores["sexual"] != 0.7 {
		t.Fatalf("used=%v err=%v scores=%v", used, err, frames[0].Scores)
	}
	// 特徴量の壊れたコマがあれば、どのコマにも使わない。
	frames = []ClassifiedFrame{
		{Scores: map[string]float64{"sexual": 0.7}, Embedding: make([]byte, 1024)},
		{Scores: map[string]float64{"sexual": 0.2}, Embedding: []byte{1, 2}},
	}
	_, err = applyClassifiers(frames, fixedClassifiers{
		"sexual": mustClassifier(t, classifierJSON(t, "sexual", "sexual-20261206T000000Z", "new", []string{"logit:sexual"}, []float64{3}, 0)),
	}, "new")
	if err == nil || !strings.Contains(err.Error(), "frame 1") || frames[0].Scores["sexual"] != 0.7 {
		t.Fatalf("err=%v scores=%v", err, frames[0].Scores)
	}
}
