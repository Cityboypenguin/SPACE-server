package graph

import (
	"context"
	"fmt"
	"sort"
	"time"

	gqlmodel "github.com/Cityboypenguin/SPACE-server/graph/model"
	"github.com/Cityboypenguin/SPACE-server/internal/apperr"
	"github.com/Cityboypenguin/SPACE-server/internal/authz"
	"github.com/Cityboypenguin/SPACE-server/internal/upload"
	"github.com/Cityboypenguin/SPACE-server/model"
	"github.com/Cityboypenguin/SPACE-server/repository"
)

// presignedUploadURL generates a presigned put URL for one upload kind.
//
// 上限も受け付ける Content-Type も kind（internal/upload）から取る。ここへ数字を
// 直接書くと、受け入れ時の検査（upload.Verify）と食い違う。食い違いは「URLは
// 出るのに保存できない」という形で出るので、書いた本人には気づきにくい。
//
// ownerSegment はキーの2段目（利用者ごとに分けるため）。空なら省く。
func (r *queryResolver) presignedUploadURL(ctx context.Context, kind upload.Kind, ownerSegment string, contentType string) (*gqlmodel.PresignedUploadURL, error) {
	// 署名付きURLを出すのは staging のキーだけ。アプリが参照するキーに対して
	// URLを出すと、そのキーの中身は有効期間のあいだ差し替え可能になる
	// （internal/upload のパッケージコメント参照）。受け入れ時に写した先が
	// 最終キーになるので、クライアントはここで受け取ったキーをそのまま
	// ミューテーションへ渡せばよい（キーの形は知らなくてよい）。
	if err := r.allowImageUploadURL(ctx, kind); err != nil {
		return nil, err
	}
	objectKey, err := kind.NewStagingKey(ownerSegment, contentType)
	if err != nil {
		return nil, err
	}
	// 置き場は種別で決まる（upload.Kind.Private）。引数で選ばせると、DM の添付を
	// 公開側へ上げる経路が取り違えだけで生まれる。
	store := r.StorageRepository
	if kind.Private {
		store = r.MessageStorageRepository
	}
	if kind.Video {
		store = r.VideoStorageRepository
		if store == nil {
			return nil, fmt.Errorf("video storage is not configured")
		}
	}
	uploadURL, err := store.PresignedPutURL(ctx, objectKey, contentType, 15*time.Minute, kind.MaxBytes)
	if err != nil {
		return nil, fmt.Errorf("failed to generate upload url")
	}
	return &gqlmodel.PresignedUploadURL{
		UploadURL: uploadURL,
		ObjectKey: objectKey,
		Headers:   uploadHeaders(store),
	}, nil
}

// allowImageUploadURL は画像の URL の発行回数を数える。動画本体は VideoService が
// 別に数えるので除く。規約ドキュメント（管理者だけ）も除く。
//
// Azure の署名付きURLでは大きさを縛れないので、URL を取り放題にすると、受け入れずに
// staging へ巨大なファイルを置き続けられる（1日で消えるが、その間の容量と通信費がかかる）。
func (r *queryResolver) allowImageUploadURL(ctx context.Context, kind upload.Kind) error {
	if r.ImageUploadRate == nil || kind.Prefix == upload.Video.Prefix || kind.Prefix == upload.TermsDocument.Prefix {
		return nil
	}
	callerID, err := authz.CallerID(ctx)
	if err != nil {
		return err
	}
	ok, err := r.ImageUploadRate.Allow(ctx, callerID)
	if err != nil {
		return err
	}
	if !ok {
		return apperr.InvalidInput("画像のアップロードが短時間に集中しています。しばらく待ってからやり直してください")
	}
	return nil
}

// uploadHeaders は置き場が要求するヘッダーを GraphQL の形へ並べる。
//
// map の走査順は毎回変わるので名前で並べ替える。順が揺れると、同じ要求に
// 対する応答が毎回違うものになり、キャッシュや突き合わせの邪魔になる。
func uploadHeaders(store repository.StorageRepository) []*gqlmodel.UploadHeader {
	required := store.UploadRequestHeaders()
	names := make([]string, 0, len(required))
	for name := range required {
		names = append(names, name)
	}
	sort.Strings(names)

	headers := make([]*gqlmodel.UploadHeader, 0, len(names))
	for _, name := range names {
		headers = append(headers, &gqlmodel.UploadHeader{Name: name, Value: required[name]})
	}
	return headers
}

// toMediaInputs は GraphQL の添付入力をユースケース層の形へ変換する。
//
// 変換するだけで、受け入れ（上限・種別の検査と、署名付きURLの及ばないキーへの
// 移送）はしない。それはキーを保存するユースケース側の仕事になった
// （usecase/upload のパッケージコメント参照）。ここで通してしまうと、
// ユースケースを直接呼ぶ経路を足したときに検査を飛ばせる形に戻る。
func (r *Resolver) toMediaInputs(inputs []*gqlmodel.MediaUploadInput) []model.MediaInput {
	var result []model.MediaInput
	for _, m := range inputs {
		if m == nil {
			continue
		}
		result = append(result, model.MediaInput{
			StorageKey: m.ObjectKey,
			// ContentType は利用者の申告ではなく、実際に置かれたものを使いたいが、
			// ここを変えると既存レコードとの整合が要る。申告と実物の食い違いは
			// 受け入れ（internal/upload）が弾くので、保存された時点で両者は
			// 同じ種別（画像なら画像）に収まっている。
			ContentType: m.ContentType,
			Width:       toNullableInt(m.Width),
			Height:      toNullableInt(m.Height),
		})
	}
	return result
}

// toVideoInput は GraphQL の動画入力をユースケース層の形へ変換する（受け入れはしない）。
func toVideoInput(in *gqlmodel.VideoUploadInput) *model.VideoInput {
	if in == nil {
		return nil
	}
	return &model.VideoInput{StorageKey: in.ObjectKey, ThumbnailKey: in.ThumbnailObjectKey}
}
