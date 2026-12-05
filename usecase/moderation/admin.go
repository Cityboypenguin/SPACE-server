package moderation

import (
	"context"
	"strconv"
	"time"

	"github.com/Cityboypenguin/SPACE-server/model"
	"github.com/Cityboypenguin/SPACE-server/repository"
)

// SettingsStore はスイッチを読み書きする（repository.SystemSettingRepository）。
type SettingsStore interface {
	Switches
	Update(ctx context.Context, key, value string, updatedAt int64) error
}

// Admin は管理画面の「AI による判定」（スイッチと、動いている様子）。
type Admin struct {
	repo     repository.ModerationRepository
	settings SettingsStore
	// classifier は moderator。MODERATOR_URL が無ければ nil。
	classifier Classifier
	// videoReady は動画からコマを抜けるか（ffmpeg があるか）。
	videoReady bool
	now        func() time.Time
}

// NewAdmin を作る。classifier は MODERATOR_URL が無ければ nil。
func NewAdmin(repo repository.ModerationRepository, settings SettingsStore, classifier Classifier, videoReady bool) *Admin {
	return &Admin{repo: repo, settings: settings, classifier: classifier, videoReady: videoReady, now: time.Now}
}

// AdminStatus は管理画面に出す様子。
type AdminStatus struct {
	// Configured は判定サービスの場所（MODERATOR_URL）が設定されているか。
	Configured bool
	// Reachable は判定サービスに今届くか。ModelVersion はそのときのモデルの版。
	Reachable    bool
	ModelVersion string
	Kinds        []KindStatus
}

// KindStatus は動画・画像それぞれの様子。
type KindStatus struct {
	Kind    model.ModerationMediaKind
	Enabled bool
	// Ready はこのサーバーで判定できるか（動画は ffmpeg が要る）。
	Ready bool
	model.ModerationActivity
}

// statusWindow は「最近判定した件数」を数える長さ。
const statusWindow = 24 * time.Hour

// reachTimeout は判定サービスに届くかを確かめるのに待つ時間（判定中でも版はすぐ返る）。
const reachTimeout = 3 * time.Second

func (a *Admin) Status(ctx context.Context) (AdminStatus, error) {
	st := AdminStatus{Configured: a.classifier != nil}
	if a.classifier != nil {
		cctx, cancel := context.WithTimeout(ctx, reachTimeout)
		v, err := a.classifier.ModelVersion(cctx)
		cancel()
		if err == nil {
			st.Reachable, st.ModelVersion = true, v
		}
	}
	activity, err := a.repo.ModerationActivity(ctx, a.now().Add(-statusWindow), maxAttempts)
	if err != nil {
		return AdminStatus{}, err
	}
	for _, kind := range []model.ModerationMediaKind{model.ModerationVideo, model.ModerationImage} {
		key, _ := SwitchKey(kind)
		on, err := a.settings.GetBool(ctx, key)
		if err != nil {
			return AdminStatus{}, err
		}
		st.Kinds = append(st.Kinds, KindStatus{
			Kind:               kind,
			Enabled:            on,
			Ready:              st.Configured && (kind != model.ModerationVideo || a.videoReady),
			ModerationActivity: activity[kind],
		})
	}
	return st, nil
}

// SetEnabled は種類 kind の判定を動かす（enabled）・止める。見回りは次の1件から従う。
func (a *Admin) SetEnabled(ctx context.Context, kind model.ModerationMediaKind, enabled bool) error {
	key, err := SwitchKey(kind)
	if err != nil {
		return err
	}
	return a.settings.Update(ctx, key, strconv.FormatBool(enabled), a.now().Unix())
}
