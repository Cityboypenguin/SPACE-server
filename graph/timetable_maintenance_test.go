package graph

import (
	"context"
	"testing"

	gqlmodel "github.com/Cityboypenguin/SPACE-server/graph/model"
	"github.com/Cityboypenguin/SPACE-server/internal/apperr"
	"github.com/Cityboypenguin/SPACE-server/internal/auth"
	systemsettings "github.com/Cityboypenguin/SPACE-server/usecase/system_settings"
)

type timetableMaintenanceSettings struct {
	value string
	err   error
}

func (s timetableMaintenanceSettings) Get(context.Context, string) (string, error) {
	return s.value, s.err
}

func (s timetableMaintenanceSettings) GetBool(context.Context, string) (bool, error) {
	return s.value == "true", s.err
}

func (s timetableMaintenanceSettings) Update(context.Context, string, string, int64) error {
	return s.err
}

func TestEnsureTimetableEnabled(t *testing.T) {
	as := func(id int64, role string) context.Context {
		return auth.WithClaims(context.Background(), &auth.Claims{ID: id, Role: role})
	}

	tests := []struct {
		name    string
		ctx     context.Context
		setting string
		wantErr bool
	}{
		{name: "稼働中の利用者", ctx: as(10, "user"), setting: "true"},
		{name: "未設定は稼働扱い", ctx: as(10, "user"), setting: ""},
		{name: "停止中の利用者", ctx: as(10, "user"), setting: "false", wantErr: true},
		{name: "停止中も管理者は利用可能", ctx: as(1, "administrator"), setting: "false"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resolver := &Resolver{
				ManageSystemSettingUsecase: *systemsettings.NewManageSystemSettingUsecase(timetableMaintenanceSettings{value: tt.setting}),
			}
			err := resolver.ensureTimetableEnabled(tt.ctx)
			if tt.wantErr {
				if apperr.CodeOf(err) != apperr.CodeForbidden {
					t.Fatalf("got error %v, want forbidden", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestTimetableResolversBlockedDuringMaintenance(t *testing.T) {
	ctx := auth.WithClaims(context.Background(), &auth.Claims{ID: 10, Role: "user"})
	resolver := &Resolver{
		ManageSystemSettingUsecase: *systemsettings.NewManageSystemSettingUsecase(timetableMaintenanceSettings{value: "false"}),
	}
	queries := resolver.Query()
	mutations := resolver.Mutation()

	cases := []struct {
		name string
		call func() error
	}{
		{"course search", func() error { _, err := queries.SearchCourses(ctx, "月", 1, nil, nil, nil); return err }},
		{"my timetable", func() error { _, err := queries.MyTimetable(ctx, nil, nil); return err }},
		{"other user's timetable", func() error { _, err := queries.UserTimetable(ctx, "", nil, nil); return err }},
		{"timetable profile", func() error { _, err := queries.UserTimetableProfile(ctx, "", nil, nil); return err }},
		{"course years", func() error { _, err := queries.CourseYears(ctx); return err }},
		{"register timetable entry", func() error { _, err := mutations.RegisterTimetableEntry(ctx, ""); return err }},
		{"remove timetable entry", func() error { _, err := mutations.RemoveTimetableEntry(ctx, ""); return err }},
		{"change timetable color", func() error {
			_, err := mutations.SetTimetableEntryColor(ctx, "", gqlmodel.TimetableEntryColorBlue)
			return err
		}},
		{"replace timetable", func() error { _, err := mutations.SetMyTimetable(ctx, 2026, "前期", nil, nil); return err }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.call(); apperr.CodeOf(err) != apperr.CodeForbidden {
				t.Fatalf("got error %v, want forbidden", err)
			}
		})
	}
}
