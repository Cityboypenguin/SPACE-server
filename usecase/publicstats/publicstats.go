// Package publicstats は、ログインなしで誰でも取れる「サービス全体の数字」を返す。
//
// Senshu-Universe の公開サイト（静的サイト）が「数字でわかる！」の欄に出すためのもの。
//
// ■ 出すのは合計の5つと、集計した時刻だけ
//
// 引数は受け取らない。「コミュニティごと」「期間を指定して」のような絞り込みを
// 足すと、件数が小さい組み合わせで特定の人の行動が推し量れるようになる。
// 足したくなったら、その数字を公開してよいかを先に決めること。
//
// ■ 結果はプロセス内で覚えておく
//
// ログインが要らないので、誰でも何度でも呼べる。呼ばれるたびに COUNT を流すと、
// 1 vCPU の DB を叩かせる入口になる。サイト側（ブラウザーのキャッシュ）で
// 減らしても、API を直に呼ばれれば意味が無いので、守りはこちらで持つ。
// 期限切れの直後に同時に来たものは singleflight で1本の集計にまとめる
// （infra/cache の管理画面のサマリーと同じ形）。
package publicstats

import (
	"context"
	"sync"
	"time"

	"github.com/Cityboypenguin/SPACE-server/repository"
	"golang.org/x/sync/singleflight"
)

// Stats は公開する数字。
type Stats struct {
	Users       int // 登録者数（今いる人。退会手続き中・削除済みは数えない）
	ActiveUsers int // 直近3日以内に使った人（管理画面の currentActiveUsers と同じ）
	Posts       int // 投稿数（返信は含めない。削除済みは数えない）
	Likes       int // いいねの数
	Communities int // コミュニティの数
	AsOf        time.Time
}

// fields は集計に要るフィールドの名前。管理画面のサマリーと同じ SQL を使うので、
// 数え方は infra/mysql/analytics_repository.go の対応表に従う。
var fields = repository.NewFieldSet([]string{"totalUsers", "currentActiveUsers", "totalPosts", "totalLikes", "totalCommunities"})

// DefaultTTL は結果を覚えておく時間。公開サイトの数字が10分遅れても困らない。
const DefaultTTL = 10 * time.Minute

// computeTimeout は1回の集計にかけてよい時間。
const computeTimeout = 10 * time.Second

type UseCase interface {
	Execute(ctx context.Context) (Stats, error)
}

type Interactor struct {
	repo repository.AnalyticsRepository
	ttl  time.Duration

	sf      singleflight.Group
	mu      sync.RWMutex
	cached  Stats
	expires time.Time
	has     bool

	// now はテストで時間を進めるための差し替え口。
	now func() time.Time
}

var _ UseCase = (*Interactor)(nil)

// New の repo には、キャッシュを挟まないリポジトリを渡すこと。管理画面用の
// キャッシュ越しに読むと、AsOf より古い数字を「この時刻の値」として出してしまう。
func New(repo repository.AnalyticsRepository, ttl time.Duration) *Interactor {
	return &Interactor{repo: repo, ttl: ttl, now: time.Now}
}

func (uc *Interactor) Execute(ctx context.Context) (Stats, error) {
	uc.mu.RLock()
	if uc.has && uc.now().Before(uc.expires) {
		s := uc.cached
		uc.mu.RUnlock()
		return s, nil
	}
	uc.mu.RUnlock()

	ch := uc.sf.DoChan("stats", func() (any, error) {
		// 集計は最初に来た1人のリクエストに紐づけない。その人が切断すると、
		// 待っている全員が巻き添えで失敗するため。
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), computeTimeout)
		defer cancel()
		return uc.compute(cctx)
	})
	select {
	case res := <-ch:
		if res.Err != nil {
			return Stats{}, res.Err
		}
		return res.Val.(Stats), nil
	case <-ctx.Done():
		return Stats{}, ctx.Err()
	}
}

// retryAfterFailure は、集計に失敗したあと前の数字を出し続ける時間。
// これが無いと、DB が不調な間は来たリクエストの数だけ集計をやり直す。
const retryAfterFailure = time.Minute

func (uc *Interactor) compute(ctx context.Context) (Stats, error) {
	s, err := uc.query(ctx)
	uc.mu.Lock()
	defer uc.mu.Unlock()
	if err != nil {
		// 前に取れた数字があればそれを返す。古さは AsOf で分かるので、
		// 誤った「現在」にはならない。
		if !uc.has {
			return Stats{}, err
		}
		uc.expires = uc.now().Add(retryAfterFailure)
		return uc.cached, nil
	}
	uc.cached, uc.expires, uc.has = s, s.AsOf.Add(uc.ttl), true
	return s, nil
}

func (uc *Interactor) query(ctx context.Context) (Stats, error) {
	at := uc.now()
	sum, err := uc.repo.GetAnalyticsSummary(ctx, fields)
	if err != nil {
		return Stats{}, err
	}
	return Stats{
		Users:       sum.TotalUsers,
		ActiveUsers: sum.CurrentActiveUsers,
		Posts:       sum.TotalPosts,
		Likes:       sum.TotalLikes,
		Communities: sum.TotalCommunities,
		AsOf:        at,
	}, nil
}
