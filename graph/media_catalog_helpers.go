package graph

import (
	"context"
	"fmt"
	"strings"

	gqlmodel "github.com/Cityboypenguin/SPACE-server/graph/model"
	"github.com/Cityboypenguin/SPACE-server/model"
	"github.com/Cityboypenguin/SPACE-server/repository"
	courseimageusecase "github.com/Cityboypenguin/SPACE-server/usecase/courseimage"
)

func mediaCatalogFilter(ctx context.Context, placement *gqlmodel.MediaPlacement, uploaderID *string) (repository.MediaCatalogFilter, error) {
	filter := repository.MediaCatalogFilter{}
	if placement != nil {
		p := model.MediaPlacement(strings.ToLower(string(*placement)))
		filter.Placement = &p
	}
	if uploaderID != nil {
		id, err := decodeGraphID(ctx, "user", *uploaderID)
		if err != nil {
			return filter, fmt.Errorf("invalid user id")
		}
		filter.UploaderID = &id
	}
	return filter, nil
}

// reportGraphID は通報の対象の ID を createReport に渡せる形にする。
func reportGraphID(targetType model.ReportTargetType, id int64) string {
	return encodeGraphID(reportTargetKind(gqlmodel.ReportTargetType(targetType)), id)
}

func toAdminMediaPlace(item *model.CatalogMedia) *gqlmodel.AdminMediaPlace {
	target := item.Placement.ReportTarget()
	place := &gqlmodel.AdminMediaPlace{
		Placement:        gqlmodel.MediaPlacement(strings.ToUpper(string(item.Placement))),
		TargetDeleted:    item.TargetDeleted,
		ReportTargetType: gqlmodel.ReportTargetType(target),
		ReportTargetID:   reportGraphID(target, item.TargetID),
		ReportCount:      int32(item.ReportCount),
	}
	if item.PlaceName != "" {
		name := item.PlaceName
		place.Name = &name
	}
	if item.Placement == model.MediaPlacementPost {
		id := encodeGraphID("post", item.TargetID)
		place.PostID = &id
	}
	if item.CourseID != nil {
		id := encodeGraphID("course", *item.CourseID)
		place.CourseID = &id
	}
	if item.CommunityID != nil {
		id := encodeGraphID("community", *item.CommunityID)
		place.CommunityID = &id
	}
	return place
}

func (r *Resolver) toAdminCatalogImage(item *model.CatalogMedia) *gqlmodel.AdminCatalogImage {
	// チャットの添付は非公開の置き場にある（分離前のものは公開側）。それ以外は公開側。
	url := r.StorageRepository.PublicURL(item.Media.StorageKey)
	if item.Placement == model.MediaPlacementCommunityChat || item.Placement == model.MediaPlacementCourseChat {
		url = r.messageMediaURL(item.Media.StorageKey)
	}
	out := &gqlmodel.AdminCatalogImage{
		ID:                encodeGraphID("media", item.Media.ID),
		URL:               url,
		Place:             toAdminMediaPlace(item),
		UploaderID:        encodeGraphID("user", item.Uploader.ID),
		UploaderName:      item.Uploader.Name,
		UploaderAccountID: item.Uploader.AccountID,
		CreatedAt:         item.Media.CreatedAt.Format(timeFormat),
	}
	if item.Media.Width != nil {
		w := int32(*item.Media.Width)
		out.Width = &w
	}
	if item.Media.Height != nil {
		h := int32(*item.Media.Height)
		out.Height = &h
	}
	return out
}

// removedImageFilter は外した画像の一覧の絞り込みを読み解く。場所の指定が無ければ全ての場所。
func removedImageFilter(ctx context.Context, placement *gqlmodel.MediaPlacement, uploaderID *string) (repository.CourseChatImageFilter, error) {
	catalog, err := mediaCatalogFilter(ctx, placement, uploaderID)
	if err != nil {
		return repository.CourseChatImageFilter{}, err
	}
	filter := repository.CourseChatImageFilter{UploaderID: catalog.UploaderID}
	for _, p := range model.MediaPlacements {
		if catalog.Placement != nil && *catalog.Placement != p {
			continue
		}
		if src, ok := model.SourceForPlacement(p); ok {
			filter.Sources = append(filter.Sources, src)
		}
	}
	if len(filter.Sources) == 0 {
		return filter, fmt.Errorf("invalid placement")
	}
	return filter, nil
}

func (r *Resolver) toAdminRemovedImage(img *model.RemovedCourseChatImage) *gqlmodel.AdminRemovedImage {
	item := &model.CatalogMedia{
		Placement:   img.Source.Placement(),
		TargetID:    img.TargetID,
		PlaceName:   img.CourseName,
		CourseID:    img.CourseID,
		CommunityID: img.CommunityID,
	}
	if img.Source == model.CourseChatImageSourceCommunityIcon {
		id := img.TargetID
		item.CommunityID = &id
	}
	out := &gqlmodel.AdminRemovedImage{
		ID:                encodeGraphID("media", img.MediaID),
		URL:               r.messageMediaURL(img.RemovedKey),
		Place:             toAdminMediaPlace(item),
		UploaderID:        encodeGraphID("user", img.Uploader.ID),
		UploaderName:      img.Uploader.Name,
		UploaderAccountID: img.Uploader.AccountID,
		CreatedAt:         img.CreatedAt.Format(timeFormat),
		RemovedAt:         img.RemovedAt.Format(timeFormat),
		Reported:          img.Reported,
	}
	if !img.Reported {
		expiresAt := img.RemovedAt.Add(courseimageusecase.RemovedRetention).Format(timeFormat)
		out.ExpiresAt = &expiresAt
	}
	return out
}
