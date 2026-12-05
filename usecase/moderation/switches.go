package moderation

import (
	"context"
	"fmt"

	"github.com/Cityboypenguin/SPACE-server/model"
)

// 管理画面で、AI による判定を種類ごとに止める・動かすスイッチ（system_settings の
// キー。'true' で動かす。初期値はマイグレーション 154 で 'false'）。
const (
	SettingVideoEnabled = "moderation_video_enabled"
	SettingImageEnabled = "moderation_image_enabled"
)

// Switches はスイッチを読む（repository.SystemSettingRepository）。
type Switches interface {
	GetBool(ctx context.Context, key string) (bool, error)
}

// SwitchKey は種類 kind のスイッチのキー。
func SwitchKey(kind model.ModerationMediaKind) (string, error) {
	switch kind {
	case model.ModerationVideo:
		return SettingVideoEnabled, nil
	case model.ModerationImage:
		return SettingImageEnabled, nil
	}
	return "", fmt.Errorf("unknown moderation media kind: %q", kind)
}

// switchedOn は種類 kind のスイッチが入っているか。Switches が無ければ入っているとみなす（試験用）。
func (s *Scanner) switchedOn(ctx context.Context, kind model.ModerationMediaKind) (bool, error) {
	if s.d.Switches == nil {
		return true, nil
	}
	key, err := SwitchKey(kind)
	if err != nil {
		return false, err
	}
	return s.d.Switches.GetBool(ctx, key)
}
