package app

import (
	"context"
	"database/sql"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/rs/zerolog"

	redis "Goshop/infrastructure/redis"

	freezejobusecase "Goshop/application/usecase/freeze_job_usecase"
	failednotification "Goshop/infrastructure/postgres/failed_notification"
	platformsettings "Goshop/infrastructure/postgres/platform_settings"
	freezejobhandler "Goshop/interfaces/handler/freeze_job_handler"

	"Goshop/application/metrics"
	authusecase "Goshop/application/usecase/auth_usecase"
	collaboratorusecase "Goshop/application/usecase/collaborator_usecase"
	customerusecase "Goshop/application/usecase/customer_usecase"
	fileusecase "Goshop/application/usecase/file_usecase"
	installmentusecase "Goshop/application/usecase/installment_usecase"
	orderusecase "Goshop/application/usecase/order_usecase"
	paymentusecase "Goshop/application/usecase/payment_usecase"
	productuscase "Goshop/application/usecase/product_uscase"
	shopusecase "Goshop/application/usecase/shop_usecase"
	tontineusecase "Goshop/application/usecase/tontine_usecase"
	walletusecase "Goshop/application/usecase/wallet_usecase"
	withdrawalusecase "Goshop/application/usecase/withdrawal_usecase"

	codusecase "Goshop/application/usecase/cod_usecase"
	merchantusecase "Goshop/application/usecase/merchant_usecase"

	merchantkycusecase "Goshop/application/usecase/merchant_kyc_usecase"

	adminshopusecase "Goshop/application/usecase/admin_shop_usecase"

	twofausecase "Goshop/application/usecase/twofa_usecase"

	sessionusecase "Goshop/application/usecase/session_usecase"

	apikeyusecase "Goshop/application/usecase/apikey_usecase"

	disputeusecase "Goshop/application/usecase/dispute_usecase"

	uploadusecase "Goshop/application/usecase/upload_usecase"

	deliveryproofusecase "Goshop/application/usecase/delivery_proof_usecase"

	appscheduler "Goshop/application/scheduler"

	reportusecase "Goshop/application/usecase/platform_revenue_report"
	reporthandling "Goshop/interfaces/handler/report_handler"

	"Goshop/config"

	paymentinfra "Goshop/infrastructure/payment"
	"Goshop/infrastructure/postgres/collaborator"
	paymentpostgres "Goshop/infrastructure/postgres/payment"
	ratelimit "Goshop/infrastructure/rate_limit"

	authrefreshrepositoryinfra "Goshop/infrastructure/postgres/auth_refresh_repository_infra"
	"Goshop/infrastructure/postgres/customer"
	"Goshop/infrastructure/postgres/order"
	"Goshop/infrastructure/postgres/product"
	"Goshop/infrastructure/postgres/shop"
	"Goshop/infrastructure/postgres/tontine"

	notificationinfra "Goshop/infrastructure/notification"

	"Goshop/infrastructure/idempotency"
	txmanager "Goshop/infrastructure/postgres/tx_manager"
	userpostgres "Goshop/infrastructure/postgres/user_postgres"
	withdrawalpostgres "Goshop/infrastructure/withdrawal"

	storageinfra "Goshop/infrastructure/storage"

	wsinfra "Goshop/infrastructure/websocket"

	// 🆕 PR-H : Reconciliation Usecase & Handler
	reconciliationusecase "Goshop/application/usecase/reconciliation_usecase"
	reconciliationhandler "Goshop/interfaces/handler/reconciliation_handler"

	user2fainfra "Goshop/infrastructure/postgres/user_2fa"

	usersessioninfra "Goshop/infrastructure/postgres/user_session"

	apikeyinfra "Goshop/infrastructure/postgres/api_key"

	codinfra "Goshop/infrastructure/postgres/cod"
	escrowinfra "Goshop/infrastructure/postgres/escrow"
	freezeinfra "Goshop/infrastructure/postgres/freeze"
	walletinfra "Goshop/infrastructure/postgres/wallet"

	disputeinfra "Goshop/infrastructure/postgres/dispute"

	commissionbatch "Goshop/infrastructure/postgres/commission_batch"
	commissionrate "Goshop/infrastructure/postgres/commission_rate"
	infscheduler "Goshop/infrastructure/scheduler"

	installmentpostgres "Goshop/infrastructure/postgres/installment"

	deliveryzoneinfra "Goshop/infrastructure/postgres/delivery_zone"

	customerreliabilityscoreinfra "Goshop/infrastructure/postgres/customer_reliability_score"

	"Goshop/domain/entity"
	"Goshop/domain/service"
	"Goshop/infrastructure/notification"

	"github.com/prometheus/client_golang/prometheus/promhttp"

	handlers "Goshop/interfaces/handler"

	filehandler "Goshop/interfaces/handler/file"

	adminshophandler "Goshop/interfaces/handler/admin_shop_handler"

	notificationhandler "Goshop/interfaces/handler/notification_handler"

	collaboratorhandler "Goshop/interfaces/handler/collaborator_handler"

	commissionratehandler "Goshop/interfaces/handler/commission_rate_handler"
	customerhandler "Goshop/interfaces/handler/customer_handler"
	ordershandler "Goshop/interfaces/handler/orders"
	paymenthandler "Goshop/interfaces/handler/payment_handler"
	productHandler "Goshop/interfaces/handler/product"
	refreshhandler "Goshop/interfaces/handler/refresh_handler"
	shophandler "Goshop/interfaces/handler/shop_handler"
	tontinehandler "Goshop/interfaces/handler/tontine_handler"
	userhandler "Goshop/interfaces/handler/user_handler"
	withdrawalhandler "Goshop/interfaces/handler/withdrawal_handler"
	middleware "Goshop/interfaces/middl/user_middleware"

	codhandler "Goshop/interfaces/handler/cod_handler"
	merchanthandler "Goshop/interfaces/handler/merchant_handler"
	wallethandler "Goshop/interfaces/handler/wallet_handler"

	schedulerhandler "Goshop/interfaces/handler/scheduler_handler"

	merchantkyhandler "Goshop/interfaces/handler/merchant_kyc_handler"

	uploadhandler "Goshop/interfaces/handler/upload"

	twofahandler "Goshop/interfaces/handler/twofa_handler"

	sessionhandler "Goshop/interfaces/handler/session_handler"

	apikeyhandler "Goshop/interfaces/handler/apikey_handler"

	disputehandler "Goshop/interfaces/handler/dispute_handler"

	deliveryproofhandler "Goshop/interfaces/handler/delivery_proof_handler"

	installmenthandler "Goshop/interfaces/handler/installment_handler"

	deliveryzoneusecase "Goshop/application/usecase/delivery_zone_usecase"
	deliveryzoneservice "Goshop/domain/service"
	platformrevenuerepository "Goshop/infrastructure/postgres/platform_revenue_repository"
	deliveryzonehandler "Goshop/interfaces/handler/delivery_zone_handler"

	customerreliabilityusecase "Goshop/application/usecase/customer_reliability_usecase"
	customerreliabilityhandler "Goshop/interfaces/handler/customer_reliability_handler"

	"Goshop/config/setupLogging"
	"Goshop/interfaces/middl"
	"Goshop/interfaces/utils"

	httpSwagger "github.com/swaggo/http-swagger"
)

type App struct {
	Router    *chi.Mux
	DB        *sql.DB
	Logger    *setupLogging.Logger
	Scheduler *infscheduler.CronScheduler
}

func NewApp(db *sql.DB, logger *setupLogging.Logger) *App {
	metrics.RegisterMetrics()
	app := &App{
		DB:     db,
		Logger: logger.WithComponent("app"),
	}
	app.setupRouter()
	return app
}

func (a *App) setupRouter() {

	startTime := time.Now()
	r := chi.NewRouter()

	r.Use(middl.LoggerInitMiddleware(a.Logger))
	r.Use(middl.RequestIDMiddleware)
	r.Use(middl.HTTPMetricsMiddleware)
	r.Use(middl.LoginAuditMiddleware)
	r.Use(middl.RequestLoggerMiddleware)
	r.Use(middl.Recovery)
	r.Use(middl.SecureHeaders)
	r.Use(middl.CharsetUTF8)

	frontendURL := os.Getenv("FRONTEND_URL")

	if os.Getenv("APP_ENV") == "production" {
		if frontendURL == "" || frontendURL == "*" {
			log.Fatal("🚨 ERREUR FATALE DE SÉCURITÉ : FRONTEND_URL est manquant ou vaut '*' en production. Veuillez définir l'URL exacte de votre frontend.")
		}
	} else {
		if frontendURL == "" {
			frontendURL = "*"
			a.Logger.Warn().Msg("⚠️ FRONTEND_URL non défini, fallback sur '*' (DEV ONLY)")
		}
	}
	r.Use(middl.CORS(frontendURL))

	hh := handlers.HealthHandler{
		DB:     a.DB,
		Rdb:    utils.Rdb,
		Logger: a.Logger.WithComponent("health_handler"),
	}

	txmanagerRepo := txmanager.NewTxManagerPostgresInfra(a.DB)
	postgreProductRepo := product.NewProductRepositoryInfrastructure(a.DB)
	postgresCustomerRepo := customer.NewCustomerRepoInfrastructurePostgres(a.DB)
	postgresOrderRepo := order.NewOrderPostgresInfra(a.DB)
	postgresOrderItem := order.NewOrderItemPostgresInfra(a.DB)
	postgresUserRepo := userpostgres.NewUserPostgres(a.DB)
	refreshSessionRepo := authrefreshrepositoryinfra.NewRefreshSessionPostgres(a.DB)
	shopRepo := shop.NewShopRepositoryInfrastructure(a.DB)

	paymentRepo := paymentpostgres.NewPaymentRepositoryPostgres(a.DB)
	withdrawalRepo := withdrawalpostgres.NewWithdrawalRepositoryPostgres(a.DB)
	paymentRegistry := paymentinfra.NewRegistry()

	tontineSettingsRepo := tontine.NewProductTontineSettingsRepositoryInfrastructure(a.DB)
	tontineGroupRepo := tontine.NewTontineGroupRepositoryInfrastructure(a.DB)
	tontineParticipantRepo := tontine.NewTontineParticipantRepositoryInfrastructure(a.DB)
	tontinePaymentRepo := tontine.NewTontinePaymentRepositoryInfrastructure(a.DB)
	tontineVoucherRepo := tontine.NewTontineVoucherRepositoryInfrastructure(a.DB)

	kycDocRepo := customer.NewCustomerKYCRepositoryInfrastructure(a.DB)

	escrowRepo := escrowinfra.NewEscrowAccountRepositoryInfrastructure(a.DB)
	deliveryProofRepo := escrowinfra.NewDeliveryProofRepositoryInfrastructure(a.DB)

	walletRepo := walletinfra.NewMerchantWalletRepositoryInfrastructure(a.DB)
	walletTxnRepo := walletinfra.NewWalletTransactionRepositoryInfrastructure(a.DB)

	platformSettingsRepo := platformsettings.NewPlatformSettingsRepository(a.DB)

	codProofRepo := codinfra.NewCODProofRepositoryInfrastructure(a.DB)

	freezeRepo := freezeinfra.NewAccountFreezeRepositoryInfrastructure(a.DB)

	platformRevenueRepo := platformrevenuerepository.NewPlatformRevenueRepositoryPostgres(a.DB)

	batchRepo := commissionbatch.NewCommissionBatchRepositoryPostgres(a.DB)

	rateRepo := commissionrate.NewCommissionRateRepositoryPostgres(a.DB)

	shopKYCDocRepo := shop.NewShopKYCDocumentRepositoryInfrastructure(a.DB)

	adminActionRepo := shop.NewShopAdminActionRepositoryInfrastructure(a.DB)

	platformCollabRepo := collaborator.NewPlatformCollaboratorRepositoryInfrastructure(a.DB)
	shopCollabRepo := collaborator.NewShopCollaboratorRepositoryInfrastructure(a.DB)
	invitationRepo := collaborator.NewCollaboratorInvitationRepositoryInfrastructure(a.DB)

	user2faRepo := user2fainfra.NewUser2FARepository(a.DB)

	userSessionRepo := usersessioninfra.NewUserSessionRepository(a.DB)

	apiKeyRepo := apikeyinfra.NewAPIKeyRepository(a.DB)

	disputeRepo := disputeinfra.NewDisputeRepositoryPostgres(a.DB)

	idempotencyRepo := idempotency.NewPostgresIdempotencyRepository(a.DB)

	installmentPlanRepo := installmentpostgres.NewInstallmentPlanRepository(a.DB)
	orderInstallmentRepo := installmentpostgres.NewOrderInstallmentRepository(a.DB)

	deliveryZoneRepo := deliveryzoneinfra.NewDeliveryZoneRepository(a.DB)
	deliveryZoneService := deliveryzoneservice.NewDeliveryZoneService(deliveryZoneRepo)

	customerReliabilityScoreRepo := customerreliabilityscoreinfra.NewCustomerReliabilityScoreRepository(a.DB)

	a.Logger.Info().Msg("✅ v5.2.0 repositories initialized (customer_reliability_scores)")

	yengaWebhookSecret := os.Getenv("YENGA_PAY_WEBHOOK_SECRET")
	appEnv := strings.ToLower(strings.TrimSpace(os.Getenv("APP_ENV")))

	if yengaWebhookSecret == "" && (appEnv == "production" || appEnv == "prod") {
		a.Logger.Fatal().Msg("❌ FATAL: YENGA_PAY_WEBHOOK_SECRET is required in production to verify webhook signatures.")
	}

	// 🆕 Lecture de YENGA_PAY_BASE_URL uniquement hors production (sécurité)
	yengaBaseURL := ""
	if appEnv != "production" && appEnv != "prod" {
		yengaBaseURL = os.Getenv("YENGA_PAY_BASE_URL")
	}

	yengaPayConfig := paymentinfra.YengaPayConfig{
		APIKey:         os.Getenv("YENGA_PAY_API_KEY"),
		OrganizationID: os.Getenv("YENGA_PAY_ORGANIZATION_ID"),
		ProjectID:      os.Getenv("YENGA_PAY_PROJECT_ID"),
		WebhookSecret:  yengaWebhookSecret,
		Env:            os.Getenv("YENGA_PAY_ENV"),
		BaseURL:        yengaBaseURL, // 🆕 Injection de l'URL de base (mock ou prod)
	}

	if yengaPayConfig.APIKey != "" {
		yengaPayProvider, err := paymentinfra.NewYengaPayProvider(yengaPayConfig)
		if err != nil {
			a.Logger.Error().Err(err).Msg("Failed to create Yenga Pay provider")
		} else {
			if err := paymentRegistry.Register(yengaPayProvider); err != nil {
				a.Logger.Error().Err(err).Msg("Failed to register Yenga Pay provider")
			} else {
				a.Logger.Info().Msg("✅ Yenga Pay provider registered")
			}
		}
	} else {
		a.Logger.Warn().Msg("⚠️ Yenga Pay provider not configured globally (missing YENGA_PAY_API_KEY)")
	}

	simulationPlan, err := registerDevelopmentPaymentProviders(paymentRegistry, appEnv, os.Getenv("ORANGE_MONEY_MODE"))
	if err != nil {
		a.Logger.Fatal().Err(err).Msg("Unsafe or unqualified payment provider configuration")
	}
	if simulationPlan.orangeMock {
		a.Logger.Info().Msg("Mock Orange Money provider registered (DEV/TEST ONLY)")
	}
	if simulationPlan.moovMock {
		a.Logger.Info().Msg("Mock Moov Money provider registered (DEV/TEST ONLY)")
	}
	if !simulationPlan.orangeMock && !simulationPlan.moovMock {
		a.Logger.Info().Msg("Mock payment providers disabled")
	}

	emailConfig := config.LoadEmailConfig()
	var emailService service.EmailService

	smtpService, err := notification.NewSMTPService(emailConfig, a.Logger.Logger)
	if err != nil {
		a.Logger.Warn().Err(err).Msg("⚠️ Email service non disponible (mode dégradé)")
		emailService = notification.NewNoopEmailService(a.Logger.Logger)
	} else {
		emailService = smtpService
		a.Logger.Info().
			Str("provider", emailService.GetProvider()).
			Bool("configured", emailService.IsConfigured()).
			Bool("debug_mode", emailConfig.DebugMode).
			Msg("✅ v4.3.2 Email service initialized")
	}

	var wsHub *wsinfra.Hub
	if utils.Rdb != nil {
		if err := utils.Rdb.Ping(context.Background()).Err(); err == nil {
			wsHub = wsinfra.NewHub(utils.Rdb, a.Logger.Logger)
			a.Logger.Info().Msg("✅ v4.5.0 WebSocket Hub initialized with Redis Pub/Sub")
		}
	}
	if wsHub == nil {
		a.Logger.Warn().Msg("⚠️ v4.5.0 WebSocket Hub disabled (Redis not available)")
	}

	emailNotifProvider := notification.NewEmailNotificationProvider(
		emailService,
		"GoShop",
		os.Getenv("FRONTEND_URL"),
		os.Getenv("ADMIN_EMAIL"),
		a.Logger.Logger,
	)
	a.Logger.Info().Msg("✅ v4.6.1 Email notification provider initialized")

	telegramToken := os.Getenv("TELEGRAM_BOT_TOKEN")
	adminChatID := os.Getenv("TELEGRAM_ADMIN_CHAT_ID")
	var telegramService *notification.TelegramService

	if telegramToken != "" && adminChatID != "" {
		telegramService = notification.NewTelegramService(telegramToken, adminChatID, &a.Logger.Logger)
		a.Logger.Info().Msg("✅ v5.4.0 Telegram notification service initialized")
	} else {
		a.Logger.Warn().Msg("⚠️ v5.4.0 Telegram bot token or admin chat ID not configured")
	}

	notifRepo := notificationinfra.NewNotificationRepositoryInfrastructure(a.DB)
	a.Logger.Info().Msg("✅ v5.4.0 Notification repository initialized")

	failedNotifRepo := failednotification.NewFailedNotificationRepositoryPostgres(a.DB)

	var notifService service.NotificationService
	if wsHub != nil || emailService != nil || telegramService != nil {
		notifService = notification.NewNotificationDispatcher(
			wsHub,
			emailNotifProvider,
			telegramService,
			notifRepo,
			failedNotifRepo,
			postgresCustomerRepo,
			shopRepo,
			postgresUserRepo,
			a.Logger.Logger,
		)
		a.Logger.Info().Msg("✅ v5.4.0 Notification Dispatcher initialized (DB + WebSocket + Email + Telegram + Retry Queue)")
	} else {
		notifService = notification.NewNoopNotificationService(a.Logger.Logger)
		a.Logger.Warn().Msg("⚠️ v5.4.0 Notification Dispatcher using Noop")
	}

	uploadTokenRepo := redis.NewRedisUploadTokenRepository()
	a.Logger.Info().Msg("✅ v4.9.1 Upload token repository initialized (Redis)")

	refreshUsecase := authusecase.NewRefreshUsecase(
		refreshSessionRepo,
		userSessionRepo,
		txmanagerRepo,
		utils.ValidateToken,
		utils.GenerateAccessToken,
		utils.GenerateRefreshToken,
		time.Now,
		uuid.NewString,
		30*24*time.Hour,
	).WithUnitOfWork(txmanagerRepo).WithAccessTokenGeneratorWithSession(utils.GenerateAccessTokenWithSession)

	createShopUsecase := shopusecase.NewCreateShopUsecase(shopRepo, shopCollabRepo)
	listShopsUsecase := shopusecase.NewListShopsUsecase(shopRepo)
	updateShopUsecase := shopusecase.NewUpdateShopUsecase(shopRepo)

	configurePaymentUC := shopusecase.NewConfigurePaymentUsecase(shopRepo, shopRepo, shopRepo)
	configureTontineUC := shopusecase.NewConfigureTontineUsecase(tontineSettingsRepo, postgreProductRepo)

	initiatePaymentUC := paymentusecase.NewInitiatePaymentUsecase(
		paymentRepo,
		postgresOrderRepo,
		paymentRegistry,
		shopRepo,
		escrowRepo,
	).WithUnitOfWork(txmanagerRepo).WithAccessTokenGeneratorWithSession(utils.GenerateAccessTokenWithSession)

	checkPaymentStatusUC := paymentusecase.NewCheckPaymentStatusUsecase(
		paymentRepo,
		postgresOrderRepo,
		paymentRegistry,
		escrowRepo,
		rateRepo,
	).WithUnitOfWork(txmanagerRepo).WithAccessTokenGeneratorWithSession(utils.GenerateAccessTokenWithSession)

	listPaymentsUC := paymentusecase.NewListPaymentsUsecase(paymentRepo)
	refundPaymentUC := paymentusecase.NewRefundPaymentUsecase(
		paymentRepo,
		paymentRegistry,
		txmanagerRepo,
	).WithUnitOfWork(txmanagerRepo).WithAccessTokenGeneratorWithSession(utils.GenerateAccessTokenWithSession)

	creditWalletUC := walletusecase.NewCreditWalletUsecase(walletRepo, walletTxnRepo, escrowRepo, txmanagerRepo).WithUnitOfWork(txmanagerRepo).WithAccessTokenGeneratorWithSession(utils.GenerateAccessTokenWithSession)
	debitWalletUC := walletusecase.NewDebitWalletUsecase(walletRepo, walletTxnRepo, txmanagerRepo).WithUnitOfWork(txmanagerRepo).WithAccessTokenGeneratorWithSession(utils.GenerateAccessTokenWithSession)
	freezeAccountUC := walletusecase.NewFreezeAccountUsecase(walletRepo, freezeRepo, txmanagerRepo).WithUnitOfWork(txmanagerRepo).WithAccessTokenGeneratorWithSession(utils.GenerateAccessTokenWithSession)
	releaseHeldWalletUC := walletusecase.NewReleaseHeldWalletUsecase(walletRepo, walletTxnRepo, txmanagerRepo).WithUnitOfWork(txmanagerRepo).WithAccessTokenGeneratorWithSession(utils.GenerateAccessTokenWithSession)

	completePaymentUC := paymentusecase.NewCompletePaymentUsecase(
		paymentRepo,
		postgresOrderRepo,
		paymentRegistry,
		shopRepo,
		escrowRepo,
	).WithUnitOfWork(txmanagerRepo).WithAccessTokenGeneratorWithSession(utils.GenerateAccessTokenWithSession)

	processTontineWebhookUC := paymentusecase.NewProcessTontineWebhookUsecase(
		tontinePaymentRepo,
		tontineGroupRepo,
		tontineParticipantRepo,
		tontineVoucherRepo,
		shopRepo,
		notifService,
		postgresCustomerRepo,
		txmanagerRepo,
	).WithWalletCreditor(creditWalletUC).
		WithCommissionRateRepo(rateRepo).WithUnitOfWork(txmanagerRepo).WithAccessTokenGeneratorWithSession(utils.GenerateAccessTokenWithSession)

	processWebhookUC := paymentusecase.NewProcessWebhookUsecase(
		paymentRepo,
		paymentRegistry,
		txmanagerRepo,
		a.DB,
		shopRepo,
		shopRepo,
		processTontineWebhookUC,
		nil,
		escrowRepo,
		postgresOrderRepo,
	).WithCommissionRateRepo(rateRepo).WithUnitOfWork(txmanagerRepo).WithAccessTokenGeneratorWithSession(utils.GenerateAccessTokenWithSession)

	createWithdrawalUC := withdrawalusecase.NewCreateWithdrawalUsecase(
		withdrawalRepo,
		shopRepo,
		walletRepo,
		paymentRegistry,
		debitWalletUC,
		creditWalletUC,
	)
	listWithdrawalsUC := withdrawalusecase.NewListWithdrawalsUsecase(withdrawalRepo)

	processPayoutWebhookUC := withdrawalusecase.NewProcessPayoutWebhookUsecase(
		withdrawalRepo,
		walletRepo,
		walletTxnRepo,
		txmanagerRepo,
	).WithUnitOfWork(txmanagerRepo).WithAccessTokenGeneratorWithSession(utils.GenerateAccessTokenWithSession)

	acceptOrderUC := orderusecase.NewAcceptOrderUsecase(
		postgresOrderRepo,
		postgreProductRepo,
		notifService,
		txmanagerRepo,
	).WithUnitOfWork(txmanagerRepo).WithAccessTokenGeneratorWithSession(utils.GenerateAccessTokenWithSession)

	rejectOrderUC := orderusecase.NewRejectOrderUsecase(
		postgresOrderRepo,
		postgreProductRepo,
		notifService,
		txmanagerRepo,
	).WithUnitOfWork(txmanagerRepo).WithAccessTokenGeneratorWithSession(utils.GenerateAccessTokenWithSession)

	outForDeliveryUC := orderusecase.NewOutForDeliveryUsecase(
		postgresOrderRepo,
		txmanagerRepo,
		notifService,
	).WithUnitOfWork(txmanagerRepo).WithAccessTokenGeneratorWithSession(utils.GenerateAccessTokenWithSession)

	deliverOrderUC := orderusecase.NewDeliverOrderUsecase(
		postgresOrderRepo,
		paymentRepo,
		shopRepo,
		escrowRepo,
		walletRepo,
		walletTxnRepo,
		notifService,
		txmanagerRepo,
		disputeRepo,
	).WithUnitOfWork(txmanagerRepo).WithAccessTokenGeneratorWithSession(utils.GenerateAccessTokenWithSession)

	cancelOrderUC := orderusecase.NewCancelOrderUsecase(
		postgresOrderRepo,
		postgreProductRepo,
		notifService,
		txmanagerRepo,
	).WithUnitOfWork(txmanagerRepo).WithAccessTokenGeneratorWithSession(utils.GenerateAccessTokenWithSession)

	syncOrderPaymentUC := orderusecase.NewSyncOrderPaymentUsecase(
		postgresOrderRepo,
		paymentRepo,
		escrowRepo,
		deliveryProofRepo,
		paymentRegistry,
		notifService,
		txmanagerRepo,
	).WithCommissionRateRepo(rateRepo).WithUnitOfWork(txmanagerRepo).WithAccessTokenGeneratorWithSession(utils.GenerateAccessTokenWithSession)

	a.Logger.Info().Msg("✅ Cash order usecases initialized (accept, reject, out_for_delivery, deliver, cancel, sync)")

	// 🆕 PR-H : Reconciliation Usecase & Handler
	reconciliationUC := reconciliationusecase.NewReconciliationUsecase(walletRepo, shopRepo, a.Logger.Logger)
	reconciliationHandler := reconciliationhandler.NewReconciliationHandler(reconciliationUC)
	a.Logger.Info().Msg("✅ PR-H Reconciliation usecase & handler initialized")

	submitShippingUC := deliveryproofusecase.NewSubmitShippingProofUsecase(
		deliveryProofRepo,
		postgresOrderRepo,
		escrowRepo,
		txmanagerRepo,
	).WithUnitOfWork(txmanagerRepo).WithAccessTokenGeneratorWithSession(utils.GenerateAccessTokenWithSession)

	submitTontineShippingUC := deliveryproofusecase.NewSubmitTontineShippingProofUsecase(
		deliveryProofRepo,
		tontineVoucherRepo,
		escrowRepo,
		txmanagerRepo,
	).WithUnitOfWork(txmanagerRepo).WithAccessTokenGeneratorWithSession(utils.GenerateAccessTokenWithSession)

	submitDeliveryUC := deliveryproofusecase.NewSubmitDeliveryProofUsecase(
		deliveryProofRepo,
		postgresOrderRepo,
		postgresCustomerRepo,
		escrowRepo,
		txmanagerRepo,
	).WithUnitOfWork(txmanagerRepo).WithAccessTokenGeneratorWithSession(utils.GenerateAccessTokenWithSession)

	submitTontineDeliveryUC := deliveryproofusecase.NewSubmitTontineDeliveryProofUsecase(
		deliveryProofRepo,
		tontineVoucherRepo,
		postgresCustomerRepo,
		escrowRepo,
		txmanagerRepo,
	).WithUnitOfWork(txmanagerRepo).WithAccessTokenGeneratorWithSession(utils.GenerateAccessTokenWithSession)
	a.Logger.Info().Msg("✅ v4.7.0 Delivery proof usecases initialized (shipping + delivery + tontine)")

	merchantStatementUC := reportusecase.NewMerchantWalletStatementUsecase(walletRepo, walletTxnRepo)
	platformRevenueReportUC := reportusecase.NewPlatformRevenueReportUsecase(platformRevenueRepo)

	merchantReportHandler := reporthandling.NewMerchantReportHandler(merchantStatementUC)
	adminFinanceHandler := reporthandling.NewAdminFinanceHandler(platformRevenueReportUC)

	a.Logger.Info().Msg("✅ v6.0.0 Reporting handlers initialized")

	createTontineGroupUC := tontineusecase.NewCreateTontineGroupUsecase(
		tontineGroupRepo,
		tontineParticipantRepo,
		tontineSettingsRepo,
		postgreProductRepo,
		postgresCustomerRepo,
		customerReliabilityScoreRepo,
		txmanagerRepo,
	).WithUnitOfWork(txmanagerRepo).WithAccessTokenGeneratorWithSession(utils.GenerateAccessTokenWithSession)

	joinTontineGroupUC := tontineusecase.NewJoinTontineGroupUsecase(
		tontineGroupRepo,
		tontineParticipantRepo,
		postgresCustomerRepo,
	).WithTxManager(txmanagerRepo).WithUnitOfWork(txmanagerRepo).WithAccessTokenGeneratorWithSession(utils.GenerateAccessTokenWithSession)

	payCycleUC := tontineusecase.NewPayCycleUsecase(
		tontineGroupRepo,
		tontineParticipantRepo,
		tontinePaymentRepo,
		rateRepo,
		txmanagerRepo,
		paymentRegistry,
	).WithUnitOfWork(txmanagerRepo).WithAccessTokenGeneratorWithSession(utils.GenerateAccessTokenWithSession)

	listCustomerPaymentsUC := tontineusecase.NewListCustomerPaymentsUsecase(
		tontinePaymentRepo,
		tontineGroupRepo,
	)

	syncTontinePaymentUC := tontineusecase.NewSyncTontinePaymentUsecase(
		tontinePaymentRepo,
		tontineGroupRepo,
		paymentRegistry,
		processTontineWebhookUC,
		txmanagerRepo,
	).WithUnitOfWork(txmanagerRepo).WithAccessTokenGeneratorWithSession(utils.GenerateAccessTokenWithSession)

	a.Logger.Info().Msg("✅ Tontine usecases initialized (create_group, join_group, pay_cycle, list_payments, sync)")

	redeemTontineVoucherUC := tontineusecase.NewRedeemTontineVoucherUsecase(
		tontineVoucherRepo,
		releaseHeldWalletUC,
		txmanagerRepo,
	).WithUnitOfWork(txmanagerRepo).WithAccessTokenGeneratorWithSession(utils.GenerateAccessTokenWithSession)

	uploadKYCUC := customerusecase.NewUploadKYCDocumentUsecase(
		kycDocRepo,
		postgresCustomerRepo,
		txmanagerRepo,
		uploadTokenRepo,
	).WithUnitOfWork(txmanagerRepo).WithAccessTokenGeneratorWithSession(utils.GenerateAccessTokenWithSession)

	getKYCStatusUC := customerusecase.NewGetKYCStatusUsecase(
		postgresCustomerRepo,
		kycDocRepo,
	)

	reviewKYCUC := customerusecase.NewReviewKYCUsecase(
		postgresCustomerRepo,
		kycDocRepo,
		notifService,
		txmanagerRepo,
	).WithUnitOfWork(txmanagerRepo).WithAccessTokenGeneratorWithSession(utils.GenerateAccessTokenWithSession)

	listPendingKYCUC := customerusecase.NewListPendingKYCUsecase(
		kycDocRepo,
		postgresCustomerRepo,
	)

	a.Logger.Info().Msg("✅ KYC usecases initialized (upload, get_status, review, list_pending)")

	submitMerchantKYCUC := merchantkycusecase.NewSubmitMerchantKYCUsecase(
		shopRepo,
		shopKYCDocRepo,
		txmanagerRepo,
	).WithUnitOfWork(txmanagerRepo).WithAccessTokenGeneratorWithSession(utils.GenerateAccessTokenWithSession)

	reviewMerchantKYCUC := merchantkycusecase.NewReviewMerchantKYCUsecase(
		shopRepo,
		shopKYCDocRepo,
	)

	listPendingMerchantKYCUC := merchantkycusecase.NewListPendingMerchantKYCUsecase(
		shopRepo,
		shopKYCDocRepo,
	)

	getMerchantKYCStatusUC := merchantkycusecase.NewGetMerchantKYCStatusUsecase(
		shopRepo,
		shopKYCDocRepo,
	)

	a.Logger.Info().Msg("✅ v4.1.0 Merchant KYC usecases initialized (submit, review, list_pending, get_status)")

	adminListShopsUC := adminshopusecase.NewListShopsUsecase(shopRepo)
	adminGetShopDetailsUC := adminshopusecase.NewGetShopDetailsUsecase(shopRepo, shopKYCDocRepo)
	adminGetShopHealthUC := adminshopusecase.NewGetShopHealthUsecase(shopRepo)
	adminSuspendShopUC := adminshopusecase.NewSuspendShopUsecase(shopRepo, adminActionRepo)
	adminActivateShopUC := adminshopusecase.NewActivateShopUsecase(shopRepo, adminActionRepo)

	a.Logger.Info().Msg("✅ v4.2.0 Admin Shop usecases initialized (list, details, health, suspend, activate)")

	submitClientProofUC := codusecase.NewSubmitClientProofUsecase(codProofRepo, postgresOrderRepo, txmanagerRepo).WithUnitOfWork(txmanagerRepo).WithAccessTokenGeneratorWithSession(utils.GenerateAccessTokenWithSession)
	submitMerchantProofUC := codusecase.NewSubmitMerchantProofUsecase(codProofRepo, postgresOrderRepo, txmanagerRepo).WithUnitOfWork(txmanagerRepo).WithAccessTokenGeneratorWithSession(utils.GenerateAccessTokenWithSession)
	collectCommissionUC := codusecase.NewCollectCommissionUsecase(
		codProofRepo,
		postgresOrderRepo,
		debitWalletUC,
		freezeAccountUC,
		txmanagerRepo,
	).WithUnitOfWork(txmanagerRepo).WithAccessTokenGeneratorWithSession(utils.GenerateAccessTokenWithSession)

	a.Logger.Info().Msg("✅ v3.0.0 COD usecases initialized (submit_client, submit_merchant, collect_commission)")

	getMerchantOverviewUC := merchantusecase.NewGetMerchantOverviewUsecase(
		postgresOrderRepo,
		paymentRepo,
		walletRepo,
		freezeRepo,
		batchRepo,
		escrowRepo,
	)

	listPublicProductsUC := productuscase.NewListPublicProductsUsecase(postgreProductRepo)
	publicProductHandler := productHandler.NewPublicProductHandler(listPublicProductsUC)

	a.Logger.Info().Msg("✅ v5.0.0 Merchant Overview & Public Product Catalog usecases initialized")

	invitePlatformUC := collaboratorusecase.NewInvitePlatformCollaboratorUsecase(
		platformCollabRepo,
		invitationRepo,
		postgresUserRepo,
		emailService,
	)

	inviteShopUC := collaboratorusecase.NewInviteShopCollaboratorUsecase(
		shopCollabRepo,
		invitationRepo,
		shopRepo,
		postgresUserRepo,
		emailService,
	)

	acceptInvitationUC := collaboratorusecase.NewAcceptInvitationUsecase(
		invitationRepo,
		platformCollabRepo,
		shopCollabRepo,
		shopRepo,
		postgresUserRepo,
	)

	listCollabsUC := collaboratorusecase.NewListCollaboratorsUsecase(
		platformCollabRepo,
		shopCollabRepo,
		shopRepo,
	)

	updateRoleUC := collaboratorusecase.NewUpdateCollaboratorRoleUsecase(
		platformCollabRepo,
		shopCollabRepo,
		shopRepo,
	)

	removeCollabUC := collaboratorusecase.NewRemoveCollaboratorUsecase(
		platformCollabRepo,
		shopCollabRepo,
		shopRepo,
	)

	a.Logger.Info().Msg("✅ v4.3.2 Collaborator usecases initialized (invite, accept, list, update, remove) + emailService")

	setup2FAUC := twofausecase.NewSetup2FAUsecase(
		user2faRepo,
		postgresUserRepo,
	)

	verifyEnable2FAUC := twofausecase.NewVerifyAndEnable2FAUsecase(
		user2faRepo,
	)

	disable2FAUC := twofausecase.NewDisable2FAUsecase(
		user2faRepo,
	)

	getStatus2FAUC := twofausecase.NewGet2FAStatusUsecase(
		user2faRepo,
	)

	regenerateCodesUC := twofausecase.NewRegenerateRecoveryCodesUsecase(
		user2faRepo,
	)

	a.Logger.Info().Msg("✅ v4.4.0 2FA usecases initialized (setup, verify, disable, status, regenerate)")

	listSessionsUC := sessionusecase.NewListSessionsUsecase(
		userSessionRepo,
	)

	revokeSessionUC := sessionusecase.NewRevokeSessionUsecase(
		userSessionRepo,
	)

	revokeAllSessionsUC := sessionusecase.NewRevokeAllSessionsUsecase(
		userSessionRepo,
	)

	getSessionStatsUC := sessionusecase.NewGetSessionStatsUsecase(
		userSessionRepo,
	)

	cleanupSessionsUC := sessionusecase.NewCleanupSessionsUsecase(
		userSessionRepo,
	)

	a.Logger.Info().Msg("✅ v4.4.2 Session Management usecases initialized (list, revoke, revoke-all, stats, cleanup)")

	createAPIKeyUC := apikeyusecase.NewCreateAPIKeyUsecase(
		apiKeyRepo,
	)

	listAPIKeysUC := apikeyusecase.NewListAPIKeysUsecase(
		apiKeyRepo,
	)

	revokeAPIKeyUC := apikeyusecase.NewRevokeAPIKeyUsecase(
		apiKeyRepo,
	)

	revokeAllAPIKeysUC := apikeyusecase.NewRevokeAllAPIKeysUsecase(
		apiKeyRepo,
	)

	getAPIKeyStatsUC := apikeyusecase.NewGetAPIKeyStatsUsecase(
		apiKeyRepo,
	)

	a.Logger.Info().Msg("✅ v4.4.3 API Key Management usecases initialized (create, list, revoke, revoke-all, stats)")

	openDisputeUC := disputeusecase.NewOpenDisputeUsecase(
		disputeRepo,
		postgresOrderRepo,
		escrowRepo,
		txmanagerRepo,
	).WithUnitOfWork(txmanagerRepo).WithAccessTokenGeneratorWithSession(utils.GenerateAccessTokenWithSession)

	resolveDisputeUC := disputeusecase.NewResolveDisputeUsecase(
		disputeRepo,
		escrowRepo,
		creditWalletUC,
		txmanagerRepo,
		postgresOrderRepo,
		notifService,
		paymentRepo,
	).WithUnitOfWork(txmanagerRepo).WithAccessTokenGeneratorWithSession(utils.GenerateAccessTokenWithSession)

	adminDisputeUC := disputeusecase.NewAdminDisputeUsecase(disputeRepo)

	a.Logger.Info().Msg("✅ v4.6.0 Dispute usecases initialized")

	adminDeliveryZoneUC := deliveryzoneusecase.NewAdminDeliveryZoneUsecase(deliveryZoneRepo, deliveryZoneService)

	getDashboardUC := customerusecase.NewGetClientDashboardUsecase(postgresCustomerRepo)
	a.Logger.Info().Msg("✅ Client Dashboard usecase initialized")

	calculateReliabilityScoreUC := customerreliabilityusecase.NewCalculateReliabilityScoreUsecase(
		customerReliabilityScoreRepo,
		postgresCustomerRepo,
		a.Logger.Logger,
	)
	customerReliabilityHandler := customerreliabilityhandler.NewCustomerReliabilityHandler(calculateReliabilityScoreUC)
	a.Logger.Info().Msg("✅ v5.2.0 Customer Reliability Score usecase & handler initialized")

	configureInstallmentPlanUC := installmentusecase.NewConfigureInstallmentPlanUsecase(installmentPlanRepo, postgreProductRepo, deliveryZoneRepo)

	createInstallmentOrderUC := installmentusecase.NewCreateInstallmentOrderUsecase(
		txmanagerRepo,
		postgresOrderRepo,
		installmentPlanRepo,
		postgresCustomerRepo,
		customerReliabilityScoreRepo,
		orderInstallmentRepo,
	).WithUnitOfWork(txmanagerRepo).WithAccessTokenGeneratorWithSession(utils.GenerateAccessTokenWithSession)

	getInstallmentsUC := installmentusecase.NewGetInstallmentsUsecase(orderInstallmentRepo)
	releaseEscrowFundsUC := installmentusecase.NewReleaseEscrowFundsUsecase(
		txmanagerRepo, postgresOrderRepo, walletRepo, rateRepo,
	).WithTxnRepo(walletTxnRepo).WithUnitOfWork(txmanagerRepo).WithAccessTokenGeneratorWithSession(utils.GenerateAccessTokenWithSession)

	getMerchantDashboardUC := installmentusecase.NewGetMerchantDashboardUsecase(
		postgresOrderRepo,
		orderInstallmentRepo,
		deliveryZoneRepo,
	)

	installmentHandler := installmenthandler.NewInstallmentHandler(
		configureInstallmentPlanUC,
		createInstallmentOrderUC,
		getInstallmentsUC,
		releaseEscrowFundsUC,
		getMerchantDashboardUC,
	)
	a.Logger.Info().Msg("✅ v5.3.0 Installment usecases & handler initialized (including merchant dashboard & reliability check)")

	commissionSched := appscheduler.NewCommissionScheduler(
		codProofRepo,
		batchRepo,
		collectCommissionUC,
		shopRepo,
		a.Logger.Logger,
	)

	a.Logger.Info().Msg("✅ v3.1.0 Commission scheduler initialized")

	onlinePaymentSched := appscheduler.NewOnlinePaymentScheduler(
		paymentRepo,
		batchRepo,
		rateRepo,
		walletRepo,
		walletTxnRepo,
		debitWalletUC,
		freezeAccountUC,
		a.Logger.Logger,
	)

	a.Logger.Info().Msg("✅ v3.2.0 Online payment scheduler initialized")

	tontineSched := appscheduler.NewTontineScheduler(
		tontinePaymentRepo,
		tontineGroupRepo,
		batchRepo,
		rateRepo,
		debitWalletUC,
		freezeAccountUC,
		a.Logger.Logger,
	)

	a.Logger.Info().Msg("✅ v3.3.0 Tontine scheduler initialized")

	escrowAutoReleaseSched := appscheduler.NewEscrowAutoReleaseScheduler(
		deliveryProofRepo,
		escrowRepo,
		postgresOrderRepo,
		tontineVoucherRepo,
		tontineGroupRepo,
		shopRepo,
		walletRepo,
		walletTxnRepo,
		platformRevenueRepo,
		creditWalletUC,
		txmanagerRepo,
		a.Logger.Logger,
	).WithUnitOfWork(txmanagerRepo).WithAccessTokenGeneratorWithSession(utils.GenerateAccessTokenWithSession)

	a.Logger.Info().Msg("✅ v4.7.0 Escrow auto-release scheduler initialized with atomic transactions")

	installmentAutoReleaseSched := appscheduler.NewInstallmentAutoReleaseScheduler(
		postgresOrderRepo,
		orderInstallmentRepo,
		disputeRepo,
		releaseEscrowFundsUC,
		notifService,
		a.Logger.Logger,
	)
	a.Logger.Info().Msg("✅ v5.2.0 Installment auto-release scheduler initialized (with notifications)")

	walletGraceExpirySched := appscheduler.NewWalletGraceExpiryScheduler(
		a.DB,
		walletRepo,
		freezeRepo,
		notifService,
		a.Logger.Logger,
	)
	a.Logger.Info().Msg("✅ P2.2 Wallet grace expiry scheduler initialized")

	freezeJobUC := freezejobusecase.NewFreezeJobUsecase(
		platformSettingsRepo,
		walletRepo,
		walletGraceExpirySched,
	)
	freezeJobHandler := freezejobhandler.NewFreezeJobHandler(freezeJobUC)
	a.Logger.Info().Msg("✅ P2.3 Freeze job usecase & handler initialized")

	// 🆕 PR-1 FIX : Ajout de txmanagerRepo pour l'atomicité de la compensation
	compensationPendingSched := appscheduler.NewCompensationPendingScheduler(
		a.DB,
		withdrawalRepo,
		creditWalletUC,
		txmanagerRepo, // 🆕 PR-1 FIX : Transaction Manager pour atomicité
		notifService,
		a.Logger.Logger,
	).WithUnitOfWork(txmanagerRepo).WithAccessTokenGeneratorWithSession(utils.GenerateAccessTokenWithSession)
	a.Logger.Info().Msg("✅ P0-A Compensation pending scheduler initialized (with atomic transaction support)")

	withdrawalReconcilSched := appscheduler.NewWithdrawalReconciliationScheduler(
		withdrawalRepo,
		notifService,
		a.Logger.Logger,
	)
	a.Logger.Info().Msg("✅ P1 Withdrawal reconciliation scheduler initialized")

	// 🆕 PR-3 : Webhook Recovery Scheduler
	webhookRecoverySched := appscheduler.NewWebhookRecoveryScheduler(
		a.DB,
		paymentRepo,
		processWebhookUC,
		a.Logger.Logger,
	)
	a.Logger.Info().Msg("✅ PR-3 Webhook recovery scheduler initialized")

	refreshHandler := refreshhandler.NewRefreshHandler(refreshUsecase)

	productHandler := productHandler.NewProductHandler(
		postgreProductRepo,
		txmanagerRepo,
	)

	// 🆕 PR-111 : Refund Recovery Scheduler
	refundRecoverySched := appscheduler.NewRefundRecoveryScheduler(
		a.DB,
		paymentRepo,
		paymentRegistry, // ✅ Ajout du registry
		a.Logger.Logger,
	)
	a.Logger.Info().Msg("✅ PR-111 Refund recovery scheduler initialized")

	customerHandler := customerhandler.NewCustomerHandler(
		postgresCustomerRepo,
		postgresUserRepo,
		txmanagerRepo,
	)

	clientDashboardHandler := customerhandler.NewCustomerDashboardHandler(getDashboardUC, postgresCustomerRepo)

	orderHandler := ordershandler.NewOrderHandler(
		a.DB,
		txmanagerRepo,
		postgresOrderRepo,
		postgreProductRepo,
		postgresCustomerRepo,
		postgresOrderItem,
		codProofRepo,
	)

	cashOrderHandler := ordershandler.NewCashOrderHandler(
		acceptOrderUC,
		rejectOrderUC,
		outForDeliveryUC,
		deliverOrderUC,
		cancelOrderUC,
	)

	syncOrderHandler := ordershandler.NewSyncOrderHandler(syncOrderPaymentUC)

	var loginRateLimiter service.LoginRateLimiter
	if utils.Rdb != nil {
		if err := utils.Rdb.Ping(context.Background()).Err(); err == nil {
			loginRateLimiter = ratelimit.NewLoginRateLimiterRedis(utils.Rdb)
			a.Logger.Info().Msg("✅ v4.4.21 Login rate limiter initialisé (Redis)")
		}
	}
	if loginRateLimiter == nil {
		loginRateLimiter = ratelimit.NewLoginRateLimiterMemory()
		a.Logger.Warn().Msg("⚠️ v4.4.21 Login rate limiter initialisé (mémoire - fallback)")
	}

	userHandler := userhandler.NewUserHandler(
		postgresUserRepo,
		userSessionRepo,
		loginRateLimiter,
		a.Logger.WithComponent("user_handler"),
	)

	shopHandler := shophandler.NewShopHandler(
		createShopUsecase,
		listShopsUsecase,
		updateShopUsecase,
	)

	paymentSettingsHandler := shophandler.NewPaymentSettingsHandler(configurePaymentUC)
	tontineSettingsHandler := shophandler.NewTontineSettingsHandler(configureTontineUC, shopRepo)

	paymentHandler := paymenthandler.NewPaymentHandler(
		initiatePaymentUC,
		checkPaymentStatusUC,
		listPaymentsUC,
		refundPaymentUC,
		completePaymentUC,
	)

	// 🆕 PR-133 : Admin Webhook Handler
	adminWebhookHandler := paymenthandler.NewAdminWebhookHandler(paymentRepo, a.DB)
	refundFinancialReviewHandler := paymenthandler.NewAdminRefundFinancialReviewHandler(
		paymentusecase.NewRefundFinancialReviewUsecase(paymentpostgres.NewRefundFinancialReviewPostgres(a.DB)),
	)

	webhookHandler := paymenthandler.NewWebhookHandler(
		processWebhookUC,
		processPayoutWebhookUC,
		paymentRegistry,
	)

	withdrawalHandler := withdrawalhandler.NewWithdrawalHandler(
		createWithdrawalUC,
		listWithdrawalsUC,
		debitWalletUC,
	)

	tontineHandler := tontinehandler.NewTontineHandler(
		createTontineGroupUC,
		joinTontineGroupUC,
		payCycleUC,
		listCustomerPaymentsUC,
		syncTontinePaymentUC,
		redeemTontineVoucherUC,
		tontineVoucherRepo,
		postgresCustomerRepo,
	)

	kycHandler := customerhandler.NewKYCHandler(
		uploadKYCUC,
		getKYCStatusUC,
		reviewKYCUC,
		listPendingKYCUC,
		postgresCustomerRepo,
	)

	a.Logger.Info().Msg("✅ Tontine and KYC handlers initialized")

	notificationHandler := notificationhandler.NewNotificationHandler(notifRepo)
	a.Logger.Info().Msg("✅ v5.4.0 Notification handler initialized")

	walletHandler := wallethandler.NewWalletHandler(debitWalletUC)

	adminCODDashboardUC := codusecase.NewGetAdminCODDashboardUsecase(codProofRepo)

	codHandler := codhandler.NewCODHandler(
		submitClientProofUC,
		submitMerchantProofUC,
		collectCommissionUC,
		adminCODDashboardUC,
		codProofRepo,
	)

	merchantOverviewHandler := merchanthandler.NewMerchantOverviewHandler(getMerchantOverviewUC)

	schedulerHandler := schedulerhandler.NewSchedulerHandler(
		commissionSched,
		batchRepo,
		escrowAutoReleaseSched,
		deliveryProofRepo,
		compensationPendingSched,
	)

	commissionRateHandler := commissionratehandler.NewCommissionRateHandler(
		rateRepo,
		onlinePaymentSched,
		tontineSched,
	)

	merchantKYCHandler := merchantkyhandler.NewMerchantKYCHandler(
		submitMerchantKYCUC,
		reviewMerchantKYCUC,
		listPendingMerchantKYCUC,
		getMerchantKYCStatusUC,
	)

	adminShopHandler := adminshophandler.NewAdminShopHandler(
		adminListShopsUC,
		adminGetShopDetailsUC,
		adminGetShopHealthUC,
		adminSuspendShopUC,
		adminActivateShopUC,
	)

	collaboratorHandler := collaboratorhandler.NewCollaboratorHandler(
		invitePlatformUC,
		inviteShopUC,
		acceptInvitationUC,
		listCollabsUC,
		updateRoleUC,
		removeCollabUC,
	)

	twoFAHandler := twofahandler.NewTwoFAHandler(
		setup2FAUC,
		verifyEnable2FAUC,
		disable2FAUC,
		getStatus2FAUC,
		regenerateCodesUC,
	)

	sessionHandler := sessionhandler.NewSessionHandler(
		listSessionsUC,
		revokeSessionUC,
		revokeAllSessionsUC,
		getSessionStatsUC,
		cleanupSessionsUC,
	)

	apiKeyHandler := apikeyhandler.NewAPIKeyHandler(
		createAPIKeyUC,
		listAPIKeysUC,
		revokeAPIKeyUC,
		revokeAllAPIKeysUC,
		getAPIKeyStatsUC,
	)

	disputeHandler := disputehandler.NewDisputeHandler(
		openDisputeUC,
		resolveDisputeUC,
		adminDisputeUC,
		disputeRepo,
	)

	deliveryProofHandler := deliveryproofhandler.NewDeliveryProofHandler(
		submitShippingUC,
		submitTontineShippingUC,
		submitDeliveryUC,
		submitTontineDeliveryUC,
	)

	adminDeliveryZoneHandler := deliveryzonehandler.NewAdminDeliveryZoneHandler(adminDeliveryZoneUC)

	var wsHandler *handlers.WSHandler
	if wsHub != nil {
		wsHandler = handlers.NewWSHandler(wsHub)
	}

	uploadStorage, err := storageinfra.NewFileStorage("./uploads")
	if err != nil {
		a.Logger.Error().Err(err).Msg("❌ Failed to initialize file storage")
	} else {
		a.Logger.Info().Str("base_path", "./uploads").Msg("✅ v4.9.0 File storage initialized")
	}

	uploadFileUC := uploadusecase.NewUploadFileUsecase(uploadStorage, uploadTokenRepo)
	uploadHandler := uploadhandler.NewUploadHandler(uploadFileUC)

	fileSecretKey := os.Getenv("FILE_SIGNING_SECRET")

	if fileSecretKey == "" {
		if os.Getenv("APP_ENV") == "production" || os.Getenv("APP_ENV") == "prod" {
			a.Logger.Fatal().Msg("❌ FATAL: FILE_SIGNING_SECRET is required in production environment. Refusing to start with default dev secret.")
		}
		// ✅ CORRECTION GOSEC : Le commentaire #nosec doit être sur la même ligne que l'assignation
		fileSecretKey = "dev-secret-key-change-in-production-32chars" // #nosec G101
		a.Logger.Warn().Msg("⚠️ FILE_SIGNING_SECRET not set, using default (DEV ONLY - DO NOT USE IN PRODUCTION)")
	} else {
		a.Logger.Info().Msg("✅ v4.10.0 File signing secret initialized")
	}

	downloadFileUC := fileusecase.NewDownloadFileUsecase(uploadStorage, fileSecretKey)
	fileHandler := filehandler.NewFileHandler(downloadFileUC, uploadStorage, fileSecretKey)
	a.Logger.Info().Msg("✅ v4.10.0 File download handler initialized")

	a.Logger.Info().Msg("✅ v5.2.0 handlers initialized (websocket, wallet, cod, scheduler, commission_rate, merchant_kyc, admin_shop, collaborator, 2fa, sessions, api_keys, merchant_overview, public_products, dispute, delivery_proof, sync_order, file_download, installments, delivery_zones, reliability_score, freeze_job)")

	authMiddlewareWithSession := middleware.NewAuthMiddleware(middleware.AuthMiddlewareConfig{
		SessionRepo: userSessionRepo,
	})

	r.Use(middl.PrometheusMiddleware)

	r.Get("/health/live", hh.Live)
	r.Get("/health/ready", hh.Ready)

	r.Post("/auth/refresh", middl.ErrorHandler(refreshHandler.Refresh))
	r.Post("/register", middl.ErrorHandler(userHandler.Register))
	r.Post("/login", middl.ErrorHandler(userHandler.Login))

	r.With(authMiddlewareWithSession).
		Post("/logout", middl.ErrorHandler(userHandler.Logout))

	r.Get("/help", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("Goshop API est en ligne !"))
	})

	r.Get("/api/public/products", middl.ErrorHandler(publicProductHandler.GetPublicProducts))

	r.Handle("/metrics", promhttp.Handler())
	r.Get("/swagger/*", httpSwagger.Handler())

	r.Post("/webhooks/{provider}", middl.ErrorHandler(webhookHandler.HandleWebhook))

	r.With(middl.APIKeyAuth(middl.APIKeyAuthConfig{
		APIKeyRepo:    apiKeyRepo,
		RequiredScope: entity.ScopeReadProducts,
	})).Get("/v1/public/products", func(w http.ResponseWriter, r *http.Request) {
		utils.WriteJSON(w, http.StatusOK, map[string]interface{}{
			"success":  true,
			"message":  "API Key authentifiée avec succès",
			"scope":    "read:products",
			"endpoint": "/v1/public/products",
		})
	})

	r.With(middl.APIKeyAuth(middl.APIKeyAuthConfig{
		APIKeyRepo:    apiKeyRepo,
		RequiredScope: entity.ScopeReadShops,
	})).Get("/v1/public/shops", func(w http.ResponseWriter, r *http.Request) {
		utils.WriteJSON(w, http.StatusOK, map[string]interface{}{
			"success":  true,
			"message":  "API Key authentifiée avec succès",
			"scope":    "read:shops",
			"endpoint": "/v1/public/shops",
		})
	})

	r.Route("/api/collaborators/invitations", func(r chi.Router) {
		r.Use(middl.RateLimiter)
		collaboratorHandler.RegisterPublicRoutes(r)
	})

	r.With(authMiddlewareWithSession).
		Get("/auth/me", middl.ErrorHandler(userHandler.Me))

	if wsHandler != nil {
		r.With(authMiddlewareWithSession).
			Get("/ws/notifications", wsHandler.HandleNotifications)
	}

	r.Route("/api", func(r chi.Router) {
		r.Use(authMiddlewareWithSession)

		// Apply to opted-in financial mutation routes only, after tenant and permission checks.
		financialIdempotency := middl.IdempotencyMiddleware(middl.IdempotencyConfig{
			IdempotencyRepo: idempotencyRepo,
			TTL:             24 * time.Hour,
		})

		r.Route("/reports", func(r chi.Router) {
			r.Group(func(r chi.Router) {
				r.Use(middl.RequireRoles("super_admin", "admin"))
				r.Get("/platform/balance", adminFinanceHandler.GetBalance)
				r.Get("/platform/commissions", adminFinanceHandler.ListCommissions)
				r.Get("/platform/commissions/export", adminFinanceHandler.ExportCommissionsCSV)
			})

			r.Group(func(r chi.Router) {
				r.Use(middl.TenantResolver(shopRepo, shopCollabRepo, a.Logger.Logger))
				r.Use(middl.RequireShopAccess(shopCollabRepo))
				r.With(middl.RequireShopPermission(shopCollabRepo, middl.ShopPermissionViewReports)).Get("/merchant/statement", merchantReportHandler.GetStatement)
				r.With(middl.RequireShopPermission(shopCollabRepo, middl.ShopPermissionViewReports)).Get("/merchant/statement/export", merchantReportHandler.ExportStatementCSV)
			})
		})

		r.Route("/shops", func(r chi.Router) {
			r.Post("/", middl.ErrorHandler(shopHandler.CreateShop))
			r.Get("/", middl.ErrorHandler(shopHandler.ListShops))
			r.Put("/{id}", middl.ErrorHandler(shopHandler.UpdateShop))

			r.Get("/{id}/payment-settings", middl.ErrorHandler(paymentSettingsHandler.GetPaymentSettings))
			r.Put("/{id}/payment-settings", middl.ErrorHandler(paymentSettingsHandler.UpdatePaymentSettings))

			r.Get("/{id}/tontine-settings", middl.ErrorHandler(tontineSettingsHandler.GetTontineSettings))
			r.Put("/{id}/tontine-settings", middl.ErrorHandler(tontineSettingsHandler.UpdateTontineSettings))
		})

		r.Group(func(r chi.Router) {
			r.Use(middl.TenantResolver(shopRepo, shopCollabRepo, a.Logger.Logger))
			r.Use(middl.RequireShopAccess(shopCollabRepo))

			r.Route("/products", func(r chi.Router) {
				r.Post("/", middl.ErrorHandler(productHandler.CreateProduct))
				r.Get("/", middl.ErrorHandler(productHandler.GetAllProducts))
				r.Get("/{id}", middl.ErrorHandler(productHandler.GetProductById))
				r.Put("/{id}", middl.ErrorHandler(productHandler.UpdateProduct))
				r.Delete("/{id}", middl.ErrorHandler(productHandler.DeleteProduct))
			})

			r.Route("/customers", func(r chi.Router) {
				r.Post("/", middl.ErrorHandler(customerHandler.CreateCustomerHandler))
				r.Get("/", middl.ErrorHandler(customerHandler.GetAllCustomersHandler))
				r.Get("/{id}", middl.ErrorHandler(customerHandler.GetCustomerByIdHandler))
				r.Put("/{id}", middl.ErrorHandler(customerHandler.UpdateCustomerHandler))
				r.Delete("/{id}", middl.ErrorHandler(customerHandler.DeleteCustomerHandler))

				r.Get("/{customer_id}/kyc/status", middl.ErrorHandler(kycHandler.GetKYCStatus))

				r.Get("/{customer_id}/reliability-score", middl.ErrorHandler(customerReliabilityHandler.GetCustomerScore))
			})

			r.Route("/orders", func(r chi.Router) {
				r.Get("/", middl.ErrorHandler(orderHandler.GetAllOrderHandler))
				r.With(middl.RequireShopPermission(shopCollabRepo, middl.ShopPermissionManageOrders), financialIdempotency).Post("/", middl.ErrorHandler(orderHandler.CreateOrderHandler))
				r.Get("/{id}", middl.ErrorHandler(orderHandler.GetOrderByIdHandler))
				r.With(middl.RequireShopPermission(shopCollabRepo, middl.ShopPermissionManageOrders), financialIdempotency).Post("/{id}/pay", middl.ErrorHandler(paymentHandler.InitiatePayment))
				r.With(middl.RequireShopPermission(shopCollabRepo, middl.ShopPermissionManageOrders), financialIdempotency).Post("/{id}/sync", middl.ErrorHandler(syncOrderHandler.SyncOrderPayment))
				r.With(middl.RequireShopPermission(shopCollabRepo, middl.ShopPermissionManageOrders), financialIdempotency).Post("/{id}/accept", middl.ErrorHandler(cashOrderHandler.AcceptOrder))
				r.With(middl.RequireShopPermission(shopCollabRepo, middl.ShopPermissionManageOrders), financialIdempotency).Post("/{id}/reject", middl.ErrorHandler(cashOrderHandler.RejectOrder))
				r.With(middl.RequireShopPermission(shopCollabRepo, middl.ShopPermissionManageOrders), financialIdempotency).Post("/{id}/out-for-delivery", middl.ErrorHandler(cashOrderHandler.OutForDelivery))
				r.With(middl.RequireShopPermission(shopCollabRepo, middl.ShopPermissionManageOrders), financialIdempotency).Post("/{id}/deliver", middl.ErrorHandler(cashOrderHandler.DeliverOrder))
				r.With(middl.RequireShopPermission(shopCollabRepo, middl.ShopPermissionManageOrders), financialIdempotency).Post("/{id}/cancel", middl.ErrorHandler(cashOrderHandler.CancelOrder))
			})

			r.Route("/payments", func(r chi.Router) {
				r.With(middl.RequireShopPermission(shopCollabRepo, middl.ShopPermissionViewPayments)).Get("/", middl.ErrorHandler(paymentHandler.ListPayments))
				r.With(middl.RequireShopPermission(shopCollabRepo, middl.ShopPermissionViewPayments)).Get("/{id}", middl.ErrorHandler(paymentHandler.GetPayment))
				r.With(middl.RequireShopOwner(), financialIdempotency).Post("/{id}/refund", middl.ErrorHandler(paymentHandler.RefundPayment))
				r.With(middl.RequireShopOwner()).Get("/{id}/refunds/{refund_id}", middl.ErrorHandler(paymentHandler.GetRefundRequest))
				r.With(middl.RequireShopOwner(), financialIdempotency).Post("/{id}/refunds/{refund_id}/cancel", middl.ErrorHandler(paymentHandler.CancelRefundRequest))
				r.With(middl.RequireShopPermission(shopCollabRepo, middl.ShopPermissionManageOrders), financialIdempotency).Post("/{id}/complete", middl.ErrorHandler(paymentHandler.CompletePayment))
			})

			r.Route("/withdrawals", func(r chi.Router) {
				r.With(middl.RequireShopPermission(shopCollabRepo, middl.ShopPermissionWithdraw), financialIdempotency).Post("/", middl.ErrorHandler(withdrawalHandler.CreateWithdrawal))
				r.With(middl.RequireShopPermission(shopCollabRepo, middl.ShopPermissionViewPayments)).Get("/", middl.ErrorHandler(withdrawalHandler.ListWithdrawals))
				r.With(middl.RequireShopPermission(shopCollabRepo, middl.ShopPermissionViewPayments)).Get("/{id}", middl.ErrorHandler(withdrawalHandler.GetWithdrawal))
			})

			r.Route("/merchant/kyc", func(r chi.Router) {
				r.Get("/pending", middl.ErrorHandler(kycHandler.ListPendingKYC))
				r.Post("/{customer_id}/review", middl.ErrorHandler(kycHandler.ReviewKYC))
				merchantKYCHandler.RegisterMerchantRoutes(r)
			})

			r.Route("/merchant-kyc", func(r chi.Router) {
				merchantKYCHandler.RegisterMerchantRoutes(r)
			})

			r.Route("/wallet", func(r chi.Router) {
				r.Use(middl.RequireShopPermission(shopCollabRepo, middl.ShopPermissionViewPayments))
				walletHandler.RegisterRoutes(r)
			})

			r.Route("/notifications", func(r chi.Router) {
				notificationHandler.RegisterRoutes(r)
			})

			r.Get("/tontine/vouchers", middl.ErrorHandler(tontineHandler.ListVouchers))
			r.With(middl.RequireShopPermission(shopCollabRepo, middl.ShopPermissionManageOrders), financialIdempotency).Post("/tontine/vouchers/redeem", middl.ErrorHandler(tontineHandler.RedeemVoucher))

			r.Route("/cod", func(r chi.Router) {
				codHandler.RegisterRoutes(r, shopCollabRepo, financialIdempotency)
			})

			installmentHandler.RegisterRoutes(r, shopCollabRepo, financialIdempotency)

			r.Route("/merchant", func(r chi.Router) {
				r.With(middl.RequireShopPermission(shopCollabRepo, middl.ShopPermissionViewReports)).Get("/overview", middl.ErrorHandler(merchantOverviewHandler.GetOverview))
			})

			r.Route("/delivery/proof", func(r chi.Router) {
				r.With(middl.RequireShopPermission(shopCollabRepo, middl.ShopPermissionManageOrders), financialIdempotency).Post("/shipping", deliveryProofHandler.SubmitShippingProof)
				r.With(middl.RequireShopPermission(shopCollabRepo, middl.ShopPermissionManageOrders), financialIdempotency).Post("/tontine-shipping", deliveryProofHandler.SubmitTontineShippingProof)
				r.With(middl.RequireShopPermission(shopCollabRepo, middl.ShopPermissionManageOrders), financialIdempotency).Post("/delivery", deliveryProofHandler.SubmitDeliveryProof)
				r.With(middl.RequireShopPermission(shopCollabRepo, middl.ShopPermissionManageOrders), financialIdempotency).Post("/tontine-delivery", deliveryProofHandler.SubmitTontineDeliveryProof)
			})

		})

		r.Group(func(r chi.Router) {
			r.Use(middl.TenantResolver(shopRepo, shopCollabRepo, a.Logger.Logger))
			r.Use(middl.RequireShopAccess(shopCollabRepo))

			r.Get("/client/dashboard", middl.ErrorHandler(clientDashboardHandler.GetDashboard))
			r.Post("/customers/kyc/upload", middl.ErrorHandler(kycHandler.UploadKYC))
			r.Post("/upload/kyc", middl.ErrorHandler(uploadHandler.UploadKYC))
			r.Route("/files", func(r chi.Router) {
				fileHandler.RegisterRoutes(r)
			})

			r.With(financialIdempotency).Post("/tontine/groups", middl.ErrorHandler(tontineHandler.CreateGroup))
			r.With(financialIdempotency).Post("/tontine/groups/join", middl.ErrorHandler(tontineHandler.JoinGroup))
			r.With(financialIdempotency).Post("/tontine/groups/{group_id}/pay", middl.ErrorHandler(tontineHandler.PayCycle))
			r.Get("/tontine/groups/{group_id}/payments", middl.ErrorHandler(tontineHandler.ListCustomerPayments))

			r.With(financialIdempotency).Post("/tontine/payments/sync", middl.ErrorHandler(tontineHandler.SyncPayment))
			r.Get("/tontine/vouchers", middl.ErrorHandler(tontineHandler.ListVouchers))

			r.With(financialIdempotency).Post("/orders/{id}/dispute", middl.ErrorHandler(disputeHandler.OpenDispute))
		})

		r.Route("/admin/scheduler", func(r chi.Router) {
			r.Use(middl.RequireRoles("super_admin", "admin"))
			r.Post("/trigger", middl.ErrorHandler(schedulerHandler.TriggerManualCollection))
			r.Get("/batches", middl.ErrorHandler(schedulerHandler.GetRecentBatches))
			r.Get("/batches/{id}", middl.ErrorHandler(schedulerHandler.GetBatchDetails))
			r.Get("/stats", middl.ErrorHandler(schedulerHandler.GetDailyStats))
			r.Post("/trigger-escrow-auto-release", middl.ErrorHandler(schedulerHandler.TriggerEscrowAutoRelease))
			r.Post("/force-auto-release/{order_id}", middl.ErrorHandler(schedulerHandler.ForceAutoRelease))
			r.Post("/trigger-compensation-pending", middl.ErrorHandler(schedulerHandler.TriggerCompensationPending))
		})

		r.Route("/admin/commission-rates", func(r chi.Router) {
			r.Use(middl.RequireRoles("super_admin", "admin"))
			r.Put("/", middl.ErrorHandler(commissionRateHandler.UpdateRate))
			r.Get("/", middl.ErrorHandler(commissionRateHandler.GetRates))
			r.Post("/trigger-online", middl.ErrorHandler(commissionRateHandler.TriggerOnlineCollection))
			r.Post("/trigger-tontine", middl.ErrorHandler(commissionRateHandler.TriggerTontineCollection))
		})

		r.Route("/admin/merchant-kyc", func(r chi.Router) {
			r.Use(middl.RequireRoles("super_admin", "admin"))
			merchantKYCHandler.RegisterAdminRoutes(r)
		})

		r.Route("/admin/shops", func(r chi.Router) {
			r.Use(middl.RequireRoles("super_admin", "admin"))
			adminShopHandler.RegisterRoutes(r)
		})

		r.Route("/admin/collaborators/platform", func(r chi.Router) {
			r.Use(middl.RequireRoles("super_admin", "admin"))
			collaboratorHandler.RegisterAdminPlatformRoutes(r)
		})

		r.Route("/shops/{shop_id}/collaborators", func(r chi.Router) {
			r.Use(middl.RequireRoles("merchant", "super_admin"))
			r.Use(middl.TenantResolver(shopRepo, shopCollabRepo, a.Logger.Logger))
			r.Use(middl.RequireShopAccess(shopCollabRepo))

			collaboratorHandler.RegisterShopRoutes(r)
		})

		r.Route("/admin/2fa", func(r chi.Router) {
			r.Use(middl.RequireRoles("super_admin", "admin"))
			twoFAHandler.RegisterRoutes(r)
		})

		r.Route("/admin/sessions", func(r chi.Router) {
			r.Use(middl.RequireRoles("super_admin", "admin"))
			sessionHandler.RegisterRoutes(r)
		})

		r.Route("/admin/api-keys", func(r chi.Router) {
			r.Use(middl.RequireRoles("super_admin", "admin"))
			apiKeyHandler.RegisterRoutes(r)
		})

		r.Route("/admin", func(r chi.Router) {
			r.Use(middl.RequireRoles("super_admin", "admin"))
			refundFinancialReviewHandler.RegisterRoutes(r)

			r.Get("/disputes", middl.ErrorHandler(disputeHandler.GetAllDisputes))
			r.Get("/disputes/{id}", middl.ErrorHandler(disputeHandler.GetDisputeByID))
			r.Post("/disputes/{id}/resolve", middl.ErrorHandler(disputeHandler.ResolveDispute))
			r.Post("/disputes/{id}/merchant-fault-refund", middl.ErrorHandler(disputeHandler.AdjudicateMerchantFaultRefund))
			r.Get("/disputes/{id}/merchant-fault-refund", middl.ErrorHandler(disputeHandler.GetMerchantFaultRefundAdjudication))
			r.Post("/orders/{id}/dispute/resolve", middl.ErrorHandler(disputeHandler.ResolveOrderByDispute))

			r.Route("/delivery-zones", func(r chi.Router) {
				r.Post("/", middl.ErrorHandler(adminDeliveryZoneHandler.CreateZone))
				r.Get("/", middl.ErrorHandler(adminDeliveryZoneHandler.ListZones))
				r.Put("/{id}", middl.ErrorHandler(adminDeliveryZoneHandler.UpdateZone))
				r.Delete("/{id}", middl.ErrorHandler(adminDeliveryZoneHandler.DeleteZone))
				r.Get("/cod/commissions/dashboard", middl.ErrorHandler(codHandler.GetAdminCODDashboard))
			})

			r.Route("/freeze-job", func(r chi.Router) {
				r.Group(func(r chi.Router) {
					r.Use(middl.RequireRoles("super_admin"))
					r.Get("/", middl.ErrorHandler(freezeJobHandler.GetConfig))
					r.Put("/", middl.ErrorHandler(freezeJobHandler.UpdateConfig))
				})

				r.Group(func(r chi.Router) {
					r.Use(middl.RequireRoles("super_admin", "admin"))
					r.Post("/run", middl.ErrorHandler(freezeJobHandler.RunJob))
				})
			})

			r.Get("/wallets/grace-expired", middl.ErrorHandler(freezeJobHandler.ListGraceExpired))

			// ============ 🆕 PR-H : RECONCILIATION ROUTES ============
			r.Route("/reconciliation", func(r chi.Router) {
				r.Get("/global", reconciliationHandler.GetGlobalReconciliation)
				r.Get("/shops/{shop_id}", reconciliationHandler.GetShopReconciliation)
			})

			// 🆕 PR-133 : Admin requeue of dead-lettered webhooks
			r.Post("/webhooks/requeue", middl.ErrorHandler(adminWebhookHandler.RequeueDeadLetterWebhook))
		}) // ✅ CORRECTION : Fermeture de r.Route("/admin", ...)
	}) // ✅ CORRECTION : Fermeture de r.Route("/api", ...)

	paymentReconcilSched := appscheduler.NewPaymentReconciliationScheduler(
		paymentRepo,
		shopRepo,
		&paymentStatusCheckerAdapter{uc: checkPaymentStatusUC},
		a.Logger.Logger,
	)
	paymentReconcilSchedule := os.Getenv("PAYMENT_RECONCIL_SCHEDULE")
	if paymentReconcilSchedule == "" {
		paymentReconcilSchedule = "*/5 * * * *"
	}

	cronSchedule := os.Getenv("COMMISSION_SCHEDULE")
	if cronSchedule == "" {
		cronSchedule = "0 2 * * *"
	}

	onlinePaymentSchedule := os.Getenv("ONLINE_PAYMENT_SCHEDULE")
	if onlinePaymentSchedule == "" {
		onlinePaymentSchedule = "0 */1 * * *"
	}

	tontineSchedule := os.Getenv("TONTINE_SCHEDULE")
	if tontineSchedule == "" {
		tontineSchedule = "*/30 * * * *"
	}

	escrowAutoReleaseSchedule := os.Getenv("ESCROW_AUTO_RELEASE_SCHEDULE")
	if escrowAutoReleaseSchedule == "" {
		escrowAutoReleaseSchedule = "0 */6 * * *"
	}

	installmentSchedule := os.Getenv("INSTALLMENT_RELEASE_SCHEDULE")
	if installmentSchedule == "" {
		installmentSchedule = "0 */6 * * *"
	}

	walletGraceExpirySchedule := os.Getenv("WALLET_GRACE_EXPIRY_SCHEDULE")
	if walletGraceExpirySchedule == "" {
		walletGraceExpirySchedule = "0 */6 * * *"
	}

	compensationPendingSchedule := os.Getenv("COMPENSATION_PENDING_SCHEDULE")
	if compensationPendingSchedule == "" {
		compensationPendingSchedule = "*/5 * * * *"
	}

	withdrawalReconcilSchedule := os.Getenv("WITHDRAWAL_RECONCILIATION_SCHEDULE")
	if withdrawalReconcilSchedule == "" {
		withdrawalReconcilSchedule = "*/10 * * * *"
	}

	notifRetrySchedule := os.Getenv("NOTIFICATION_RETRY_SCHEDULE")
	if notifRetrySchedule == "" {
		notifRetrySchedule = "*/15 * * * *"
	}

	refundRecoverySchedule := os.Getenv("REFUND_RECOVERY_SCHEDULE")
	if refundRecoverySchedule == "" {
		refundRecoverySchedule = "*/15 * * * *"
	}

	// 🆕 PR-3 : Configuration du planning de récupération des webhooks
	webhookRecoverySchedule := os.Getenv("WEBHOOK_RECOVERY_SCHEDULE")
	if webhookRecoverySchedule == "" {
		webhookRecoverySchedule = "*/10 * * * *" // Toutes les 10 minutes par défaut
	}

	notificationRetrySched := appscheduler.NewNotificationRetryScheduler(
		failedNotifRepo,
		notifService,
		a.Logger.Logger,
	)

	a.Scheduler = infscheduler.NewCronScheduler(
		commissionSched,
		onlinePaymentSched,
		tontineSched,
		escrowAutoReleaseSched,
		installmentAutoReleaseSched,
		walletGraceExpirySched,
		compensationPendingSched,
		withdrawalReconcilSched,
		notificationRetrySched,
		paymentReconcilSched,
		webhookRecoverySched, // 🆕 PR-3
		refundRecoverySched,  // 🆕 PR-111
		a.Logger.Logger,
		cronSchedule,
		onlinePaymentSchedule,
		tontineSchedule,
		escrowAutoReleaseSchedule,
		installmentSchedule,
		walletGraceExpirySchedule,
		compensationPendingSchedule,
		withdrawalReconcilSchedule,
		notifRetrySchedule,
		paymentReconcilSchedule,
		webhookRecoverySchedule, // 🆕 PR-3
		refundRecoverySchedule,  // 🆕 PR-111
	)

	if err := a.Scheduler.Start(); err != nil {
		a.Logger.Error().Err(err).Msg("Failed to start scheduler")
	} else {
		a.Logger.Info().
			Str("cod_schedule", cronSchedule).
			Str("online_payment_schedule", onlinePaymentSchedule).
			Str("tontine_schedule", tontineSchedule).
			Str("escrow_auto_release_schedule", escrowAutoReleaseSchedule).
			Str("installment_schedule", installmentSchedule).
			Str("wallet_grace_expiry_schedule", walletGraceExpirySchedule).
			Str("compensation_pending_schedule", compensationPendingSchedule).
			Str("withdrawal_reconcil_schedule", withdrawalReconcilSchedule).
			Str("notification_retry_schedule", notifRetrySchedule).
			Str("payment_reconcil_schedule", paymentReconcilSchedule).
			Str("webhook_recovery_schedule", webhookRecoverySchedule). // 🆕 PR-3
			Str("refund_recovery_schedule", refundRecoverySchedule).
			Msg("All schedulers started successfully")
	}

	a.Router = r

	duration := time.Since(startTime)
	a.Logger.Info().
		Dur("setup_duration_ms", duration).
		Msg("✅ Router configuré avec succès (v5.2.0: Customer Reliability Score integrated + P2.3 Freeze Job API + PR6 Notification Retry + PR4 Payment Reconciliation + PR-H Financial Reconciliation + PR-3 Webhook Recovery + PR-133 Admin Webhook Requeue)")
}

func maskEmail(email string) string {
	parts := strings.Split(email, "@")
	if len(parts) != 2 {
		return "***@***"
	}
	localPart := parts[0]
	domain := parts[1]
	if len(localPart) <= 2 {
		return localPart[:1] + "***@" + domain
	} else if len(localPart) <= 4 {
		return localPart[:2] + "***@" + domain
	}
	return localPart[:3] + "***@" + domain
}

func determineLogLevel(status int, duration time.Duration) zerolog.Level {
	switch {
	case status >= 500:
		return zerolog.ErrorLevel
	case status >= 400:
		return zerolog.WarnLevel
	case duration > 1*time.Second:
		return zerolog.WarnLevel
	default:
		return zerolog.InfoLevel
	}
}

func slowRequestWarning(duration time.Duration) string {
	if duration > 2*time.Second {
		return "slow_request"
	}
	return ""
}

type responseWriter struct {
	http.ResponseWriter
	statusCode int
	bodySize   int
}

func (rw *responseWriter) WriteHeader(code int) {
	rw.statusCode = code
	rw.ResponseWriter.WriteHeader(code)
}

func (rw *responseWriter) Write(b []byte) (int, error) {
	n, err := rw.ResponseWriter.Write(b)
	rw.bodySize += n
	return n, err
}

func (a *App) Handler() http.Handler {
	return a.Router
}

func NewRouter(db *sql.DB) http.Handler {
	loggingConfig := setupLogging.Config{
		Environment: "test",
		ServiceName: "goshop-api-test",
		Version:     "5.2.0",
		LogLevel:    "warn",
	}
	logger := setupLogging.NewLogger(loggingConfig)
	app := NewApp(db, logger)
	return app.Router
}

type paymentStatusCheckerAdapter struct {
	uc *paymentusecase.CheckPaymentStatusUsecase
}

func (a *paymentStatusCheckerAdapter) Execute(ctx context.Context, paymentID string) (interface{}, error) {
	return a.uc.Execute(ctx, paymentID)
}
