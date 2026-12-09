package repository

import (
	"context"

	"github.com/Cityboypenguin/SPACE-server/model"
)

// MediaCatalogFilter は一覧の絞り込み。nil は絞らない。
type MediaCatalogFilter struct {
	Placement  *model.MediaPlacement
	UploaderID *int64
}

// MediaCatalogRepository は保存されている画像・動画を、使われている場所ごとにまとめて
// 見る管理用の口（検閲用）。DM の添付は返さない。
type MediaCatalogRepository interface {
	// ListImages は新しい順。どこにも付いていない画像（差し替えた古いアイコンなど）は返さない。
	ListImages(ctx context.Context, filter MediaCatalogFilter, limit, offset int) ([]*model.CatalogMedia, int, error)
	// ListVideos は新しい順。ファイルを消し終えた動画は返さない。各項目の Video が入る。
	ListVideos(ctx context.Context, filter MediaCatalogFilter, limit, offset int) ([]*model.CatalogMedia, int, error)
}
