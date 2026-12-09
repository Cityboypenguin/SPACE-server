package report

import (
	"context"
	"errors"
	"testing"

	"github.com/Cityboypenguin/SPACE-server/internal/auth"
	"github.com/Cityboypenguin/SPACE-server/model"
	"github.com/Cityboypenguin/SPACE-server/repository"
)

// fakeReportRepo records the last saved report and satisfies ReportRepository.
// Only Save is exercised here; the other methods are unused by CreateReportUsecase.
type fakeReportRepo struct {
	repository.ReportRepository
	saved   *model.Report
	saveErr error
}

func (f *fakeReportRepo) Save(_ context.Context, r *model.Report) error {
	if f.saveErr != nil {
		return f.saveErr
	}
	f.saved = r
	return nil
}

type fakeSettingRepo struct {
	repository.SystemSettingRepository
	enabled bool
	err     error
}

func (f *fakeSettingRepo) GetBool(_ context.Context, _ string) (bool, error) {
	return f.enabled, f.err
}

type fakeNotifier struct{ notified []*model.Report }

func (f *fakeNotifier) Notify(_ context.Context, report *model.Report) {
	f.notified = append(f.notified, report)
}

func newUsecase(reportRepo *fakeReportRepo, enabled bool) *CreateReportUsecase {
	return NewCreateReportUsecase(reportRepo, &fakeSettingRepo{enabled: enabled}, &fakeNotifier{})
}

func TestCreateReport_RejectedWhenDisabled(t *testing.T) {
	repo := &fakeReportRepo{}
	_, err := newUsecase(repo, false).Execute(context.Background(), CreateReportInput{
		ReporterID: 1,
		TargetType: model.TargetPost,
		TargetID:   "42",
		Reason:     "spam",
	})
	if err == nil {
		t.Fatal("expected error when report feature disabled, got nil")
	}
	if repo.saved != nil {
		t.Fatal("report must not be saved when feature disabled")
	}
}

func TestCreateReport_RequiresTargetAndReason(t *testing.T) {
	cases := []struct {
		name  string
		input CreateReportInput
	}{
		{"missing target", CreateReportInput{ReporterID: 1, TargetType: model.TargetPost, TargetID: "", Reason: "spam"}},
		{"missing reason", CreateReportInput{ReporterID: 1, TargetType: model.TargetPost, TargetID: "42", Reason: ""}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := &fakeReportRepo{}
			if _, err := newUsecase(repo, true).Execute(context.Background(), tc.input); err == nil {
				t.Fatal("expected validation error, got nil")
			}
		})
	}
}

func TestCreateReport_RejectsSelfReport(t *testing.T) {
	repo := &fakeReportRepo{}
	_, err := newUsecase(repo, true).Execute(context.Background(), CreateReportInput{
		ReporterID: 7,
		TargetType: model.TargetUser,
		TargetID:   "7",
		Reason:     "abuse",
	})
	if err == nil {
		t.Fatal("expected error reporting oneself, got nil")
	}
}

func TestCreateReport_SavesPendingReport(t *testing.T) {
	repo := &fakeReportRepo{}
	content := "offending post body"
	got, err := newUsecase(repo, true).Execute(context.Background(), CreateReportInput{
		ReporterID: 7,
		TargetType: model.TargetPost,
		TargetID:   "42",
		Reason:     "spam",
		Content:    &content,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if repo.saved == nil {
		t.Fatal("expected report to be saved")
	}
	if got.Status != model.StatusPending {
		t.Errorf("status = %q, want %q", got.Status, model.StatusPending)
	}
	if got.PostContent == nil || *got.PostContent != content {
		t.Errorf("post content snapshot not persisted: %v", got.PostContent)
	}
	if got.ID == "" {
		t.Error("expected a generated report ID")
	}
}

func TestCreateReport_PropagatesSaveError(t *testing.T) {
	repo := &fakeReportRepo{saveErr: errors.New("db down")}
	if _, err := newUsecase(repo, true).Execute(context.Background(), CreateReportInput{
		ReporterID: 1,
		TargetType: model.TargetPost,
		TargetID:   "42",
		Reason:     "spam",
	}); err == nil {
		t.Fatal("expected save error to propagate")
	}
}

type fakeFindReportRepo struct {
	repository.ReportRepository
	report *model.Report
}

func (f *fakeFindReportRepo) FindByID(context.Context, string) (*model.Report, error) {
	return f.report, nil
}

func TestManageReport_GetByIDRequiresAdmin(t *testing.T) {
	want := &model.Report{ID: "r1"}
	uc := NewManageReportUsecase(&fakeFindReportRepo{report: want})

	studentCtx := auth.WithClaims(context.Background(), &auth.Claims{ID: 1, Role: "student"})
	if _, err := uc.GetByID(studentCtx, "r1"); err == nil {
		t.Fatal("a non-admin must not read a report")
	}
	if _, err := uc.GetByID(context.Background(), "r1"); err == nil {
		t.Fatal("an unauthenticated caller must not read a report")
	}

	adminCtx := auth.WithClaims(context.Background(), &auth.Claims{ID: 1, Role: "admin"})
	got, err := uc.GetByID(adminCtx, "r1")
	if err != nil || got != want {
		t.Fatalf("GetByID = %v, %v", got, err)
	}
}

func TestCreateReport_NotifiesOnlyAfterSaving(t *testing.T) {
	notifier := &fakeNotifier{}
	input := CreateReportInput{ReporterID: 1, TargetType: model.TargetPost, TargetID: "42", Reason: "SPAM"}

	repo := &fakeReportRepo{}
	if _, err := NewCreateReportUsecase(repo, &fakeSettingRepo{enabled: true}, notifier).Execute(context.Background(), input); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if len(notifier.notified) != 1 || notifier.notified[0] != repo.saved {
		t.Fatalf("notified = %v, want the saved report", notifier.notified)
	}

	notifier = &fakeNotifier{}
	failing := &fakeReportRepo{saveErr: errors.New("db down")}
	if _, err := NewCreateReportUsecase(failing, &fakeSettingRepo{enabled: true}, notifier).Execute(context.Background(), input); err == nil {
		t.Fatal("expected the save error")
	}
	if _, err := NewCreateReportUsecase(&fakeReportRepo{}, &fakeSettingRepo{enabled: false}, notifier).Execute(context.Background(), input); err == nil {
		t.Fatal("expected the disabled error")
	}
	if len(notifier.notified) != 0 {
		t.Fatal("must not notify about a report that was not saved")
	}
}

// 管理者の ID は利用者の ID と番号が重なる。管理者 7 が利用者 7 を通報しても、
// 自分自身の通報として断ってはいけない。種類も保存されていないと、一覧で
// 利用者 7 の通報に見えてしまう。
func TestCreateReport_AdministratorReport(t *testing.T) {
	repo := &fakeReportRepo{}
	got, err := newUsecase(repo, true).Execute(context.Background(), CreateReportInput{
		ReporterID:   7,
		ReporterKind: model.ReporterAdministrator,
		TargetType:   model.TargetUser,
		TargetID:     "7",
		Reason:       "HARASSMENT",
	})
	if err != nil {
		t.Fatalf("an administrator must be able to report user 7: %v", err)
	}
	if got.ReporterKind != model.ReporterAdministrator || repo.saved.ReporterKind != model.ReporterAdministrator {
		t.Fatalf("saved kind = %q, want administrator", repo.saved.ReporterKind)
	}
}

// 通報の停止は利用者の通報を止めるもの。管理者の通報は受け付ける。
func TestCreateReport_AdministratorReportWhileDisabled(t *testing.T) {
	input := CreateReportInput{ReporterID: 1, TargetType: model.TargetPost, TargetID: "42", Reason: "SPAM"}

	if _, err := newUsecase(&fakeReportRepo{}, false).Execute(context.Background(), input); err == nil {
		t.Fatal("a user's report must be refused while reports are disabled")
	}
	input.ReporterKind = model.ReporterAdministrator
	repo := &fakeReportRepo{}
	if _, err := newUsecase(repo, false).Execute(context.Background(), input); err != nil {
		t.Fatalf("an administrator's report must be accepted while reports are disabled: %v", err)
	}
	if repo.saved == nil {
		t.Fatal("the administrator's report was not saved")
	}
}

func TestCreateReport_DefaultsToUserAndRejectsUnknownKinds(t *testing.T) {
	repo := &fakeReportRepo{}
	got, err := newUsecase(repo, true).Execute(context.Background(), CreateReportInput{
		ReporterID: 1, TargetType: model.TargetPost, TargetID: "42", Reason: "SPAM",
	})
	if err != nil || got.ReporterKind != model.ReporterUser {
		t.Fatalf("kind = %v, err %v; want user", got, err)
	}
	if _, err := newUsecase(&fakeReportRepo{}, true).Execute(context.Background(), CreateReportInput{
		ReporterID: 1, ReporterKind: "robot", TargetType: model.TargetPost, TargetID: "42", Reason: "SPAM",
	}); err == nil {
		t.Fatal("an unknown reporter kind must be refused")
	}
}
