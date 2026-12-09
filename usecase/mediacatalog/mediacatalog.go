// Package mediacatalog は保存されている画像・動画を、使われている場所ごとにまとめて見る
// 管理画面の一覧（検閲用）。DM の添付は含めない。
package mediacatalog

import (
	"context"

	"github.com/Cityboypenguin/SPACE-server/internal/authz"
	"github.com/Cityboypenguin/SPACE-server/model"
	"github.com/Cityboypenguin/SPACE-server/repository"
)

type Service struct {
	repo repository.MediaCatalogRepository
}

func NewService(repo repository.MediaCatalogRepository) *Service {
	return &Service{repo: repo}
}

func (s *Service) ListImages(ctx context.Context, filter repository.MediaCatalogFilter, limit, offset int) ([]*model.CatalogMedia, int, error) {
	if _, err := authz.RequireAdmin(ctx); err != nil {
		return nil, 0, err
	}
	return s.repo.ListImages(ctx, filter, limit, offset)
}

func (s *Service) ListVideos(ctx context.Context, filter repository.MediaCatalogFilter, limit, offset int) ([]*model.CatalogMedia, int, error) {
	if _, err := authz.RequireAdmin(ctx); err != nil {
		return nil, 0, err
	}
	return s.repo.ListVideos(ctx, filter, limit, offset)
}
