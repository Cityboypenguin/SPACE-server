package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	moderationusecase "github.com/Cityboypenguin/SPACE-server/usecase/moderation"
	videousecase "github.com/Cityboypenguin/SPACE-server/usecase/video"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/99designs/gqlgen/graphql"
	"github.com/99designs/gqlgen/graphql/handler"
	"github.com/99designs/gqlgen/graphql/handler/extension"
	"github.com/99designs/gqlgen/graphql/handler/transport"
	"github.com/99designs/gqlgen/graphql/playground"
	"github.com/Cityboypenguin/SPACE-server/db"
	"github.com/Cityboypenguin/SPACE-server/graph"
	azurerepo "github.com/Cityboypenguin/SPACE-server/infra/azure"
	infracache "github.com/Cityboypenguin/SPACE-server/infra/cache"
	infraffmpeg "github.com/Cityboypenguin/SPACE-server/infra/ffmpeg"
	miniorepo "github.com/Cityboypenguin/SPACE-server/infra/minio"
	inframoderator "github.com/Cityboypenguin/SPACE-server/infra/moderator"
	"github.com/Cityboypenguin/SPACE-server/infra/mysql"
	infraredis "github.com/Cityboypenguin/SPACE-server/infra/redis"
	infrasmtp "github.com/Cityboypenguin/SPACE-server/infra/smtp"
	"github.com/Cityboypenguin/SPACE-server/internal/accountpurge"
	"github.com/Cityboypenguin/SPACE-server/internal/activityarchive"
	"github.com/Cityboypenguin/SPACE-server/internal/apperr"
	"github.com/Cityboypenguin/SPACE-server/internal/async"
	"github.com/Cityboypenguin/SPACE-server/internal/auth"
	"github.com/Cityboypenguin/SPACE-server/internal/clientip"
	"github.com/Cityboypenguin/SPACE-server/internal/config"
	"github.com/Cityboypenguin/SPACE-server/internal/connlimit"
	"github.com/Cityboypenguin/SPACE-server/internal/courseimport"
	"github.com/Cityboypenguin/SPACE-server/internal/dailyjob"
	"github.com/Cityboypenguin/SPACE-server/internal/dataloader"
	"github.com/Cityboypenguin/SPACE-server/internal/di"
	"github.com/Cityboypenguin/SPACE-server/internal/logger"
	"github.com/Cityboypenguin/SPACE-server/internal/metrics"
	authmiddleware "github.com/Cityboypenguin/SPACE-server/internal/middleware"
	"github.com/Cityboypenguin/SPACE-server/internal/pubsub"
	"github.com/Cityboypenguin/SPACE-server/internal/sse"
	"github.com/Cityboypenguin/SPACE-server/internal/transport/ssehttp"
	"github.com/Cityboypenguin/SPACE-server/internal/upload"
	"github.com/Cityboypenguin/SPACE-server/model"
	"github.com/Cityboypenguin/SPACE-server/repository"
	addendumusecase "github.com/Cityboypenguin/SPACE-server/usecase/addendum"
	"github.com/Cityboypenguin/SPACE-server/usecase/administrator"
	analyticsusecase "github.com/Cityboypenguin/SPACE-server/usecase/analytics"
	announcementusecase "github.com/Cityboypenguin/SPACE-server/usecase/announcement"
	answerusecase "github.com/Cityboypenguin/SPACE-server/usecase/answer"
	blusecase "github.com/Cityboypenguin/SPACE-server/usecase/block"
	chatusecase "github.com/Cityboypenguin/SPACE-server/usecase/chat"
	"github.com/Cityboypenguin/SPACE-server/usecase/chatstamp"
	communityusecase "github.com/Cityboypenguin/SPACE-server/usecase/community"
	courseusecase "github.com/Cityboypenguin/SPACE-server/usecase/course"
	courseimageusecase "github.com/Cityboypenguin/SPACE-server/usecase/courseimage"
	favoriteusecase "github.com/Cityboypenguin/SPACE-server/usecase/favorite"
	fuusecase "github.com/Cityboypenguin/SPACE-server/usecase/favorite_user"
	inquiryusecase "github.com/Cityboypenguin/SPACE-server/usecase/inquiry"
	"github.com/Cityboypenguin/SPACE-server/usecase/loginguard"
	mediausecase "github.com/Cityboypenguin/SPACE-server/usecase/media"
	mediacatalogusecase "github.com/Cityboypenguin/SPACE-server/usecase/mediacatalog"
	messageusecase "github.com/Cityboypenguin/SPACE-server/usecase/message"
	ngwordusecase "github.com/Cityboypenguin/SPACE-server/usecase/ngword"
	notificationuc "github.com/Cityboypenguin/SPACE-server/usecase/notification"
	pollusecase "github.com/Cityboypenguin/SPACE-server/usecase/poll"
	postusecase "github.com/Cityboypenguin/SPACE-server/usecase/post"
	profileusecase "github.com/Cityboypenguin/SPACE-server/usecase/profile"
	reportusecase "github.com/Cityboypenguin/SPACE-server/usecase/report"
	reportedmediausecase "github.com/Cityboypenguin/SPACE-server/usecase/reportedmedia"
	roomusecase "github.com/Cityboypenguin/SPACE-server/usecase/room"
	sessionusecase "github.com/Cityboypenguin/SPACE-server/usecase/session"
	systemsettingsusecase "github.com/Cityboypenguin/SPACE-server/usecase/system_settings"
	termsusecase "github.com/Cityboypenguin/SPACE-server/usecase/terms"
	userusecase "github.com/Cityboypenguin/SPACE-server/usecase/user"
	usersettingsusecase "github.com/Cityboypenguin/SPACE-server/usecase/user_settings"
	coderws "github.com/coder/websocket"
	"github.com/labstack/echo/v4"
	"github.com/labstack/echo/v4/middleware"
	"github.com/vektah/gqlparser/v2/gqlerror"
)

// newInstanceID はこの台（このプロセス）を指す一意な文字列を作る。
//
// 用途は「Redis に置いた印を持っているのは誰か」を見分けること。ホスト名だけだと、
// 同じ台で入れ替えたときに前のプロセスの印を新しいプロセスが自分のものと
// 取り違える。起動ごとに変わる値を混ぜておく。
func newInstanceID() string {
	host, err := os.Hostname()
	if err != nil {
		host = "unknown"
	}
	return fmt.Sprintf("%s-%d-%d", host, os.Getpid(), time.Now().UnixNano())
}

// pubsubChannelPrefix は subscription の配信に使う Redis チャンネル名の接頭辞。
//
// 同じ Redis を別の環境（検証と本番）で共有してしまったときに、片方の
// メッセージがもう片方の購読者へ流れないようにするための区切り。
const pubsubChannelPrefix = "space:pubsub:"

// removedImagePurgeHourJST は外した画像の自動削除を走らせる時刻。利用の少ない時間帯にする。
const removedImagePurgeHourJST = 5

// videoPurgeHourJST は動画の実体を消す日次の処理を走らせる時刻。
const videoPurgeHourJST = 4

// 動画の署名付きURLを1人が出せる回数（1時間あたり）。圧縮のやり直しや失敗した
// アップロードのやり直しには足り、機械的な取りすぎは止まる数にしてある。
// 1日の本数の上限（system_settings）とは別物。
const (
	videoUploadURLLimit  = 20
	videoUploadURLWindow = time.Hour
	// imageUploadURLLimit は画像の署名付きURLの1人1時間の上限。投稿1件に画像4枚、
	// 動画のサムネイル、アバターの付け直しなどを重ねても普通の使い方では届かない値。
	imageUploadURLLimit  = 120
	imageUploadURLWindow = time.Hour
)

func main() {
	isProd := os.Getenv("APP_ENV") == "production"

	// 起動時に必須設定をまとめて検証し、欠落・危険な設定は即座に落とす。
	// 「その機能を最初に使ったとき」まで問題が潜伏するのを防ぐ。
	if err := config.Validate(isProd); err != nil {
		logger.Log.Fatal().Err(err).Msg("configuration validation failed")
	}

	database, err := mysql.New()
	if err != nil {
		logger.Log.Fatal().Err(err).Msg("failed to connect to database")
	}

	if err := db.RunMigrations(database); err != nil {
		logger.Log.Fatal().Err(err).Msg("failed to run migrations")
	}
	logger.Log.Info().Msg("database migrations applied")

	e := echo.New()

	// 本番は CloudFront（と Azure では nginx）を通って届く。中継を信頼する経路に入れ、
	// c.RealIP() が利用者の IP を返すようにする。X-Forwarded-For を偽っても騙せない。
	if isProd {
		e.IPExtractor = clientip.Extractor()
	}

	userRepository := mysql.NewMySQLUserRepository(database)
	administratorRepository := mysql.NewMySQLAdministratorRepository(database)
	postRepository := mysql.NewMySQLPostRepository(database)
	favoriteRepository := mysql.NewMySQLFavoriteRepository(database)
	profileRepository := mysql.NewMySQLProfileRepository(database)
	reportRepository, err := mysql.NewMySQLReportRepository(database)
	if err != nil {
		logger.Log.Fatal().Err(err).Msg("failed to initialize report encryption")
	}
	// 通報の写しに画像・動画が含まれるかの印を、印を持つ前の通報について埋める（一覧の絞り込み用）。
	// ベストエフォート。失敗しても起動は続け、次の起動でやり直す。
	if backfiller, ok := reportRepository.(interface {
		BackfillSnapshotMediaFlags(context.Context) (int, error)
	}); ok {
		if filled, err := backfiller.BackfillSnapshotMediaFlags(context.Background()); err != nil {
			logger.Log.Error().Err(err).Msg("failed to fill the media flags of existing reports; will retry on next startup")
		} else if filled > 0 {
			logger.Log.Info().Int("count", filled).Msg("filled the media flags of existing reports")
		}
	}
	favoriteuserRepository := mysql.NewMySQLFavoriteUserRepository(database)
	blockRepository := mysql.NewMySQLBlockRepository(database)
	inquiryRepository := mysql.NewMySQLInquiryRepository(database)
	systemSettingRepository := mysql.NewMySQLSystemSettingRepository(database)
	userSettingRepository := mysql.NewMySQLUserSettingRepository(database)
	txManager := mysql.NewMySQLTxManager(database)

	if err := bootstrapInitialAdmin(context.Background(), administratorRepository); err != nil {
		logger.Log.Fatal().Err(err).Msg("failed to bootstrap initial admin")
	}
	if isProd && os.Getenv("INIT_ADMIN_PASSWORD") != "" {
		logger.Log.Warn().Msg("INIT_ADMIN_PASSWORD is set in production; unset it after the initial admin has been created")
	}

	messageRepository, err := mysql.NewMySQLMessageRepository(database)
	if err != nil {
		logger.Log.Fatal().Err(err).Msg("failed to initialize message encryption")
	}
	// 既存平文メッセージの暗号化はベストエフォートのバックフィル。
	// 一時的な DB 不調で起動をクラッシュループさせないよう、失敗しても続行する
	// （暗号鍵の設定ミスは NewMySQLMessageRepository 側が Fatal で検出する）。
	if encryptedCount, err := messageRepository.EncryptPlaintextMessages(context.Background(), 500); err != nil {
		logger.Log.Error().Err(err).Msg("failed to encrypt existing message history; will retry on next startup")
	} else if encryptedCount > 0 {
		logger.Log.Info().Int("count", encryptedCount).Msg("encrypted existing message history")
	}
	mediaRepository := mysql.NewMySQLMediaRepository(database)
	roomRepository := mysql.NewMySQLRoomRepository(database)
	roomUserRepository := mysql.NewMySQLRoomUserRepository(database)
	communityRepository := mysql.NewMySQLCommunityRepository(database)
	courseRepository := mysql.NewMySQLCourseRepository(database)
	courseSyncRepository := mysql.NewMySQLCourseSyncRepository(database)
	instanceID := newInstanceID()

	// Redis はここで繋ぐ。subscription の配信（下の chatBus）が Redis に乗るので、
	// PubSub より先に用意する必要がある。
	redisClient, err := infraredis.New()
	if err != nil {
		logger.Log.Fatal().Err(err).Msg("failed to connect to redis")
	}

	// subscription の配信は Redis 経由にする。GraphQL の subscription は WebSocket
	// なので購読者は1台に貼り付くが、メッセージを送る利用者は別の台に当たりうる。
	// プロセス内の PubSub だけだと、送った台に繋がっている購読者にしか届かない
	// （しかもエラーにはならないので、1台で動かしている間は誰も気づけない）。
	chatBus := infraredis.NewBus(redisClient, graph.NewPubSubCodec(), pubsubChannelPrefix)
	ps := pubsub.Bus(chatBus)

	// 取り込みの排他と進捗も Redis に置く。自分の台のメモリだけを見ていると、
	// 管理者2人が別々の台に当たったときに同じ取り込みが2本走り、管理画面が
	// 始めた台と違う台へ繋がると進捗が見えない（どちらも片方の台では正常に見える）。
	courseImportTracker := courseimport.NewTracker(
		infraredis.NewCourseImportStore(redisClient, instanceID),
		func(status courseimport.Status) {
			ps.Publish(graph.CourseImportStatusTopic, status)
		},
	)
	timetableRepository := mysql.NewMySQLTimetableRepository(database)
	courseRoomReadRepository := mysql.NewMySQLCourseRoomReadRepository(database)
	questionRepository, err := mysql.NewMySQLQuestionRepository(database)
	if err != nil {
		logger.Log.Fatal().Err(err).Msg("failed to initialize question repository")
	}
	answerRepository, err := mysql.NewMySQLAnswerRepository(database)
	if err != nil {
		logger.Log.Fatal().Err(err).Msg("failed to initialize answer repository")
	}
	pollRepository := mysql.NewMySQLPollRepository(database)

	// ファイルの置き場は2つある。どちらも同じ実装で、見ているコンテナー（バケット）
	// と表示URLの作り方だけが違う。
	//
	//   storageRepository        公開。匿名読み取りを許してあり、素のURLで配る。
	//                            アバター、コミュニティアイコン、投稿・質問・回答の添付。
	//   messageStorageRepository 非公開。表示は期限付きの署名付きURL。DM の添付。
	//
	// DM を分けてあるのは、本文を暗号化して保存しているのに添付だけ URL を知る
	// 誰にでも見える状態を避けるため（internal/upload.MessageMedia 参照）。
	//
	// 受け入れの手順（staging の検査、ETag 条件付きの複製、最終キーの引き直し）は
	// どちらも共通で、internal/upload がそのまま両方に効く。
	var storageRepository repository.StorageRepository
	var messageStorageRepository repository.StorageRepository
	var privateStorageRepository repository.PrivateStorageRepository
	// videoStorageRepository は動画とサムネイルの置き場（匿名読み取りなし）。
	// videoStore は同じものを、期限付きの再生用URLを出す口として持つ。
	var videoStorageRepository repository.StorageRepository
	var videoStore videousecase.Store
	// videoFiles は同じものを、サーバーでの作り直し（読み込み・書き込み）の口として持つ。
	var videoFiles videousecase.ProcessStore
	if os.Getenv("STORAGE_PROVIDER") == "azure" {
		storage, storageErr := azurerepo.New(context.Background())
		err = storageErr
		if err != nil {
			logger.Log.Fatal().Err(err).Msg("failed to connect to azure blob storage")
		}
		storageRepository = storage
		privateStorageRepository = storage
		messageStorageRepository = storage.ForContainer(messageMediaContainer(), true)
		videos := storage.ForContainer(videoContainer(), true)
		videoStorageRepository, videoStore, videoFiles = videos, videos, videos
	} else {
		storage, storageErr := miniorepo.New()
		err = storageErr
		if err != nil {
			logger.Log.Fatal().Err(err).Msg("failed to connect to minio")
		}
		storageRepository = storage
		privateStorageRepository = storage
		messageStorageRepository = storage.ForBucket(messageMediaContainer(), true)
		videos := storage.ForBucket(videoContainer(), true)
		videoStorageRepository, videoStore, videoFiles = videos, videos, videos
	}
	activityArchiveRepository := mysql.NewMySQLActivityArchiveRepository(database)
	activityArchiver, err := activityarchive.New(activityArchiveRepository, privateStorageRepository, config.ActivityArchiveHMACKey(isProd))
	if err != nil {
		logger.Log.Fatal().Err(err).Msg("failed to initialize activity archive")
	}
	activityArchiveCtx, stopActivityArchive := context.WithCancel(context.Background())
	activityArchiveDone := make(chan struct{})

	listUsersUseCase := userusecase.NewListUsersUseCase(userRepository)
	updateUserUseCase := userusecase.NewUpdateUserUseCase(userRepository)
	getUserByIDUseCase := userusecase.NewGetUserByIDUseCase(userRepository)
	getUsersByIDsUseCase := userusecase.NewGetUsersByIDsUseCase(userRepository)
	searchUsersUseCase := userusecase.NewSearchUsersUseCase(userRepository)
	// 連絡先まで返す取得（本人・管理者向け）。表示系は上の3つを使う。
	getUserAccountByIDUseCase := userusecase.NewGetUserAccountByIDUseCase(userRepository)
	getUserAccountsByIDsUseCase := userusecase.NewGetUserAccountsByIDsUseCase(userRepository)
	searchUserAccountsUseCase := userusecase.NewSearchUserAccountsUseCase(userRepository)
	suggestUsersUseCase := userusecase.NewSuggestUsersUseCase(userRepository)
	loginGuard := loginguard.New(infraredis.NewRedisLoginAttemptRepository(redisClient))
	loginUserUseCase := userusecase.NewGuardedLoginUserUseCase(userusecase.NewLoginUserUseCase(userRepository), loginGuard)
	freezeUserUseCase := userusecase.NewFreezeUserUseCase(userRepository)
	unfreezeUserUseCase := userusecase.NewUnfreezeUserUseCase(userRepository)
	getProfileUseCase := profileusecase.NewGetProfileUseCase(profileRepository)
	updateProfileUseCase := profileusecase.NewUpdateProfileUseCase(profileRepository)
	updateMyProfileUseCase := profileusecase.NewUpdateMyProfileUseCase(userRepository, profileRepository, txManager)
	// アップロードの受け入れ（上限・種別の検査と、署名付きURLの及ばないキーへの移送）。
	// 1つ作って、オブジェクトキーを保存するユースケース全部へ配る。
	uploadAcceptor := upload.NewAcceptor(storageRepository, messageStorageRepository, videoStorageRepository)

	// 動画（受け入れ・再生・保存期間・実体の削除・集計）。再生の可否は投稿・メッセージを
	// 見てよいかに従う。メッセージの判定（chatAccessPolicy）は下で作るので、ここでは
	// 後から入る変数を参照する。
	var videoMessageAccess chatusecase.AccessPolicy
	videoRepository := mysql.NewMySQLVideoRepository(database)
	// サーバーでの作り直し（usecase/video/process.go）。保存した動画は作り直すまで再生できない。
	videoProcessor := newVideoProcessor(isProd, videoRepository, videoFiles)
	var enqueueVideo func(int64)
	if videoProcessor != nil {
		enqueueVideo = videoProcessor.Enqueue
	}
	// AI による判定（docs/content-moderation.md）。MODERATOR_URL が無ければ動かさない。
	// 第1段階は判定して記録するだけで、利用者の見え方は変えない。
	// 管理画面で動画・画像ごとに止める・動かす（初めは止まっている）。
	moderationScanner, moderationAdmin := newModeration(database, storageRepository, messageStorageRepository, videoStorageRepository)
	videoService := videousecase.NewService(videousecase.Deps{
		Videos:   videoRepository,
		Settings: mysql.NewMySQLSystemSettingRepository(database),
		Store:    videoStore,
		CanViewPost: func(ctx context.Context, postID int64) (bool, error) {
			// GetPostByID は削除済み・ブロック関係・退会手続き中の投稿者を除いて返す。
			p, err := postRepository.GetPostByID(ctx, postID)
			return p != nil, err
		},
		CanViewMessage: func(ctx context.Context, messageID int64) (bool, error) {
			m, err := messageRepository.GetMessageByID(ctx, messageID)
			if err != nil || m == nil || m.IsDeleted() || videoMessageAccess == nil {
				return false, err
			}
			if _, err := videoMessageAccess.EnsureReadAccess(ctx, m.RoomID); err != nil {
				// 見られない理由が何であれ「見られない」とだけ答え、エラーの文言は返さない。
				// EnsureReadAccess は非メンバーに型の無い "forbidden: not a member of this room"、
				// 消えたルームに "room not found: <id>" を返すため、コードで振り分けると
				// それが素通りし、「動画が見つかりません」との違いで動画の有無が分かってしまう。
				if apperr.CodeOf(err) == apperr.CodeInternal {
					logger.Log.Warn().Err(err).Int64("messageID", messageID).Msg("video playback: room read check failed")
				}
				return false, nil
			}
			return true, nil
		},
		UploadRate:   infraredis.NewVideoUploadLimiter(redisClient, videoUploadURLLimit, videoUploadURLWindow),
		BackstopDays: videoLifecycleBackstopDays(),
		Enqueue:      enqueueVideo,
	})

	// 退会（本人・管理者・猶予切れ）。添付の実体の後片付けは受け入れと同じ置き場で行う。
	accountPurgeCtx, stopAccountPurge := context.WithCancel(context.Background())
	accountPurgeDone := make(chan struct{})

	setAvatarUseCase := profileusecase.NewSetAvatarUseCase(uploadAcceptor, profileRepository, mediaRepository, txManager)
	deleteAvatarUseCase := profileusecase.NewDeleteAvatarUseCase(profileRepository)

	createAdministratorUseCase := administrator.NewCreateAdministratorUseCase(administratorRepository, txManager)
	countAdministratorsUseCase := administrator.NewCountAdministratorsUseCase(administratorRepository)
	getAdministratorByIDUseCase := administrator.NewGetAdministratorByIDUseCase(administratorRepository)
	listAdministratorsUseCase := administrator.NewListAdministratorsUseCase(administratorRepository)
	deleteAdministratorUseCase := administrator.NewDeleteAdministratorUseCase(administratorRepository, txManager)
	updateAdministratorUseCase := administrator.NewUpdateAdministratorUseCase(administratorRepository)
	searchAdministratorsUseCase := administrator.NewSearchAdministratorsUseCase(administratorRepository)
	loginAdministratorUseCase := administrator.NewGuardedLoginAdministratorUseCase(administrator.NewLoginAdministratorUseCase(administratorRepository), loginGuard)

	// createPostUseCase / updatePostUseCase は通知発行のため notificationPublisher に依存する。
	// publisher 構築後（下方）に生成する。
	deletePostUseCase := postusecase.NewDeletePostUseCase(postRepository)
	getPostByIDUseCase := postusecase.NewGetPostByIDUseCase(postRepository)
	getPostsByIDsUseCase := postusecase.NewGetPostsByIDsUseCase(postRepository)
	getRootPostUseCase := postusecase.NewGetRootPostUseCase(postRepository)
	getPostByIDIncludeDeletedUseCase := postusecase.NewGetPostByIDIncludeDeletedUseCase(postRepository)
	listPostsUseCase := postusecase.NewListPostsUseCase(postRepository)
	adminListPostsUseCase := postusecase.NewAdminListPostsUseCase(postRepository)
	searchPostsUseCase := postusecase.NewSearchPostsUseCase(postRepository)
	searchPostsByHashtagUseCase := postusecase.NewSearchPostsByHashtagUseCase(postRepository)
	popularHashtagsUseCase := postusecase.NewPopularHashtagsUseCase(postRepository)
	suggestHashtagsUseCase := postusecase.NewSuggestHashtagsUseCase(postRepository)
	getPostsByUserIDUseCase := postusecase.NewGetPostsByUserIDUseCase(postRepository)
	getRepliesByIDUseCase := postusecase.NewGetRepliesByIDUseCase(postRepository)
	getRepliesByPostIDsIncludeDeletedUseCase := postusecase.NewGetRepliesByPostIDsIncludeDeletedUseCase(postRepository)
	listTopLevelPostsUseCase := postusecase.NewListTopLevelPostsUseCase(postRepository)
	getFeedPostsUseCase := postusecase.NewGetFeedPostsUseCase(postRepository)
	countNewFeedPostsUseCase := postusecase.NewCountNewFeedPostsUseCase(postRepository)
	getRepliesByPostIDsUseCase := postusecase.NewGetRepliesByPostIDsUseCase(postRepository)
	getfavoritePostsByUserIDUseCase := postusecase.NewGetFavoritePostsByUserIDUseCase(postRepository)
	getFollowersTopLevelPostsByUserIDUseCase := postusecase.NewGetFollowersTopLevelPostsByUserIDUseCase(postRepository)

	// createFavoriteUseCase も notificationPublisher に依存するため publisher 構築後に生成する。
	deleteFavoriteUseCase := favoriteusecase.NewDeleteFavoriteUseCase(favoriteRepository)
	deleteFavoriteByUserIDAndPostIDUseCase := favoriteusecase.NewDeleteFavoriteByUserIDAndPostIDUseCase(favoriteRepository)
	getFavoriteByIDUseCase := favoriteusecase.NewGetFavoriteByIDUseCase(favoriteRepository)
	getFavoritesByPostIDUseCase := favoriteusecase.NewGetFavoritesByPostIDUseCase(favoriteRepository)
	getFavoritesByUserIDUseCase := favoriteusecase.NewGetFavoritesByUserIDUseCase(favoriteRepository)
	getFavoriteByUserIDAndPostIDUseCase := favoriteusecase.NewGetFavoriteByUserIDAndPostIDUseCase(favoriteRepository)
	getFavoritesByPostIDsUseCase := favoriteusecase.NewGetFavoritesByPostIDsUseCase(favoriteRepository)
	countFavoritesByPostIDsUseCase := favoriteusecase.NewCountFavoritesByPostIDsUseCase(favoriteRepository)
	listPostIDsFavoritedByUseCase := favoriteusecase.NewListPostIDsFavoritedByUseCase(favoriteRepository)

	revokedTokenRepository := infraredis.NewRedisRevokedTokenRepository(redisClient)
	passwordResetRepository := infraredis.NewRedisPasswordResetRepository(redisClient)
	// SSE(/events) の接続チケット。Redis に置くのは寿命(30秒)の管理を任せられるのと、
	// 将来インスタンスを増やしたときに「発行した台と接続先の台が違う」でも引き換えが
	// 通るようにするため（docs/realtime-scaling.md）。
	sseTicketRepository := infraredis.NewRedisSSETicketRepository(redisClient)
	mailer := infrasmtp.NewSMTPMailer()
	maintenanceRepository := infraredis.NewRedisMaintenanceRepository(redisClient)

	maintenanceFlag := &atomic.Bool{}
	if enabled, err := maintenanceRepository.IsMaintenanceModeEnabled(context.Background()); err != nil {
		logger.Log.Warn().Err(err).Msg("failed to load maintenance mode from redis; defaulting to false")
	} else {
		maintenanceFlag.Store(enabled)
	}

	emailOTPRepository := infraredis.NewRedisEmailOTPRepository(redisClient)
	sendEmailOTPUseCase := userusecase.NewSendEmailOTPUseCase(emailOTPRepository, userRepository, mailer)
	verifyEmailOTPUseCase := userusecase.NewVerifyEmailOTPUseCase(emailOTPRepository)
	createUserUseCase := userusecase.NewCreateUserUseCase(userRepository, profileRepository, emailOTPRepository, txManager)
	refreshUserTokenUseCase := userusecase.NewRefreshUserTokenUseCase(userRepository, revokedTokenRepository)
	refreshAdministratorTokenUseCase := administrator.NewRefreshAdministratorTokenUseCase(administratorRepository, revokedTokenRepository)
	logoutUserUseCase := userusecase.NewLogoutUserUseCase(revokedTokenRepository)
	logoutAdministratorUseCase := administrator.NewLogoutAdministratorUseCase(revokedTokenRepository)
	passwordResetMailRunner := async.NewRunner("password_reset_mail")
	requestPasswordResetUseCase := userusecase.NewRequestPasswordResetUseCase(userRepository, passwordResetRepository, mailer, passwordResetMailRunner)
	verifyPasswordResetOTPUseCase := userusecase.NewVerifyPasswordResetOTPUseCase(passwordResetRepository)
	resetPasswordUseCase := userusecase.NewResetPasswordUseCase(userRepository, passwordResetRepository, loginGuard)

	listMediaByPostIDUseCase := mediausecase.NewListMediaByPostIDUseCase(mediaRepository)
	listMediaByPostIDsUseCase := mediausecase.NewListMediaByPostIDsUseCase(mediaRepository)
	listMediaByMessageIDsUseCase := mediausecase.NewListMediaByMessageIDsUseCase(mediaRepository)
	listMediaByQuestionIDsUseCase := mediausecase.NewListMediaByQuestionIDsUseCase(mediaRepository)
	listMediaByAnswerIDsUseCase := mediausecase.NewListMediaByAnswerIDsUseCase(mediaRepository)

	getMessageByIDUseCase := messageusecase.NewGetMessageByIDUseCase(messageRepository)
	getMessagesByIDsUseCase := messageusecase.NewGetMessagesByIDsUseCase(messageRepository)
	// messageRepository は MessageReader / MessageWriter / MessageReadModel /
	// MessageMentionStore / MessageUnreadCounter の合成実装。各ユースケースには必要な
	// 口だけを渡す。特に書き込みの口 (MessageWriter) を渡す先は下の
	// chatusecase.NewMessageWriters ただ1箇所に絞ること（理由は
	// repository.MessageWriter / usecase/chat/writers.go のコメント参照）。
	listMessagesAroundUseCase := messageusecase.NewListMessagesAroundUseCase(messageRepository, messageRepository)
	reportMediaDimensionsUseCase := mediausecase.NewReportDimensionsUseCase(mediaRepository)
	listImagesMissingDimensionsUseCase := mediausecase.NewListImagesMissingDimensionsUseCase(mediaRepository)
	listMessagesUseCase := messageusecase.NewListMessagesUseCase(messageRepository)
	// メッセージの保存処理（送信・編集・削除）は usecase/chat/internal/messagestore に
	// あり、ここから直接は組み立てられない。認可を通さず保存を叩ける口を作らないための
	// 構造なので、束ごと受け取ってチャットサービスへ渡す（usecase/chat/writers.go 参照）。
	chatMessageWriters := chatusecase.NewMessageWriters(uploadAcceptor, messageRepository, messageRepository, messageRepository, mediaRepository, txManager, videoService)
	resolveMessageMentionsUseCase := messageusecase.NewResolveMentionsUseCase(userRepository, roomRepository, roomUserRepository, blockRepository)
	listMessageMentionsUseCase := messageusecase.NewListMentionsByMessageIDsUseCase(messageRepository)
	getLastMessagesByRoomIDsUseCase := messageusecase.NewGetLastMessagesByRoomIDsUseCase(messageRepository)
	getRoomUseCase := roomusecase.NewGetRoomUseCase(roomRepository)
	getUserIDsByRoomIDUseCase := roomusecase.NewGetUserIDsByRoomIDUseCase(roomUserRepository)
	isRoomMemberUseCase := roomusecase.NewIsRoomMemberUseCase(roomUserRepository)
	listUsersByRoomIDsUseCase := roomusecase.NewListUsersByRoomIDsUseCase(roomUserRepository)
	searchRoomUsersUseCase := roomusecase.NewSearchRoomUsersUseCase(roomUserRepository)
	countUsersByRoomIDsUseCase := roomusecase.NewCountUsersByRoomIDsUseCase(roomUserRepository)
	listJoinedRoomIDsUseCase := roomusecase.NewListJoinedRoomIDsUseCase(roomUserRepository)
	listMyDMRoomsUseCase := roomusecase.NewListMyDMRoomsUseCase(roomUserRepository)
	getOrCreateDMRoomUseCase := roomusecase.NewGetOrCreateDMRoomUseCase(roomUserRepository, userRepository)
	leaveCommunityUseCase := roomusecase.NewLeaveCommunityUseCase(roomRepository, roomUserRepository, txManager)
	deleteOrphanedDMUseCase := roomusecase.NewDeleteOrphanedDMUseCase(roomRepository, roomUserRepository, txManager)
	getRoomUserRoleUseCase := roomusecase.NewGetRoomUserRoleUseCase(roomUserRepository)
	setRoomUserRoleUseCase := roomusecase.NewSetRoomUserRoleUseCase(roomUserRepository)
	listRoomMembersWithRolesUseCase := roomusecase.NewListRoomMembersWithRolesUseCase(roomUserRepository)
	listRoomMembersWithRolesPageUseCase := roomusecase.NewListRoomMembersWithRolesPageUseCase(roomUserRepository)
	// 既読位置はメッセージIDで持つので、既読を打つ側は「ルームの最新メッセージID」を
	// 引ける messageRepository も要る。
	markRoomAsReadUseCase := roomusecase.NewMarkRoomAsReadUseCase(roomUserRepository, messageRepository)
	getRoomReadStatusUseCase := roomusecase.NewGetRoomReadStatusUseCase(roomUserRepository, messageRepository)
	markCourseRoomAsReadUseCase := roomusecase.NewMarkCourseRoomAsReadUseCase(courseRoomReadRepository, messageRepository)
	// 授業ルームの学期・履修判定。チャットサービスが送信・編集・削除で使う。
	checkRoomWritableUseCase := courseusecase.NewCheckRoomWritableUseCase(courseRepository, systemSettingRepository, timetableRepository)
	getCourseRoomReadStatusUseCase := roomusecase.NewGetCourseRoomReadStatusUseCase(courseRoomReadRepository, messageRepository, courseRepository, timetableRepository)
	getRoomReadStatusBatchUseCase := roomusecase.NewGetRoomReadStatusBatchUseCase(roomUserRepository, messageRepository)
	// 授業ルームの更新通知の宛先（履修者）。未読数は数えず、IDだけを引く軽い経路
	// （usecase/room/get_course_registrant_ids.go のコメント参照）。
	getCourseRegistrantIDsUseCase := roomusecase.NewGetCourseRegistrantIDsUseCase(timetableRepository)
	countUnreadByRoomTypeUseCase := roomusecase.NewCountUnreadByRoomTypeUseCase(messageRepository)

	// 質問・回答・投票の配信先。保存したユースケース自身がここへ出すので、
	// リゾルバを通らない経路でも購読中の画面が動く。
	classroomEvents := graph.NewClassroomEventPublisher(ps)

	// リポジトリからユースケースを組み立てる配線は internal/di に集約。

	reportNotificationAsyncRunner := async.NewRunner("report_notification")
	reportNotificationRecipientRepository := mysql.NewMySQLReportNotificationRecipientRepository(database)
	reportCreatedNotifier := reportusecase.NewEmailReportCreatedNotifier(reportNotificationRecipientRepository, mailer, reportNotificationAsyncRunner)
	createReportUseCase := reportusecase.NewCreateReportUsecase(reportRepository, systemSettingRepository, reportCreatedNotifier)
	manageReportUseCase := reportusecase.NewManageReportUsecase(reportRepository)
	manageSystemSettingUseCase := systemsettingsusecase.NewManageSystemSettingUsecase(systemSettingRepository)
	manageUserSettingUseCase := usersettingsusecase.NewManageUserSettingUsecase(userSettingRepository)

	cachedAnalyticsRepo := infracache.NewCachedAnalyticsRepository(
		mysql.NewMySQLAnalyticsRepository(database),
		5*time.Minute,
		2*time.Minute,
	)
	analyticsRepository := cachedAnalyticsRepo
	getAnalyticsUseCase := analyticsusecase.NewGetAnalyticsUseCase(analyticsRepository)
	getCommunityAnalyticsUseCase := analyticsusecase.NewGetCommunityAnalyticsUseCase(analyticsRepository)
	getTimeSeriesUseCase := analyticsusecase.NewGetTimeSeriesUseCase(analyticsRepository)

	sessionRepository := mysql.NewMySQLSessionRepository(database)
	recordSessionUseCase := sessionusecase.NewRecordSessionUseCase(sessionRepository)

	createBlockUseCase := blusecase.NewCreateBlockUseCase(blockRepository, favoriteuserRepository, txManager)
	deleteBlockUseCase := blusecase.NewDeleteBlockerUseCase(blockRepository)
	listBlockersUseCase := blusecase.NewListBlockersUseCase(blockRepository)
	searchBlockersUseCase := blusecase.NewSearchBlockersUseCase(blockRepository)
	getBlockersByUserIDUseCase := blusecase.NewGetBlockersByUserIDUseCase(blockRepository)
	checkBlockRelationUseCase := blusecase.NewCheckBlockRelationUseCase(blockRepository)
	getBlockRelatedUserIDsUseCase := blusecase.NewGetBlockRelatedUserIDsUseCase(blockRepository)

	createFavoriteUserUseCase := fuusecase.NewCreateFavoriteUserUseCase(favoriteuserRepository, blockRepository)
	deleteFavoriteUserUseCase := fuusecase.NewDeleteFavoriteUserUseCase(favoriteuserRepository)
	listFavoriteUsersUseCase := fuusecase.NewListFavoriteUsersUseCase(favoriteuserRepository)
	listFollowersUseCase := fuusecase.NewListFollowersUseCase(favoriteuserRepository)
	searchFavoriteUsersUseCase := fuusecase.NewSearchFavoriteUsersUseCase(favoriteuserRepository)
	getFavoriteUsersByUserIDUseCase := fuusecase.NewGetFavoriteUsersByUserIDUseCase(favoriteuserRepository)
	createInquiryUseCase := inquiryusecase.NewCreateInquiryUsecase(inquiryRepository)
	manageInquiryUseCase := inquiryusecase.NewManageInquiryUsecase(inquiryRepository)

	notificationRepository := mysql.NewMySQLNotificationRepository(database)
	// SSE も台またぎにする。接続はどこか1台に貼り付くが、通知を作る操作は
	// 別の台に当たりうるので、プロセス内の配信だけだと通知を作った台に
	// 繋がっていない利用者にはベルが光らない。
	//
	// 採番と履歴も Redis に置く。同じ利用者のタブが別々の台に繋がったときに
	// それぞれが1から数えると、同じIDの別イベントができて、Last-Event-ID からの
	// リプレイが狂う。
	//
	// Broker と Fanout は互いを必要とするので、Broker を先に作って
	// 配信口を後から挿す。
	sseBroker := sse.NewBrokerWithStore(infraredis.NewSSEStore(redisClient), nil)
	sseFanout := infraredis.NewSSEFanout(redisClient, pubsubChannelPrefix, sseBroker.DeliverLocal)
	sseBroker.SetFanout(sseFanout)
	notificationPublisher := notificationuc.NewNotificationPublisher(notificationRepository, sseBroker)
	accountDeletionDeps := userusecase.AccountDeletionDeps{
		Users:     userRepository,
		Posts:     postRepository,
		Rooms:     roomRepository,
		RoomUsers: roomUserRepository,
		// 唯一のオーナーが退会したとき、オーナーを引き継いだ人へ知らせる。
		Communities:   communityRepository,
		Notifier:      notificationPublisher,
		Media:         mediaRepository,
		ReportedMedia: reportedmediausecase.New(reportRepository, storageRepository, messageStorageRepository),
		// 通報中のメッセージの動画は、通報への対応が終わるまで残す。
		ReportedVideos: videoService,
		Objects:        uploadAcceptor,
		TxManager:      txManager,
	}
	deleteUserUseCase := userusecase.NewDeleteUserUseCase(accountDeletionDeps)
	deleteMyAccountUseCase := userusecase.NewDeleteMyAccountUseCase(accountDeletionDeps)
	removedImagePurgeDone := make(chan struct{})
	videoPurgeDone := make(chan struct{})
	accountPurger := accountpurge.New(userusecase.NewPurgeExpiredAccountsUseCase(accountDeletionDeps))

	// 通知発行を伴うユースケースは publisher を注入して生成する。
	createPostUseCase := postusecase.NewCreatePostUseCase(uploadAcceptor, postRepository, mediaRepository, userRepository, blockRepository, txManager, notificationPublisher, videoService)
	updatePostUseCase := postusecase.NewUpdatePostUseCase(uploadAcceptor, postRepository, mediaRepository, userRepository, blockRepository, txManager, notificationPublisher, videoService)
	listPostMentionsUseCase := postusecase.NewListMentionsByPostIDsUseCase(postRepository)

	// DataLoader からしか使わないバッチ取得の口。リゾルバは dataloader.For(ctx) 経由で
	// 触るので Resolver には持たせない（単体取得と二重に持つと、片方だけ使う
	// リゾルバが残って N+1 が戻る）。
	getRoomsByIDsUseCase := roomusecase.NewGetRoomsByIDsUseCase(roomRepository)
	getAnswersByIDsUseCase := answerusecase.NewGetAnswersByIDsUseCase(answerRepository)
	listAnswerPagesByQuestionIDsUseCase := answerusecase.NewListAnswerPagesByQuestionIDsUseCase(answerRepository)
	countAnswersByQuestionIDsUseCase := answerusecase.NewCountAnswersByQuestionIDsUseCase(answerRepository)
	listPollOptionResultsByPollIDsUseCase := pollusecase.NewListPollOptionResultsByPollIDsUseCase(pollRepository)
	countPollVotersByPollIDsUseCase := pollusecase.NewCountPollVotersByPollIDsUseCase(pollRepository)
	createFavoriteUseCase := favoriteusecase.NewCreateFavoriteUseCase(favoriteRepository, postRepository, notificationPublisher)

	termsRepository := mysql.NewMySQLTermsRepository(database)
	createTermsUseCase := termsusecase.NewCreateTermsUseCase(uploadAcceptor, termsRepository)
	getCurrentTermsUseCase := termsusecase.NewGetCurrentTermsUseCase(termsRepository)
	consentToTermsUseCase := termsusecase.NewConsentToTermsUseCase(termsRepository, userRepository)
	checkConsentUseCase := termsusecase.NewCheckConsentUseCase(termsRepository)
	listTermsUseCase := termsusecase.NewListTermsUseCase(termsRepository)
	listConsentsUseCase := termsusecase.NewListConsentsUseCase(termsRepository)
	// 規約の配信は台をまたいで1回だけにする。タイマーは各台のメモリにあるので、
	// 門番が無いと台数ぶん重複して飛ぶ。起動時の取りこぼし拾いもこの印が要る。
	termsBroadcastScheduler := termsusecase.NewBroadcastScheduler(
		termsRepository,
		sseBroker,
		infraredis.NewTermsBroadcastClaim(redisClient, pubsubChannelPrefix),
	)

	// リクエストの応答を待たせずに走らせる処理（チャット配信・お知らせ通知・活動記録）の
	// 実行口。流儀は internal/async.Runner の1つだけに揃えてあり、component 名だけが違う。
	// ここでまとめて作るのは、停止時に「全部待つ」を1箇所（asyncRunners）で書くため。
	chatEventAsyncRunner := chatusecase.NewAsyncRunner()
	announcementAsyncRunner := async.NewRunner("announcement")
	userActivityAsyncRunner := async.NewRunner("user_activity")
	asyncRunners := []*async.Runner{chatEventAsyncRunner, announcementAsyncRunner, userActivityAsyncRunner, reportNotificationAsyncRunner, passwordResetMailRunner}

	// 認証済みリクエストの活動記録。毎リクエスト DB へ書かないよう、ユーザーごとに
	// 間引いてから Runner へ渡す（internal/middleware/user_activity.go 参照）。
	userActivityRecorder := authmiddleware.NewUserActivityRecorder(userRepository, userActivityAsyncRunner)

	announcementRepository := mysql.NewMySQLAnnouncementRepository(database)
	createAnnouncementUseCase := announcementusecase.NewCreateAnnouncementUseCase(announcementRepository, notificationPublisher, announcementAsyncRunner)
	listAnnouncementsUseCase := announcementusecase.NewListAnnouncementsUseCase(announcementRepository)
	getAnnouncementUseCase := announcementusecase.NewGetAnnouncementUseCase(announcementRepository)
	deleteAnnouncementUseCase := announcementusecase.NewDeleteAnnouncementUseCase(announcementRepository)
	updateAnnouncementUseCase := announcementusecase.NewUpdateAnnouncementUseCase(announcementRepository)
	listNotificationsUseCase := notificationuc.NewListNotificationsUseCase(notificationRepository)
	listNotificationGroupsUseCase := notificationuc.NewListNotificationGroupsUseCase(notificationRepository)
	listNotificationsByActorUseCase := notificationuc.NewListNotificationsByActorUseCase(notificationRepository)
	getNotificationUseCase := notificationuc.NewGetNotificationUseCase(notificationRepository)
	markAsReadUseCase := notificationuc.NewMarkAsReadUseCase(notificationRepository)
	markAllAsReadUseCase := notificationuc.NewMarkAllAsReadUseCase(notificationRepository)
	markAllAsReadByActorUseCase := notificationuc.NewMarkAllAsReadByActorUseCase(notificationRepository)
	countUnreadUseCase := notificationuc.NewCountUnreadUseCase(notificationRepository)
	deleteNotificationsUseCase := notificationuc.NewDeleteNotificationsUseCase(notificationRepository)
	deleteReadNotificationsUseCase := notificationuc.NewDeleteReadNotificationsUseCase(notificationRepository)
	deleteReadNotificationsByActorUseCase := notificationuc.NewDeleteReadNotificationsByActorUseCase(notificationRepository)
	issueStreamTicketUseCase := notificationuc.NewIssueStreamTicketUseCase(sseTicketRepository)

	// チャットの配線は publisher → 権限判定 → 各サービス → resolver の一方向。
	// 以前は配信アダプタが *Resolver をまるごと持っていたため「resolver を作ってから
	// サービスを差し込む」相互参照になっていた。アダプタが必要な依存だけを受け取る形に
	// したので、resolver を組み立てる前に全部そろう。
	//
	// 配信のうち順序も応答時間も要らないぶん（room_changed の SSE と各種通知）だけを
	// リクエストの外へ出す。購読中の画面へ流す PubSub は順序が崩れるとチャット本体の
	// 並びが壊れるので、アダプタの中で同期のまま残してある（どちらがどちらかは
	// graph/chat_events.go と usecase/chat/async_events.go のコメント参照）。
	chatEventPublisher := graph.NewChatEventPublisher(graph.ChatEventPublisherDeps{
		PubSub:                         ps,
		SSEBroker:                      sseBroker,
		NotificationPublisher:          notificationPublisher,
		CourseRegistrantIDs:            getCourseRegistrantIDsUseCase,
		Async:                          chatEventAsyncRunner,
		GetMessage:                     getMessageByIDUseCase,
		MarkNotificationsAsReadByActor: markAllAsReadByActorUseCase,
	})

	// 権限判定は1つだけ作り、送信・一覧・既読の各サービスで共有する
	// （判定の実体を複数持たせないため。usecase/chat のパッケージコメント参照）。
	chatAccessPolicy := chatusecase.NewAccessPolicy(chatusecase.AccessPolicyDeps{
		GetRoom:            getRoomUseCase,
		GetRoomMemberIDs:   getUserIDsByRoomIDUseCase,
		IsRoomMember:       isRoomMemberUseCase,
		CheckRoomWritable:  checkRoomWritableUseCase,
		SystemSettingRepo:  systemSettingRepository,
		CheckBlockRelation: checkBlockRelationUseCase,
		GetUser:            getUserByIDUseCase,
	})
	videoMessageAccess = chatAccessPolicy
	// NGワード。授業内チャットのメッセージ・質問・回答を、投稿の前に検査する。
	ngWordRepository := mysql.NewMySQLNGWordRepository(database)
	ngWordGuard := ngwordusecase.NewGuard(ngWordRepository)
	ngWordAdmin := ngwordusecase.NewAdminService(ngWordRepository, ngWordGuard)
	stampService := &chatstamp.Service{Repo: &mysql.ChatStampRepository{DB: database}, Uploads: uploadAcceptor, Tx: txManager}
	communityInvitations := &communityusecase.InvitationService{
		Store: &mysql.CommunityInvitationRepository{DB: database},
		Rooms: roomRepository, Members: roomUserRepository, Communities: communityRepository,
		Users: userRepository, Blocks: blockRepository, Tx: txManager, Notifications: notificationPublisher,
		Stamps: stampService.Repo, Messages: chatMessageWriters, Events: chatEventPublisher,
		Delivery: sseBroker,
	}
	chatCommandService := chatusecase.NewMessageCommandService(chatusecase.MessageCommandDeps{
		Stamps:           stampService,
		NGWords:          ngWordGuard,
		Access:           chatAccessPolicy,
		GetRoom:          getRoomUseCase,
		GetRoomUserRole:  getRoomUserRoleUseCase,
		GetMessage:       getMessageByIDUseCase,
		Writers:          chatMessageWriters,
		ResolveMentions:  resolveMessageMentionsUseCase,
		ListMentions:     listMessageMentionsUseCase,
		ListMessageMedia: listMediaByMessageIDsUseCase,
		Threads:          &mysql.MySQLChatThreadRepository{DB: database},
		Events:           chatEventPublisher,
	})
	messageReactionRepository := mysql.NewMySQLMessageReactionRepository(database)
	chatReactionService := chatusecase.NewMessageReactionService(chatusecase.MessageReactionDeps{
		Stamps:     stampService,
		Access:     chatAccessPolicy,
		GetRoom:    getRoomUseCase,
		GetMessage: getMessageByIDUseCase,
		Reactions:  messageReactionRepository,
		Events:     chatEventPublisher,
	})
	listMessageReactionsUseCase := messageusecase.NewListMessageReactionsByMessageIDsUseCase(messageReactionRepository)
	// 授業内チャットの画像の一元管理。
	courseChatImageRepository := mysql.NewMySQLCourseChatImageRepository(database)
	courseImageService := courseimageusecase.NewService(courseimageusecase.Deps{
		Images:         courseChatImageRepository,
		Reports:        reportRepository,
		Public:         storageRepository,
		MessageStore:   messageStorageRepository,
		Messages:       messageRepository,
		Questions:      questionRepository,
		Answers:        answerRepository,
		GetRoom:        getRoomUseCase,
		ChatEvents:     chatEventPublisher,
		QuestionEvents: classroomEvents,
		AnswerEvents:   classroomEvents,
	})
	// 質問・回答への追記。
	addendumRepository, err := mysql.NewMySQLAddendumRepository(database)
	if err != nil {
		logger.Log.Fatal().Err(err).Msg("failed to initialize addendum repository")
	}
	addendumService := addendumusecase.NewService(addendumusecase.Deps{
		Questions:       questionRepository,
		Answers:         answerRepository,
		Addenda:         addendumRepository,
		RequireWritable: courseusecase.NewRequireWritableCourseRoomUseCase(courseRepository, systemSettingRepository, timetableRepository),
		NGWords:         ngWordGuard,
		QuestionEvents:  classroomEvents,
		AnswerEvents:    classroomEvents,
		Notifier:        graph.NewAddendumNotifier(notificationPublisher, getRoomUseCase),
	})
	chatQueryService := chatusecase.NewMessageQueryService(chatusecase.MessageQueryDeps{
		Access:             chatAccessPolicy,
		ListMessages:       listMessagesUseCase,
		ListMessagesAround: listMessagesAroundUseCase,
	})
	chatReadService := chatusecase.NewReadReceiptService(chatusecase.ReadReceiptDeps{
		Access:                  chatAccessPolicy,
		GetRoom:                 getRoomUseCase,
		GetRoomMemberIDs:        getUserIDsByRoomIDUseCase,
		MarkRoomAsRead:          markRoomAsReadUseCase,
		MarkCourseRoomAsRead:    markCourseRoomAsReadUseCase,
		GetRoomReadStatus:       getRoomReadStatusUseCase,
		GetCourseRoomReadStatus: getCourseRoomReadStatusUseCase,
		Events:                  chatEventPublisher,
	})

	threadService := &chatusecase.ThreadService{
		Access: chatAccessPolicy, Messages: messageRepository, Rooms: roomRepository, Threads: &mysql.MySQLChatThreadRepository{DB: database},
		Tx: txManager, Writers: chatMessageWriters, Role: getRoomUserRoleUseCase,
		Events: chatEventPublisher, NGWords: ngWordGuard,
	}
	resolver := &graph.Resolver{
		StampService:             stampService,
		CommunityInvitations:     communityInvitations,
		StorageRepository:        storageRepository,
		MessageStorageRepository: messageStorageRepository,
		VideoStorageRepository:   videoStorageRepository,
		Moderation:               moderationAdmin,
		VideoService:             videoService,
		ImageUploadRate:          infraredis.NewImageUploadLimiter(redisClient, imageUploadURLLimit, imageUploadURLWindow),
		MaintenanceRepository:    maintenanceRepository,
		MaintenanceFlag:          maintenanceFlag,

		UserUseCases: graph.UserUseCases{
			CreateUserUseCase:             createUserUseCase,
			SendEmailOTPUseCase:           sendEmailOTPUseCase,
			VerifyEmailOTPUseCase:         verifyEmailOTPUseCase,
			ListUsersUseCase:              listUsersUseCase,
			DeleteUserUseCase:             deleteUserUseCase,
			DeleteMyAccountUseCase:        deleteMyAccountUseCase,
			UpdateUserUseCase:             updateUserUseCase,
			GetUserByIDUseCase:            getUserByIDUseCase,
			GetUsersByIDsUseCase:          getUsersByIDsUseCase,
			SearchUsersUseCase:            searchUsersUseCase,
			GetUserAccountByIDUseCase:     getUserAccountByIDUseCase,
			GetUserAccountsByIDsUseCase:   getUserAccountsByIDsUseCase,
			SearchUserAccountsUseCase:     searchUserAccountsUseCase,
			SuggestUsersUseCase:           suggestUsersUseCase,
			LoginUserUseCase:              loginUserUseCase,
			RefreshUserTokenUseCase:       refreshUserTokenUseCase,
			LogoutUserUseCase:             logoutUserUseCase,
			FreezeUserUseCase:             freezeUserUseCase,
			UnfreezeUserUseCase:           unfreezeUserUseCase,
			RequestPasswordResetUseCase:   requestPasswordResetUseCase,
			VerifyPasswordResetOTPUseCase: verifyPasswordResetOTPUseCase,
			ResetPasswordUseCase:          resetPasswordUseCase,
		},
		SetAvatarUseCase:    setAvatarUseCase,
		DeleteAvatarUseCase: deleteAvatarUseCase,

		GetProfileUseCase:      getProfileUseCase,
		UpdateProfileUseCase:   updateProfileUseCase,
		UpdateMyProfileUseCase: updateMyProfileUseCase,

		GetAdministratorByIDUseCase:      getAdministratorByIDUseCase,
		CreateAdministratorUseCase:       createAdministratorUseCase,
		CountAdministratorsUseCase:       countAdministratorsUseCase,
		ListAdministratorsUseCase:        listAdministratorsUseCase,
		DeleteAdministratorUseCase:       deleteAdministratorUseCase,
		UpdateAdministratorUseCase:       updateAdministratorUseCase,
		SearchAdministratorsUseCase:      searchAdministratorsUseCase,
		LoginAdministratorUseCase:        loginAdministratorUseCase,
		RefreshAdministratorTokenUseCase: refreshAdministratorTokenUseCase,
		LogoutAdministratorUseCase:       logoutAdministratorUseCase,

		PostUseCases: graph.PostUseCases{
			GetPostByIDUseCase:                       getPostByIDUseCase,
			GetPostsByIDsUseCase:                     getPostsByIDsUseCase,
			GetRootPostUseCase:                       getRootPostUseCase,
			GetPostByIDIncludeDeletedUseCase:         getPostByIDIncludeDeletedUseCase,
			CreatePostUseCase:                        createPostUseCase,
			ListPostsUseCase:                         listPostsUseCase,
			AdminListPostsUseCase:                    adminListPostsUseCase,
			DeletePostUseCase:                        deletePostUseCase,
			UpdatePostUseCase:                        updatePostUseCase,
			SearchPostsUseCase:                       searchPostsUseCase,
			SearchPostsByHashtagUseCase:              searchPostsByHashtagUseCase,
			PopularHashtagsUseCase:                   popularHashtagsUseCase,
			SuggestHashtagsUseCase:                   suggestHashtagsUseCase,
			ListTopLevelPostsUseCase:                 listTopLevelPostsUseCase,
			GetFeedPostsUseCase:                      getFeedPostsUseCase,
			CountNewFeedPostsUseCase:                 countNewFeedPostsUseCase,
			GetRepliesByIDUseCase:                    getRepliesByIDUseCase,
			GetRepliesByPostIDsIncludeDeletedUseCase: getRepliesByPostIDsIncludeDeletedUseCase,
			GetPostsByUserIDUseCase:                  getPostsByUserIDUseCase,
			GetFavoritePostsByUserIDUseCase:          getfavoritePostsByUserIDUseCase,
			GetFollowersTopLevelPostsByUserIDUseCase: getFollowersTopLevelPostsByUserIDUseCase,
		},

		GetFavoriteByIDUseCase:                 getFavoriteByIDUseCase,
		CreateFavoriteUseCase:                  createFavoriteUseCase,
		DeleteFavoriteUseCase:                  deleteFavoriteUseCase,
		DeleteFavoriteByUserIDAndPostIDUseCase: deleteFavoriteByUserIDAndPostIDUseCase,
		GetFavoriteByUserIDAndPostIDUseCase:    getFavoriteByUserIDAndPostIDUseCase,
		GetFavoritesByPostIDUseCase:            getFavoritesByPostIDUseCase,
		GetFavoritesByUserIDUseCase:            getFavoritesByUserIDUseCase,

		ListMediaByPostIDUseCase:           listMediaByPostIDUseCase,
		ReportMediaDimensionsUseCase:       reportMediaDimensionsUseCase,
		ListImagesMissingDimensionsUseCase: listImagesMissingDimensionsUseCase,

		MessageRoomUseCases: graph.MessageRoomUseCases{
			GetMessageByIDUseCase:               getMessageByIDUseCase,
			GetLastMessagesByRoomIDsUseCase:     getLastMessagesByRoomIDsUseCase,
			GetRoomUseCase:                      getRoomUseCase,
			GetUserIDsByRoomIDUseCase:           getUserIDsByRoomIDUseCase,
			ListUsersByRoomIDsUseCase:           listUsersByRoomIDsUseCase,
			SearchRoomUsersUseCase:              searchRoomUsersUseCase,
			CountUsersByRoomIDsUseCase:          countUsersByRoomIDsUseCase,
			ListJoinedRoomIDsUseCase:            listJoinedRoomIDsUseCase,
			ListMyDMRoomsUseCase:                listMyDMRoomsUseCase,
			GetOrCreateDMRoomUseCase:            getOrCreateDMRoomUseCase,
			LeaveCommunityUseCase:               leaveCommunityUseCase,
			DeleteOrphanedDMUseCase:             deleteOrphanedDMUseCase,
			JoinRoomUseCase:                     communityInvitations,
			GetRoomUserRoleUseCase:              getRoomUserRoleUseCase,
			SetRoomUserRoleUseCase:              setRoomUserRoleUseCase,
			ListRoomMembersWithRolesUseCase:     listRoomMembersWithRolesUseCase,
			ListRoomMembersWithRolesPageUseCase: listRoomMembersWithRolesPageUseCase,
			GetRoomReadStatusBatchUseCase:       getRoomReadStatusBatchUseCase,
			CountUnreadByRoomTypeUseCase:        countUnreadByRoomTypeUseCase,
		},

		CommunityUseCases: di.NewCommunityUseCases(uploadAcceptor, communityRepository, roomUserRepository, txManager),
		CourseUseCases:    di.NewCourseUseCases(courseRepository, timetableRepository, systemSettingRepository, userSettingRepository, roomRepository, blockRepository, messageRepository, courseSyncRepository, txManager, notificationPublisher),
		QuestionUseCases:  di.NewQuestionUseCases(uploadAcceptor, classroomEvents, questionRepository, answerRepository, mediaRepository, txManager, courseRepository, systemSettingRepository, timetableRepository, ngWordGuard),
		PollUseCases:      di.NewPollUseCases(classroomEvents, pollRepository, courseRepository, systemSettingRepository, timetableRepository, ngWordGuard),

		CreateReportUsecase: *createReportUseCase,
		CreateContentReportUsecase: reportusecase.NewCreateContentReportUsecase(reportusecase.CreateContentReportDeps{
			Reports:   createReportUseCase,
			Access:    chatAccessPolicy,
			Messages:  messageRepository,
			Questions: questionRepository,
			Answers:   answerRepository,
			Polls:     pollRepository,
			Addenda:   addendumRepository,
			Media:     mediaRepository,
			Users:     getUserByIDUseCase,
			Videos:    videoService,
		}),
		ManageReportUsecase:                *manageReportUseCase,
		CourseImages:                       courseImageService,
		MediaCatalog:                       mediacatalogusecase.NewService(mysql.NewMySQLMediaCatalogRepository(database)),
		Addenda:                            addendumService,
		NGWordAdmin:                        ngWordAdmin,
		ManageNotificationRecipientUsecase: reportusecase.NewManageNotificationRecipientUsecase(reportNotificationRecipientRepository),
		ManageSystemSettingUsecase:         *manageSystemSettingUseCase,
		ManageUserSettingUsecase:           *manageUserSettingUseCase,
		GetAnalyticsUseCase:                getAnalyticsUseCase,
		GetCommunityAnalyticsUseCase:       getCommunityAnalyticsUseCase,
		GetTimeSeriesUseCase:               getTimeSeriesUseCase,
		RecordSessionUseCase:               recordSessionUseCase,
		InvalidateAnalyticsSummary:         cachedAnalyticsRepo.InvalidateSummary,

		CreateFavoriteUserUseCase:      createFavoriteUserUseCase,
		DeleteFavoriteUserUseCase:      deleteFavoriteUserUseCase,
		ListFavoriteUsersUseCase:       listFavoriteUsersUseCase,
		ListFollowersUseCase:           listFollowersUseCase,
		SearchFavoriteUsersUseCase:     searchFavoriteUsersUseCase,
		GetFavoriteUserByUserIDUseCase: getFavoriteUsersByUserIDUseCase,

		CreateBlockUseCase:            createBlockUseCase,
		DeleteBlockUseCase:            deleteBlockUseCase,
		ListBlockersUseCase:           listBlockersUseCase,
		SearchBlockersUseCase:         searchBlockersUseCase,
		GetBlockersByUserIDUseCase:    getBlockersByUserIDUseCase,
		CheckBlockRelationUseCase:     checkBlockRelationUseCase,
		GetBlockRelatedUserIDsUseCase: getBlockRelatedUserIDsUseCase,

		CreateInquiryUsecase: *createInquiryUseCase,
		ManageInquiryUsecase: *manageInquiryUseCase,

		CreateAnnouncementUseCase: createAnnouncementUseCase,
		ListAnnouncementsUseCase:  listAnnouncementsUseCase,
		GetAnnouncementUseCase:    getAnnouncementUseCase,
		DeleteAnnouncementUseCase: deleteAnnouncementUseCase,
		UpdateAnnouncementUseCase: updateAnnouncementUseCase,

		CreateTermsUseCase:      createTermsUseCase,
		TermsBroadcastScheduler: termsBroadcastScheduler,
		GetCurrentTermsUseCase:  getCurrentTermsUseCase,
		ConsentToTermsUseCase:   consentToTermsUseCase,
		CheckConsentUseCase:     checkConsentUseCase,
		ListTermsUseCase:        listTermsUseCase,
		ListConsentsUseCase:     listConsentsUseCase,

		NotificationUseCases: graph.NotificationUseCases{
			NotificationPublisher:                 notificationPublisher,
			ListNotificationsUseCase:              listNotificationsUseCase,
			ListNotificationGroupsUseCase:         listNotificationGroupsUseCase,
			ListNotificationsByActorUseCase:       listNotificationsByActorUseCase,
			GetNotificationUseCase:                getNotificationUseCase,
			MarkAsReadUseCase:                     markAsReadUseCase,
			MarkAllAsReadUseCase:                  markAllAsReadUseCase,
			MarkAllAsReadByActorUseCase:           markAllAsReadByActorUseCase,
			CountUnreadUseCase:                    countUnreadUseCase,
			DeleteNotificationsUseCase:            deleteNotificationsUseCase,
			DeleteReadNotificationsUseCase:        deleteReadNotificationsUseCase,
			DeleteReadNotificationsByActorUseCase: deleteReadNotificationsByActorUseCase,
			IssueStreamTicketUseCase:              issueStreamTicketUseCase,
		},
		SSEBroker: sseBroker,

		PubSub: ps,

		CourseImportTracker: courseImportTracker,

		ChatUseCases: graph.ChatUseCases{
			ThreadService: threadService,
			ChatAccess:    chatAccessPolicy,
			ChatCommands:  chatCommandService,
			ChatReactions: chatReactionService,
			ChatQueries:   chatQueryService,
			ChatReads:     chatReadService,
		},
	}

	// middleware
	e.Use(middleware.RequestLogger())
	e.Use(middleware.Recover())
	e.Use(authmiddleware.RequestTimeout(30 * time.Second))

	// ALLOWED_ORIGINS が設定されていれば本番用ホワイトリスト、未設定なら開発用ワイルドカード
	allowedOrigins := allowedOriginsFromEnv(isProd)

	// CORSはJWTより先に登録しないと、401レスポンスにCORSヘッダーが付かずブラウザがブロックする
	e.Use(middleware.CORSWithConfig(middleware.CORSConfig{
		AllowOrigins: allowedOrigins,
		AllowHeaders: []string{
			echo.HeaderOrigin,
			echo.HeaderContentType,
			echo.HeaderAccept,
			echo.HeaderAuthorization,
			"Sec-WebSocket-Protocol",
		},
		AllowMethods: []string{"GET", "POST", "OPTIONS"},
	}))
	// IP ごとの制限は安価なため、JWT検証（DB/Redis照合あり）より前に置く
	e.Use(authmiddleware.GraphQLIPRateLimit(infraredis.NewRateLimiterStore(
		redisClient,
		pubsubChannelPrefix,
		authmiddleware.GraphQLIPRateLimitRate,
		authmiddleware.GraphQLIPRateLimitBurst,
	)))
	e.Use(clientip.Middleware())
	e.Use(authmiddleware.MetricsMiddleware())
	e.Use(authmiddleware.JWTAuth(revokedTokenRepository, userRepository, administratorRepository, userActivityRecorder))
	e.Use(authmiddleware.GraphQLRateLimit(infraredis.NewRateLimiterStore(
		redisClient,
		pubsubChannelPrefix,
		authmiddleware.GraphQLRateLimitRate,
		authmiddleware.GraphQLRateLimitBurst,
	)))
	e.Use(authmiddleware.MaintenanceMode(maintenanceFlag))
	e.Use(authmiddleware.BlockFilter(blockRepository))
	e.Use(authmiddleware.GraphQLAudit())
	e.Use(middleware.BodyLimit("21MB")) // メッセージファイル上限 20MB + マージン
	// DataLoader はリクエストごとに作り直す（キャッシュがリクエスト内でだけ正しいため）。
	// 渡す口は名前付きフィールドで指定する。同じ形のインターフェースが並ぶので、
	// 位置引数だと取り違えてもコンパイルが通ってしまう。
	loaderUseCases := dataloader.UseCases{
		GetUsersByIDs:                  getUsersByIDsUseCase,
		GetPostsByIDs:                  getPostsByIDsUseCase,
		ListMediaByPostIDs:             listMediaByPostIDsUseCase,
		ListMediaByMessageIDs:          listMediaByMessageIDsUseCase,
		ListMediaByQuestionIDs:         listMediaByQuestionIDsUseCase,
		ListMediaByAnswerIDs:           listMediaByAnswerIDsUseCase,
		ListVideosByPostIDs:            videoService.ListByPostIDs,
		ListVideosByMessageIDs:         videoService.ListByMessageIDs,
		GetRepliesByPostIDs:            getRepliesByPostIDsUseCase,
		GetRepliesByPostIDsIncludeDel:  getRepliesByPostIDsIncludeDeletedUseCase,
		GetFavoritesByPostIDs:          getFavoritesByPostIDsUseCase,
		CountFavoritesByPostIDs:        countFavoritesByPostIDsUseCase,
		ListPostIDsFavoritedBy:         listPostIDsFavoritedByUseCase,
		GetMessagesByIDs:               getMessagesByIDsUseCase,
		ListMessageReactions:           listMessageReactionsUseCase,
		ListQuestionAddenda:            addendumusecase.NewListQuestionAddendaUseCase(addendumRepository),
		ListAnswerAddenda:              addendumusecase.NewListAnswerAddendaUseCase(addendumRepository),
		ListMentionsByPostIDs:          listPostMentionsUseCase,
		ListMentionsByMessageIDs:       listMessageMentionsUseCase,
		GetRoomsByIDs:                  getRoomsByIDsUseCase,
		GetAnswersByIDs:                getAnswersByIDsUseCase,
		ListAnswerPagesByQuestionIDs:   listAnswerPagesByQuestionIDsUseCase,
		CountAnswersByQuestionIDs:      countAnswersByQuestionIDsUseCase,
		ListPollOptionResultsByPollIDs: listPollOptionResultsByPollIDsUseCase,
		CountPollVotersByPollIDs:       countPollVotersByPollIDsUseCase,
	}
	e.Use(echo.WrapMiddleware(dataloader.Middleware(loaderUseCases)))

	// テスト用エンドポイント
	e.GET("/", func(c echo.Context) error {
		return c.String(200, "test message: Hello from SPACE Server!")
	})

	// GraphQL server with WebSocket transport
	gqlServer := handler.New(
		// NewWeightedExecutableSchema は生成コードに「一覧は返却件数ぶん重い」を
		// 足したもの（graph/complexity.go）。素の NewExecutableSchema を使うと
		// 上限が選んだフィールドの数しか見なくなる。
		graph.NewWeightedExecutableSchema(
			graph.Config{
				Resolvers: resolver,
			},
		),
	)
	gqlServer.AroundResponses(dataloader.FreshLoadersForSubscriptions(func() *dataloader.Loaders { return dataloader.New(loaderUseCases) }))
	// コンテキストキー：InitFunc成功・ユーザーIDをCloseFunc側で参照するために使う
	type wsConnectedKey struct{}
	type wsUserIDKey struct{}

	wsLimiter := connlimit.NewWSLimiter()

	// watchSession は長寿命の接続（WebSocket / SSE）が、作られたときの権限より
	// 長生きしないようにする見張り。
	//
	// HTTP はリクエストのたびに同じ検証を通るので、管理者の削除・利用者の凍結や
	// 退会・パスワード変更・トークンの失効がその場で効く。長寿命の接続は入口で
	// 1度しか通らないため、何も足さなければ**繋がっている限り当時の権限のまま**
	// になる。切る手段はサーバーの再起動しか無かった。
	//
	// 検証そのものは HTTP と同じ auth.ValidateAndVerifyToken を呼ぶ。別の判定を
	// 書くと、片方だけ厳しくしたときにもう片方が置いていかれる。
	watchSession := func(ctx context.Context, token string) context.Context {
		return auth.WatchSession(ctx, func(ctx context.Context) error {
			_, err := auth.ValidateAndVerifyToken(ctx, token, revokedTokenRepository, userRepository, administratorRepository)
			return err
		}, func(err error) {
			logger.Log.Info().Err(err).Msg("closing a long-lived connection: its authentication no longer holds")
		})
	}

	gqlServer.AddTransport(transport.Websocket{
		// gqlgen v0.17.95 で WebSocket 実装が gorilla/websocket から coder/websocket に
		// 置き換わり、Upgrader フィールドが無くなった。オリジン検証は
		// WebsocketImplementation を差し替えて従来どおり isOriginAllowed で行う。
		Implementation:        newOriginCheckingWebsocketImplementation(allowedOrigins),
		KeepAlivePingInterval: 10 * time.Second,
		InitFunc: func(ctx context.Context, initPayload transport.InitPayload) (context.Context, *transport.InitPayload, error) {
			var userID int64
			var token string
			if claims, ok := auth.ClaimsFromContext(ctx); ok {
				userID = wsLimiterKey(claims)
				token, _ = auth.TokenFromContext(ctx)
			} else {
				authHeader := authHeaderFromInitPayload(initPayload)
				tokenStr := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(authHeader), "Bearer "))
				if tokenStr == "" {
					return ctx, nil, fmt.Errorf("missing authorization in websocket init payload")
				}
				claims, err := auth.ValidateAndVerifyToken(ctx, tokenStr, revokedTokenRepository, userRepository, administratorRepository)
				if err != nil {
					return ctx, nil, err
				}
				ctx = auth.WithClaims(ctx, claims)
				ctx = auth.WithToken(ctx, tokenStr)
				userID = wsLimiterKey(claims)
				token = tokenStr
			}

			// 接続中も認証をやり直す。ここで返した ctx が接続の親になるので、
			// 通らなくなって打ち切られると gqlgen がソケットを閉じる
			// （購読を1つずつ止めて回る必要はない）。
			if token != "" {
				ctx = watchSession(ctx, token)
			}

			if err := wsLimiter.Acquire(userID); err != nil {
				return ctx, nil, fmt.Errorf("too many WebSocket connections")
			}
			metrics.Global.IncWSConnections()
			ctx = context.WithValue(ctx, wsConnectedKey{}, true)
			ctx = context.WithValue(ctx, wsUserIDKey{}, userID)
			return ctx, nil, nil
		},
		CloseFunc: func(ctx context.Context, _ int) {
			if ctx.Value(wsConnectedKey{}) == true {
				metrics.Global.DecWSConnections()
				if userID, ok := ctx.Value(wsUserIDKey{}).(int64); ok {
					wsLimiter.Release(userID)
				}
			}
		},
	})
	gqlServer.AddTransport(transport.Options{})
	gqlServer.AddTransport(transport.GET{})
	gqlServer.AddTransport(transport.POST{})
	gqlServer.AddTransport(transport.MultipartForm{})
	// 上限の決め方は graph.ComplexityLimit のコメント参照。ここへ直接数字を
	// 書かないのは、上限とその根拠（複雑度のテスト）を離さないため。
	gqlServer.Use(extension.FixedComplexityLimit(graph.ComplexityLimit))

	// エラーメッセージ本文ではなく extensions.code を API 契約にする。
	// クライアントは文言ではなくコードで分岐できるので、文言変更で壊れない。
	gqlServer.SetErrorPresenter(func(ctx context.Context, e error) *gqlerror.Error {
		gqlErr := graphql.DefaultErrorPresenter(ctx, e)
		if gqlErr.Extensions == nil {
			gqlErr.Extensions = map[string]interface{}{}
		}
		gqlErr.Extensions["code"] = string(errorCodeFor(e))
		var blocked *ngwordusecase.BlockedError
		if errors.As(e, &blocked) {
			gqlErr.Extensions["code"] = "NG_WORD_BLOCKED"
			gqlErr.Extensions["maskedTexts"] = blocked.Texts
		}
		return gqlErr
	})

	if !isProd {
		gqlServer.Use(extension.Introspection{})
	}

	// GraphQL エンドポイント (POST: query/mutation, GET: WebSocket subscription)
	gqlHandler := func(c echo.Context) error {
		gqlServer.ServeHTTP(c.Response(), c.Request())
		return nil
	}
	e.POST("/query", gqlHandler)
	e.GET("/query", gqlHandler)

	// Playground（開発環境のみ）
	if !isProd {
		e.GET("/playground", func(c echo.Context) error {
			playground.Handler("GraphQL Playground", "/query").
				ServeHTTP(c.Response(), c.Request())
			return nil
		})
	}

	// SSE
	e.GET("/events", ssehttp.NewHandler(sseBroker, sseTicketRepository, watchSession))

	termsBroadcastScheduler.SchedulePending(context.Background())
	go func() {
		defer close(activityArchiveDone)
		activityArchiver.Run(activityArchiveCtx)
	}()
	go func() {
		defer close(accountPurgeDone)
		accountPurger.Run(accountPurgeCtx)
	}()
	go func() {
		defer close(removedImagePurgeDone)
		(&dailyjob.Runner{
			Name:        "removed_course_chat_image_purge",
			HourJST:     removedImagePurgeHourJST,
			Exec:        courseImageService.PurgeExpired,
			DoneMessage: "purged the removed course chat images past their retention",
		}).Run(accountPurgeCtx)
	}()
	videoProcessDone := make(chan struct{})
	go func() {
		defer close(videoProcessDone)
		if videoProcessor != nil {
			videoProcessor.Run(accountPurgeCtx)
		}
	}()
	moderationDone := make(chan struct{})
	go func() {
		defer close(moderationDone)
		if moderationScanner != nil {
			moderationScanner.Run(accountPurgeCtx)
		}
	}()
	go func() {
		defer close(videoPurgeDone)
		(&dailyjob.Runner{
			Name:        "video_purge",
			HourJST:     videoPurgeHourJST,
			Exec:        videoService.PurgeDue,
			DoneMessage: "deleted the video files past their retention",
		}).Run(accountPurgeCtx)
	}()

	go func() {
		if err := e.Start(":8080"); err != nil && err != http.ErrServerClosed {
			e.Logger.Fatal(err)
		}
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit

	logger.Log.Info().Msg("shutting down server...")
	stopActivityArchive()
	stopAccountPurge()

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := e.Shutdown(shutdownCtx); err != nil {
		logger.Log.Error().Err(err).Msg("server shutdown error")
	}
	select {
	case <-activityArchiveDone:
	case <-shutdownCtx.Done():
		logger.Log.Error().Err(shutdownCtx.Err()).Msg("activity archive did not stop before shutdown")
	}
	select {
	case <-removedImagePurgeDone:
	case <-shutdownCtx.Done():
		logger.Log.Error().Err(shutdownCtx.Err()).Msg("removed image purge did not stop before shutdown")
	}
	select {
	case <-videoProcessDone:
	case <-shutdownCtx.Done():
		logger.Log.Error().Err(shutdownCtx.Err()).Msg("video processing did not stop before shutdown")
	}
	select {
	case <-moderationDone:
	case <-shutdownCtx.Done():
		logger.Log.Error().Err(shutdownCtx.Err()).Msg("moderation did not stop before shutdown")
	}
	select {
	case <-videoPurgeDone:
	case <-shutdownCtx.Done():
		logger.Log.Error().Err(shutdownCtx.Err()).Msg("video purge did not stop before shutdown")
	}
	select {
	case <-accountPurgeDone:
	case <-shutdownCtx.Done():
		logger.Log.Error().Err(shutdownCtx.Err()).Msg("account purge did not stop before shutdown")
	}
	if err := courseImportTracker.Shutdown(shutdownCtx); err != nil {
		logger.Log.Error().Err(err).Msg("course import did not stop before shutdown; leaving DB and Redis open")
		return
	}

	// リクエストの外で走っている処理（チャット配信・お知らせ通知・活動記録）を、
	// DB 接続を閉じる前に片付ける。ここで待たないと、処理中の書き込みが
	// 「閉じた DB」に当たって全部失敗する。待ちきれなかったぶんは諦める
	// （どれもベストエフォート。chat.EventPublisher 参照）。
	reportCreatedNotifier.Flush(shutdownCtx)
	for _, runner := range asyncRunners {
		if err := runner.Wait(shutdownCtx); err != nil {
			logger.Log.Error().Err(err).Msg("async tasks did not drain before shutdown")
			// 1つ待ちきれなければ残りも待ちきれない（同じ shutdownCtx のため）。
			break
		}
	}

	if err := database.Close(); err != nil {
		logger.Log.Error().Err(err).Msg("database close error")
	}
	// Bus と SSE の配信口は Redis クライアントより先に閉じる（購読を握っているため）。
	if err := chatBus.Close(); err != nil {
		logger.Log.Error().Err(err).Msg("pubsub bus close error")
	}
	if err := sseFanout.Close(); err != nil {
		logger.Log.Error().Err(err).Msg("sse fanout close error")
	}
	if err := redisClient.Close(); err != nil {
		logger.Log.Error().Err(err).Msg("redis close error")
	}

	logger.Log.Info().Msg("server stopped")
}

// errorCodeFor maps a resolver error to a stable machine-readable code exposed
// via GraphQL extensions.code. Typed *apperr.Error carry their own code; legacy
// auth errors (from JWT validation middleware) are matched by message so they
// also carry a code without every call site being rewritten.
func errorCodeFor(err error) apperr.Code {
	if code := apperr.CodeOf(err); code != apperr.CodeInternal {
		return code
	}
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "unauthorized"),
		strings.Contains(msg, "invalid token"),
		strings.Contains(msg, "token has been revoked"),
		strings.Contains(msg, "token is expired"),
		strings.Contains(msg, "missing authorization"):
		return apperr.CodeUnauthorized
	case strings.Contains(msg, "forbidden"):
		return apperr.CodeForbidden
	default:
		return apperr.CodeInternal
	}
}

// allowedOriginsFromEnv returns the list of allowed CORS/WS origins.
// messageMediaContainer は DM の添付を入れるコンテナー（バケット）名。
//
// 公開の置き場とは別にする。既定値を持たせてあるのは、この名前を入れ忘れた
// だけで DM の添付が公開側へ落ちる、という壊れ方を避けるため（空文字を
// そのまま渡すと、実装側はコンテナー未指定として扱ってしまう）。
func messageMediaContainer() string {
	if v := strings.TrimSpace(os.Getenv("MESSAGE_MEDIA_CONTAINER")); v != "" {
		return v
	}
	return "space-message-media"
}

// videoContainer は動画とサムネイルを入れるコンテナー（バケット）名。
//
// 匿名読み取りを許さないコンテナーにすること。動画は保存期間の期限を越えて
// 見られてはいけないので、表示は期限付きの署名付きURLだけで配る。
func videoContainer() string {
	if v := strings.TrimSpace(os.Getenv("VIDEO_CONTAINER")); v != "" {
		return v
	}
	return "space-videos"
}

// videoLifecycleBackstopDays は Azure のライフサイクル管理が動画を消す日数
// （VIDEO_LIFECYCLE_BACKSTOP_DAYS）。Azure 側の規則と同じ値を入れる。
// 未設定なら 0（安全網なし）で、保存期間の上限を設けない。
// newVideoProcessor はサーバーでの作り直しを用意する。
//
// ffmpeg が無い（または H.264/AAC で書き出せない）と、保存した動画がいつまでも
// 「処理中」のまま再生できない。本番ではそれに気付けるよう起動を止める。開発環境では
// 動画の再生以外を触れるよう、ログに残して作り直し無しで起動する。
//
// 同時に作り直す本数（VIDEO_TRANSCODE_WORKERS、既定 1）と、1本に使うスレッド数
// （VIDEO_TRANSCODE_THREADS、既定 2）は VM の CPU の数に合わせて変える。既定は2コアの VM
// を想定し、API の応答に CPU を残す。
func newVideoProcessor(isProd bool, videos repository.VideoRepository, files videousecase.ProcessStore) *videousecase.Processor {
	transcoder, err := infraffmpeg.New(positiveIntEnv("VIDEO_TRANSCODE_THREADS", 2))
	if err != nil {
		if isProd {
			logger.Log.Fatal().Err(err).Msg("ffmpeg is required to re-encode uploaded videos")
		}
		logger.Log.Error().Err(err).Msg("ffmpeg is not available; uploaded videos will stay processing and cannot be played")
		return nil
	}
	return videousecase.NewProcessor(videousecase.ProcessorDeps{
		Videos:     videos,
		Store:      files,
		Transcoder: transcoder,
		NewKey:     upload.ReencodedVideoKeyFor,
		MaxBytes:   upload.VideoMaxBytes,
		Workers:    positiveIntEnv("VIDEO_TRANSCODE_WORKERS", 1),
	})
}

// newModeration は AI による判定（docs/content-moderation.md）の見回りと、管理画面の操作を用意する。
//
// MODERATOR_URL（判定サービスの場所。例 http://moderator:8090）が無ければ見回りは nil で、判定しない
// （管理画面は「判定サービスが設定されていない」と出す）。
// あれば MODERATOR_TOKEN（共有の秘密）も要る。ffmpeg が無ければ画像だけを判定する。
// MODERATION_CLASSIFIERS_DIR があれば、そこの学習した分類器（<カテゴリ>.json）で点数を出す。
// 判定はモデルの版ごとに1度で、見回りで拾い直すので、moderator が止まっていても投稿は止まらない。
func newModeration(db *sql.DB, public, private, videos repository.StorageRepository) (*moderationusecase.Scanner, *moderationusecase.Admin) {
	repo := mysql.NewMySQLModerationRepository(db)
	settings := mysql.NewMySQLSystemSettingRepository(db)
	url := strings.TrimSpace(os.Getenv("MODERATOR_URL"))
	if url == "" {
		logger.Log.Info().Msg("MODERATOR_URL is not set; AI moderation is off")
		return nil, moderationusecase.NewAdmin(repo, settings, nil, false)
	}
	token := strings.TrimSpace(os.Getenv("MODERATOR_TOKEN"))
	if token == "" {
		logger.Log.Fatal().Msg("MODERATOR_TOKEN must be set when MODERATOR_URL is set")
	}
	var frames moderationusecase.FrameExtractor
	if t, err := infraffmpeg.New(positiveIntEnv("MODERATION_FFMPEG_THREADS", 1)); err == nil {
		frames = t
	} else {
		logger.Log.Warn().Err(err).Msg("ffmpeg is not available; only images will be scanned")
	}
	// 画像・動画は種類ごとに置き場が違う（公開・非公開・動画用）。キーの種類で選ぶ。
	read := func(ctx context.Context, key string, limit int64) ([]byte, error) {
		kind, ok := upload.KindForObjectKey(key)
		if !ok {
			return nil, fmt.Errorf("unknown object key: %s", key)
		}
		store := public
		switch {
		case kind.Video:
			store = videos
		case kind.Private:
			store = private
		}
		b, _, err := store.ObjectHead(ctx, key, limit)
		return b, err
	}
	classifier := inframoderator.New(url, token)
	var trained moderationusecase.ClassifierSource
	if dir := strings.TrimSpace(os.Getenv("MODERATION_CLASSIFIERS_DIR")); dir != "" {
		trained = moderationusecase.NewDirClassifiers(dir)
	} else {
		logger.Log.Info().Msg("MODERATION_CLASSIFIERS_DIR is not set; using the moderator's scores as they are")
	}
	scanner := moderationusecase.NewScanner(moderationusecase.Deps{
		Repo:              repo,
		Classifier:        classifier,
		Trained:           trained,
		Switches:          settings,
		Frames:            frames,
		Read:              read,
		MaxVideoBytes:     upload.VideoMaxBytes,
		MaxImageBytes:     upload.Media.MaxBytes,
		MaxThumbnailBytes: upload.VideoThumbnail.MaxBytes,
	})
	return scanner, moderationusecase.NewAdmin(repo, settings, classifier, frames != nil)
}

// positiveIntEnv は正の整数の環境変数を読む。空なら def。
func positiveIntEnv(name string, def int) int {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return def
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		logger.Log.Fatal().Str("value", raw).Msgf("%s must be a positive integer", name)
	}
	return n
}

func videoLifecycleBackstopDays() int {
	raw := strings.TrimSpace(os.Getenv("VIDEO_LIFECYCLE_BACKSTOP_DAYS"))
	if raw == "" {
		return 0
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		logger.Log.Fatal().Str("value", raw).Msg("VIDEO_LIFECYCLE_BACKSTOP_DAYS must be a non-negative integer")
	}
	return n
}

// If ALLOWED_ORIGINS is not set, it falls back to wildcard (dev-friendly).
func allowedOriginsFromEnv(isProd bool) []string {
	raw := strings.TrimSpace(os.Getenv("ALLOWED_ORIGINS"))
	if raw == "" {
		if isProd {
			logger.Log.Fatal().Msg("ALLOWED_ORIGINS must be set in production; refusing to start with wildcard CORS")
		}
		return []string{"*"}
	}
	parts := strings.Split(raw, ",")
	origins := make([]string, 0, len(parts))
	for _, o := range parts {
		if o = strings.TrimSpace(o); o != "" {
			origins = append(origins, o)
		}
	}
	return origins
}

// isOriginAllowed checks whether an origin is in the whitelist.
// A whitelist of ["*"] allows every origin.
func isOriginAllowed(origin string, allowed []string) bool {
	for _, a := range allowed {
		if a == "*" || a == origin {
			return true
		}
	}
	return false
}

// originCheckingWebsocketImplementation は gqlgen の WebSocket 実装をラップし、
// ハンドシェイク前に Origin ヘッダーを isOriginAllowed で検証する。
//
// gqlgen v0.17.95 で transport.Websocket.Upgrader (gorilla/websocket) が廃止され、
// 実装が coder/websocket に移行した。coder/websocket の既定のオリジン検証は
// 「Origin のホストがリクエストホストと一致する場合のみ許可（Origin 無しは許可）」
// であり、従来の許可リスト方式とは意味が異なる。そのため coder 側の検証は
// InsecureSkipVerify で無効化し、代わりに従来と同一の isOriginAllowed を
// Accept の前段で適用することで挙動を完全に保つ。
type originCheckingWebsocketImplementation struct {
	allowedOrigins []string
	inner          transport.WebsocketImplementation
}

func newOriginCheckingWebsocketImplementation(allowedOrigins []string) originCheckingWebsocketImplementation {
	return originCheckingWebsocketImplementation{
		allowedOrigins: allowedOrigins,
		inner: transport.CoderWebsocketImplementation{
			AcceptOptions: coderws.AcceptOptions{
				// オリジン検証は下の isOriginAllowed が担当するため、
				// coder/websocket 側の既定検証は無効化する。
				InsecureSkipVerify: true,
			},
		},
	}
}

func (i originCheckingWebsocketImplementation) Accept(
	w http.ResponseWriter,
	r *http.Request,
	options transport.WebsocketAcceptOptions,
) (transport.WebsocketConn, error) {
	if !isOriginAllowed(r.Header.Get("Origin"), i.allowedOrigins) {
		return nil, fmt.Errorf("websocket: request origin %q not allowed", r.Header.Get("Origin"))
	}
	return i.inner.Accept(w, r, options)
}

func authHeaderFromInitPayload(initPayload transport.InitPayload) string {
	for _, key := range []string{"Authorization", "authorization", "authToken", "token", "accessToken"} {
		raw, ok := initPayload[key]
		if !ok {
			continue
		}

		header, ok := raw.(string)
		if !ok {
			continue
		}

		header = strings.TrimSpace(header)
		if header != "" {
			return header
		}
	}

	for _, containerKey := range []string{"headers", "header"} {
		rawContainer, ok := initPayload[containerKey]
		if !ok {
			continue
		}

		switch container := rawContainer.(type) {
		case map[string]interface{}:
			for _, key := range []string{"Authorization", "authorization", "authToken", "token", "accessToken"} {
				raw, ok := container[key]
				if !ok {
					continue
				}
				header, ok := raw.(string)
				if !ok {
					continue
				}
				header = strings.TrimSpace(header)
				if header != "" {
					return header
				}
			}
		case map[string]string:
			for _, key := range []string{"Authorization", "authorization", "authToken", "token", "accessToken"} {
				header := strings.TrimSpace(container[key])
				if header != "" {
					return header
				}
			}
		}
	}

	return ""
}

// bootstrapInitialAdmin creates exactly one initial admin when env vars are provided.
// If INIT_ADMIN_EMAIL/INIT_ADMIN_PASSWORD are empty, this step is skipped.
func bootstrapInitialAdmin(ctx context.Context, adminRepo repository.AdministratorRepository) error {
	name := strings.TrimSpace(os.Getenv("INIT_ADMIN_NAME"))
	email := strings.TrimSpace(os.Getenv("INIT_ADMIN_EMAIL"))
	password := os.Getenv("INIT_ADMIN_PASSWORD")

	if email == "" || password == "" {
		return nil
	}
	if name == "" {
		name = "Initial Admin"
	}

	existing, err := adminRepo.FindByEmail(ctx, email)
	if err != nil {
		return err
	}
	if existing != nil {
		return nil
	}

	admin := &model.Administrator{}
	if err := admin.CreateAdministrator(model.CreateAdministratorParam{
		Name:     name,
		Email:    email,
		Password: password,
	}); err != nil {
		return err
	}

	if err := adminRepo.SaveAdministrator(ctx, admin); err != nil {
		return err
	}

	logger.Log.Info().Str("email", email).Msg("initial administrator created")
	return nil
}

// wsLimiterKey は WebSocket の接続数を数える単位。管理者は ID が 0 なので、
// administrators 表の ID を負の数にして利用者の番号と分ける（全管理者が同じ枠を
// 取り合わないように）。
func wsLimiterKey(claims *auth.Claims) int64 {
	if claims.IsAdministrator() {
		return -claims.AdministratorID
	}
	return claims.ID
}
