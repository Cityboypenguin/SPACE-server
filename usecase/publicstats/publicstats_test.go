package publicstats

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Cityboypenguin/SPACE-server/model"
	"github.com/Cityboypenguin/SPACE-server/repository"
)

type fakeRepo struct {
	repository.AnalyticsRepository // 使わないメソッドは呼ばれたら落ちる
	calls                          atomic.Int32
	fail                           atomic.Bool
	gate                           chan struct{} // nil でなければ、閉じられるまで集計を止める
	gotFields                      repository.FieldSet
}

func (f *fakeRepo) GetAnalyticsSummary(ctx context.Context, fields repository.FieldSet) (*model.AnalyticsSummary, error) {
	n := f.calls.Add(1)
	f.gotFields = fields
	if f.gate != nil {
		<-f.gate
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if f.fail.Load() {
		return nil, errors.New("db down")
	}
	return &model.AnalyticsSummary{
		TotalUsers: 546 + int(n), CurrentActiveUsers: 63, MAU: 142, TotalPosts: 2895, TotalLikes: 10636, TotalCommunities: 47,
		// 公開しない項目は持っていても出ないこと
		FrozenUsersCount: 9, TotalReports: 9,
	}, nil
}

type clock struct{ t time.Time }

func (c *clock) now() time.Time      { return c.t }
func (c *clock) add(d time.Duration) { c.t = c.t.Add(d) }

func newTest(repo *fakeRepo) (*Interactor, *clock) {
	c := &clock{t: time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)}
	uc := New(repo, DefaultTTL)
	uc.now = c.now
	return uc, c
}

func TestExecute_AsksOnlyForPublicFields(t *testing.T) {
	repo := &fakeRepo{}
	uc, c := newTest(repo)
	s, err := uc.Execute(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := Stats{Users: 547, ActiveUsers: 63, Posts: 2895, Likes: 10636, Communities: 47, AsOf: c.t}
	if s != want {
		t.Fatalf("got %+v, want %+v", s, want)
	}
	for _, name := range []string{"totalUsers", "currentActiveUsers", "totalPosts", "totalLikes", "totalCommunities"} {
		if !repo.gotFields.Wants(name) {
			t.Errorf("%s が要求されていない", name)
		}
	}
	// 公開しない集計は走らせない（費用の面でも）
	for _, name := range []string{"frozenUsersCount", "totalReports", "totalMessages", "dau", "mau"} {
		if repo.gotFields.Wants(name) {
			t.Errorf("%s まで要求している", name)
		}
	}
}

func TestExecute_CachesUntilTTL(t *testing.T) {
	repo := &fakeRepo{}
	uc, c := newTest(repo)
	first, _ := uc.Execute(context.Background())
	c.add(DefaultTTL - time.Second)
	if s, _ := uc.Execute(context.Background()); s != first || repo.calls.Load() != 1 {
		t.Fatalf("期限内なのに集計し直した: calls=%d", repo.calls.Load())
	}
	c.add(time.Second)
	s, _ := uc.Execute(context.Background())
	if repo.calls.Load() != 2 || s.Users != 548 || !s.AsOf.Equal(c.t) {
		t.Fatalf("期限切れ後に集計し直していない: calls=%d %+v", repo.calls.Load(), s)
	}
}

func TestExecute_ConcurrentMissesShareOneQuery(t *testing.T) {
	repo := &fakeRepo{gate: make(chan struct{})}
	uc, _ := newTest(repo)
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := uc.Execute(context.Background()); err != nil {
				t.Error(err)
			}
		}()
	}
	// 全員が singleflight に入るまで待ってから集計を通す
	for repo.calls.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(20 * time.Millisecond)
	close(repo.gate)
	wg.Wait()
	if n := repo.calls.Load(); n != 1 {
		t.Fatalf("集計が %d 本走った（1本にまとまるはず）", n)
	}
}

func TestExecute_FirstCallerCancelDoesNotFailOthers(t *testing.T) {
	repo := &fakeRepo{gate: make(chan struct{})}
	uc, _ := newTest(repo)

	ctx, cancel := context.WithCancel(context.Background())
	firstErr := make(chan error, 1)
	go func() { _, err := uc.Execute(ctx); firstErr <- err }()
	for repo.calls.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	second := make(chan error, 1)
	go func() { _, err := uc.Execute(context.Background()); second <- err }()

	cancel()
	if err := <-firstErr; !errors.Is(err, context.Canceled) {
		t.Fatalf("切断した本人には取り消しが返るはず: %v", err)
	}
	close(repo.gate)
	if err := <-second; err != nil {
		t.Fatalf("先に来た人の切断に巻き込まれた: %v", err)
	}
}

func TestExecute_FailureWithoutPreviousValue(t *testing.T) {
	repo := &fakeRepo{}
	repo.fail.Store(true)
	uc, _ := newTest(repo)
	if _, err := uc.Execute(context.Background()); err == nil {
		t.Fatal("前の数字が無いのに成功した")
	}
}

func TestExecute_FailureServesPreviousValueAndBacksOff(t *testing.T) {
	repo := &fakeRepo{}
	uc, c := newTest(repo)
	first, _ := uc.Execute(context.Background())

	c.add(DefaultTTL)
	repo.fail.Store(true)
	s, err := uc.Execute(context.Background())
	if err != nil || s != first {
		t.Fatalf("失敗時は前の数字（AsOf も前のまま）を返すはず: %+v %v", s, err)
	}
	calls := repo.calls.Load()

	// 不調の間、来るたびに集計し直さない
	c.add(retryAfterFailure - time.Second)
	uc.Execute(context.Background())
	if repo.calls.Load() != calls {
		t.Fatal("失敗の直後に集計し直した")
	}

	c.add(time.Second)
	repo.fail.Store(false)
	s, _ = uc.Execute(context.Background())
	if repo.calls.Load() != calls+1 || !s.AsOf.Equal(c.t) {
		t.Fatalf("回復後に集計し直していない: %+v", s)
	}
}
