package report

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/Cityboypenguin/SPACE-server/model"
	"github.com/Cityboypenguin/SPACE-server/repository"
	"github.com/google/uuid"
)

type CreateReportUsecase struct {
	reportRepo  repository.ReportRepository
	settingRepo repository.SystemSettingRepository
	notifier    ReportCreatedNotifier
}

func NewCreateReportUsecase(reportRepo repository.ReportRepository, settingRepo repository.SystemSettingRepository, notifier ReportCreatedNotifier) *CreateReportUsecase {
	return &CreateReportUsecase{
		reportRepo:  reportRepo,
		settingRepo: settingRepo,
		notifier:    notifier,
	}
}

type CreateReportInput struct {
	ReporterID int64
	// ReporterKind は ReporterID がどの表の ID か。空なら利用者。
	ReporterKind model.ReporterKind
	TargetType   model.ReportTargetType
	TargetID     string
	Reason       string
	CustomReason *string
	Content      *string
	// ReportedContent は通報時点の内容の写し。メッセージ・質問・回答・投票のときだけ渡す。
	ReportedContent *model.ReportedContent
}

func (u *CreateReportUsecase) Execute(ctx context.Context, input CreateReportInput) (*model.Report, error) {
	kind := input.ReporterKind
	if kind == "" {
		kind = model.ReporterUser
	}
	if kind != model.ReporterUser && kind != model.ReporterAdministrator {
		return nil, fmt.Errorf("unknown reporter kind: %s", kind)
	}

	// 通報の停止は利用者からの通報を止めるためのもの。管理者が見つけたものは、
	// 停止中でも記録して対応できるようにする。
	if kind == model.ReporterUser {
		isEnabled, err := u.settingRepo.GetBool(ctx, "is_report_enabled")
		if err != nil {
			return nil, fmt.Errorf("failed to fetch system setting: %w", err)
		}

		if !isEnabled {
			return nil, errors.New("現在、システム全体の通報機能は一時的に停止されています")
		}
	}

	if input.TargetID == "" || input.Reason == "" {
		return nil, errors.New("invalid report input: targetID and reason are required")
	}

	// 管理者の ID は利用者の ID と番号が重なるので、比べると別人を自分と取り違える。
	if kind == model.ReporterUser && input.TargetType == model.TargetUser && input.TargetID == strconv.FormatInt(input.ReporterID, 10) {
		return nil, errors.New("自分自身を通報することはできません")
	}

	now := time.Now()
	report := &model.Report{
		ID:           uuid.New().String(),
		ReporterID:   input.ReporterID,
		ReporterKind: kind,
		TargetType:   input.TargetType,
		TargetID:     input.TargetID,
		Reason:       input.Reason,
		CustomReason: input.CustomReason,
		Status:       model.StatusPending,
		CreatedAt:    now,
		UpdatedAt:    now,
	}

	// 保存時に通報された投稿のスナップショット（本文）を保存する
	if input.Content != nil {
		report.PostContent = input.Content
	}
	report.ReportedContent = input.ReportedContent

	if err := u.reportRepo.Save(ctx, report); err != nil {
		return nil, err
	}

	u.notifier.Notify(ctx, report)

	return report, nil
}
