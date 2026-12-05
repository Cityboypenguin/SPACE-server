package moderation

// 学習した分類器（docs/content-moderation.md の「学習した分類器を使う」）。
//
// 学習用の画面（lab）で付けた正誤から、非公開のリポジトリ（SPACE-moderation-labels）で
// ロジスティック回帰の重みを作る。ここではその重み（JSON）をディレクトリから読み、moderator が
// 返した特徴量（CLIP の埋め込み）と元の点数から、カテゴリの点数を出す。
//
// 重みは公開しない（このリポジトリは公開）。置き場は MODERATION_CLASSIFIERS_DIR で、中身は
// scripts/fetch_moderation_classifiers.sh で取ってくる。無ければ moderator の点数をそのまま使う。
//
// 計算は lab と学習（train/classifier.py の predict と feature_row）と同じにする:
//
//	z = bias + Σ weights·特徴量、点数 = 1 / (1 + e^-z)
//	特徴量 "clip" は埋め込み 512 次元（float16 をそのまま float64 に）、
//	"logit:<key>" は moderator の点数 scores[<key>] を [1e-4, 1-1e-4] に収めたロジット。

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Cityboypenguin/SPACE-server/internal/logger"
)

const (
	// EmbeddingDim は CLIP の埋め込みの次元。moderator は float16 で返す（1024 バイト）。
	EmbeddingDim = 512
	// logitClip は点数をロジットにするときに収める範囲（train/classifier.py の LOGIT_CLIP）。
	logitClip = 1e-4
	// classifierMaxBytes は重みのファイル1つの上限（512 個の数字なら 20KB ほど）。
	classifierMaxBytes = 256 << 10
)

var (
	classifierCategoryRe = regexp.MustCompile(`^[a-z][a-z_]{0,31}$`)
	classifierVersionRe  = regexp.MustCompile(`^[a-z][a-z_]*-[0-9]{8}T[0-9]{6}Z(-[a-z0-9]{1,16})?$`)
	scoreKeyRe           = regexp.MustCompile(`^[a-z][a-z_]{0,31}$`)
)

// TrainedClassifier は1カテゴリの学習した分類器。
type TrainedClassifier struct {
	Category string
	// Version は重みの版（例 violence-20261205T070035Z-zeroshot）。判定の記録に残す。
	Version string
	// ModelVersion はこの重みを学習した moderator の版。違う版の特徴量には使わない。
	ModelVersion string
	Features     []string
	Weights      []float64
	Bias         float64
}

type classifierFile struct {
	Format       int       `json:"format"`
	Category     string    `json:"category"`
	Version      string    `json:"version"`
	ModelVersion string    `json:"model_version"`
	Features     []string  `json:"features"`
	Weights      []float64 `json:"weights"`
	Bias         float64   `json:"bias"`
}

// ParseTrainedClassifier は重みの JSON を読み、形を確かめる（説明などのほかの欄は読み飛ばす）。
func ParseTrainedClassifier(data []byte) (*TrainedClassifier, error) {
	var f classifierFile
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("parse: %w", err)
	}
	if f.Format != 1 {
		return nil, fmt.Errorf("unsupported format %d", f.Format)
	}
	if !classifierCategoryRe.MatchString(f.Category) {
		return nil, fmt.Errorf("bad category %q", f.Category)
	}
	if !classifierVersionRe.MatchString(f.Version) || !strings.HasPrefix(f.Version, f.Category+"-") {
		return nil, fmt.Errorf("bad version %q", f.Version)
	}
	if f.ModelVersion == "" {
		return nil, errors.New("model_version is missing")
	}
	if len(f.Features) == 0 {
		return nil, errors.New("features are missing")
	}
	dim := 0
	seen := map[string]bool{}
	for _, feat := range f.Features {
		if seen[feat] {
			return nil, fmt.Errorf("duplicate feature %q", feat)
		}
		seen[feat] = true
		switch {
		case feat == "clip":
			dim += EmbeddingDim
		case strings.HasPrefix(feat, "logit:") && scoreKeyRe.MatchString(strings.TrimPrefix(feat, "logit:")):
			dim++
		default:
			return nil, fmt.Errorf("unknown feature %q", feat)
		}
	}
	if len(f.Weights) != dim {
		return nil, fmt.Errorf("%d weights for %d features", len(f.Weights), dim)
	}
	for _, w := range append([]float64{f.Bias}, f.Weights...) {
		if math.IsNaN(w) || math.IsInf(w, 0) {
			return nil, errors.New("weights must be finite")
		}
	}
	return &TrainedClassifier{
		Category: f.Category, Version: f.Version, ModelVersion: f.ModelVersion,
		Features: f.Features, Weights: f.Weights, Bias: f.Bias,
	}, nil
}

// Predict は1コマの点数（0〜1）を出す。要る点数が scores に無ければ ok は false。
func (c *TrainedClassifier) Predict(embedding []float64, scores map[string]float64) (p float64, ok bool) {
	z := c.Bias
	i := 0
	for _, feat := range c.Features {
		if feat == "clip" {
			if len(embedding) != EmbeddingDim {
				return 0, false
			}
			for _, x := range embedding {
				z += c.Weights[i] * x
				i++
			}
			continue
		}
		v, found := scores[strings.TrimPrefix(feat, "logit:")]
		if !found {
			return 0, false
		}
		v = min(max(v, logitClip), 1-logitClip)
		z += c.Weights[i] * math.Log(v/(1-v))
		i++
	}
	// 大きな負の z で e^-z があふれないように、符号で分ける（train/classifier.py の sigmoid と同じ）。
	if z >= 0 {
		return 1 / (1 + math.Exp(-z)), true
	}
	e := math.Exp(z)
	return e / (1 + e), true
}

// DecodeEmbedding は moderator が返した埋め込み（float16・リトルエンディアン・512 個）を読む。
func DecodeEmbedding(b []byte) ([]float64, error) {
	if len(b) != EmbeddingDim*2 {
		return nil, fmt.Errorf("the embedding is %d bytes, not %d", len(b), EmbeddingDim*2)
	}
	out := make([]float64, EmbeddingDim)
	for i := range out {
		v := float16ToFloat64(binary.LittleEndian.Uint16(b[2*i:]))
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, errors.New("the embedding is not finite")
		}
		out[i] = v
	}
	return out, nil
}

func float16ToFloat64(h uint16) float64 {
	sign := 1.0
	if h&0x8000 != 0 {
		sign = -1
	}
	exp := int(h>>10) & 0x1f
	frac := float64(h & 0x3ff)
	switch exp {
	case 0:
		return sign * math.Ldexp(frac, -24) // 非正規化数
	case 0x1f:
		if frac == 0 {
			return math.Inf(int(sign))
		}
		return math.NaN()
	}
	return sign * math.Ldexp(1+frac/1024, exp-15)
}

// ClassifierSource は、そのとき使う分類器（カテゴリ → 分類器）を返す。
type ClassifierSource interface {
	Classifiers() map[string]*TrainedClassifier
}

// DirClassifiers はディレクトリの <カテゴリ>.json を読む。ファイルが変わったら読み直すので、
// 重みの差し替えにアプリの再起動は要らない。読めないファイルは使わない（ログに残す）。
type DirClassifiers struct {
	dir string

	mu     sync.Mutex
	stamp  string
	loaded map[string]*TrainedClassifier
}

func NewDirClassifiers(dir string) *DirClassifiers {
	return &DirClassifiers{dir: dir}
}

func (d *DirClassifiers) Classifiers() map[string]*TrainedClassifier {
	d.mu.Lock()
	defer d.mu.Unlock()
	paths, err := filepath.Glob(filepath.Join(d.dir, "*.json"))
	if err != nil {
		return d.loaded
	}
	sort.Strings(paths)
	// 名前・大きさ・更新時刻が変わっていなければ読み直さない（見回りのたびに呼ばれる）。
	var stamp strings.Builder
	for _, p := range paths {
		if st, err := os.Stat(p); err == nil {
			fmt.Fprintf(&stamp, "%s:%d:%d;", filepath.Base(p), st.Size(), st.ModTime().UnixNano())
		}
	}
	if d.loaded != nil && stamp.String() == d.stamp {
		return d.loaded
	}
	log := logger.Log.With().Str("component", "moderation").Str("dir", d.dir).Logger()
	loaded := map[string]*TrainedClassifier{}
	for _, p := range paths {
		c, err := readClassifier(p)
		if err != nil {
			log.Error().Err(err).Str("file", filepath.Base(p)).Msg("ignoring a classifier that could not be read")
			continue
		}
		if prev, dup := loaded[c.Category]; dup {
			log.Error().Str("category", c.Category).Str("kept", prev.Version).Str("ignored", c.Version).
				Msg("two classifiers for one category; ignoring the later file")
			continue
		}
		loaded[c.Category] = c
		log.Info().Str("category", c.Category).Str("version", c.Version).Str("model_version", c.ModelVersion).
			Msg("loaded a classifier")
	}
	d.stamp, d.loaded = stamp.String(), loaded
	return loaded
}

func readClassifier(path string) (*TrainedClassifier, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() > classifierMaxBytes {
		return nil, fmt.Errorf("not a regular file under %d bytes", classifierMaxBytes)
	}
	data := make([]byte, st.Size())
	if _, err := io.ReadFull(f, data); err != nil {
		return nil, err
	}
	c, err := ParseTrainedClassifier(data)
	if err != nil {
		return nil, err
	}
	if base := strings.TrimSuffix(filepath.Base(path), ".json"); base != c.Category {
		return nil, fmt.Errorf("the file %s holds the category %q", filepath.Base(path), c.Category)
	}
	return c, nil
}

// applyClassifiers は、moderator の版 version で学習した分類器で各コマの点数を出し、
// Scores のそのカテゴリを置き換える（moderator の元の点数は Detail に残っている）。
// 使った分類器の版（カテゴリ → 版）を返す。
//
// 全コマの特徴量が読めるときだけ使う。一部のコマだけ置き換えると、動画の最大値が
// 違う物差しの点数の混ざったものになるため。
func applyClassifiers(frames []ClassifiedFrame, set map[string]*TrainedClassifier, version string) (map[string]string, error) {
	use := map[string]*TrainedClassifier{}
	for cat, c := range set {
		if c.ModelVersion == version {
			use[cat] = c
		}
	}
	if len(use) == 0 || len(frames) == 0 {
		return nil, nil
	}
	embeddings := make([][]float64, len(frames))
	for i, f := range frames {
		e, err := DecodeEmbedding(f.Embedding)
		if err != nil {
			return nil, fmt.Errorf("frame %d: %w", i, err)
		}
		embeddings[i] = e
	}
	cats := make([]string, 0, len(use))
	for cat := range use {
		cats = append(cats, cat)
	}
	sort.Strings(cats)
	next := make([]map[string]float64, len(frames))
	used := map[string]string{}
	for _, cat := range cats {
		c := use[cat]
		ps := make([]float64, len(frames))
		ok := true
		for i, f := range frames {
			// 特徴量には moderator の元の点数を使う（置き換えた後の点数ではない）。
			if ps[i], ok = c.Predict(embeddings[i], f.Scores); !ok {
				break
			}
		}
		if !ok {
			continue // 要る点数が無い（moderator の出す点数が変わった）。この分類器は使わない
		}
		for i := range frames {
			if next[i] == nil {
				next[i] = map[string]float64{}
			}
			next[i][cat] = ps[i]
		}
		used[cat] = c.Version
	}
	for i := range frames {
		if next[i] == nil {
			continue
		}
		scores := make(map[string]float64, len(frames[i].Scores)+len(next[i]))
		for k, v := range frames[i].Scores {
			scores[k] = v
		}
		for k, v := range next[i] {
			scores[k] = v
		}
		frames[i].Scores = scores
	}
	return used, nil
}

// classifierWarned は、版の合わない分類器の警告を同じ組み合わせで繰り返さないためのもの。
var classifierWarned sync.Map

func warnStaleClassifiers(set map[string]*TrainedClassifier, version string) {
	for cat, c := range set {
		if c.ModelVersion == version {
			continue
		}
		key := c.Version + "|" + version
		if _, seen := classifierWarned.LoadOrStore(key, time.Now()); seen {
			continue
		}
		logger.Log.Warn().Str("component", "moderation").Str("category", cat).Str("classifier", c.Version).
			Str("classifier_model_version", c.ModelVersion).Str("moderator_model_version", version).
			Msg("the classifier was trained for another moderator version; using the moderator's score")
	}
}
