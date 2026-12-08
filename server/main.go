package main

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"time"
	_ "time/tzdata"

	"github.com/enjoys-in/enjoys-voice/api/internal/audio"
	"github.com/enjoys-in/enjoys-voice/api/internal/cache"
	"github.com/enjoys-in/enjoys-voice/api/internal/cloudtrunk"
	"github.com/enjoys-in/enjoys-voice/api/internal/config"
	"github.com/enjoys-in/enjoys-voice/api/internal/database"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/acd"
	"github.com/enjoys-in/enjoys-voice/api/internal/engine/tts"
	"github.com/enjoys-in/enjoys-voice/api/internal/handler"
	"github.com/enjoys-in/enjoys-voice/api/internal/middleware"
	"github.com/enjoys-in/enjoys-voice/api/internal/models"
	"github.com/enjoys-in/enjoys-voice/api/internal/repository"
	"github.com/enjoys-in/enjoys-voice/api/internal/router"
	"github.com/enjoys-in/enjoys-voice/api/internal/service"
	"github.com/enjoys-in/enjoys-voice/api/internal/sipsecret"
	"github.com/enjoys-in/enjoys-voice/api/internal/smsrelay"
	"github.com/enjoys-in/enjoys-voice/api/internal/token"
	"github.com/enjoys-in/enjoys-voice/api/internal/twilio"
	"github.com/enjoys-in/enjoys-voice/api/internal/whatsapp"
	"github.com/gin-gonic/gin"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func main() {
	cfg := config.Load()

	// ─── Database ────────────────────────────────────────
	db, err := gorm.Open(postgres.Open(cfg.DatabaseURL), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Warn),
	})
	if err != nil {
		log.Fatalf("Failed to connect to database: %v", err)
	}

	// Auto-migrate
	if err := db.AutoMigrate(
		&models.User{},
		&models.UserSettings{},
		&models.CallRecord{},
		&models.BlockedNumber{},
		&models.ForwardingRule{},
		&models.Sound{},
		&models.Recording{},
		&models.Voicemail{},
		&models.IvrFlow{},
		&models.AuditLog{},
		&models.SystemSettings{},
		&models.RatePlan{},
		&models.Rate{},
		&models.UserRateOverride{},
		&models.UserBalance{},
		&models.BalanceTxn{},
		&models.Trunk{},
		&models.APIKey{},
		&models.Connector{},
		&models.Contact{},
		&models.RoutingRule{},
		&models.Webhook{},
		&models.AiAgent{},
		&models.EdgeDevice{},
		&models.EdgeCDR{},
		&models.CallTranscript{},
		&models.CallQueue{},
		&models.CallQueueMember{},
		&models.QueueCall{},
		&models.RingGroup{},
		&models.FollowMe{},
		&models.BlockedCaller{},
		&models.ScheduledConference{},
		&models.ConferenceRecording{},
	); err != nil {
		log.Fatalf("Failed to migrate: %v", err)
	}

	// Apply SQL migrations (seed data) — idempotent, safe on every startup.
	if err := database.RunSQLMigrations(db, cfg.MigrationsDir); err != nil {
		log.Fatalf("Failed to run SQL migrations: %v", err)
	}

	// ─── Cache (Valkey) ──────────────────────────────────
	valkey, err := cache.NewValkeyCache(cfg.ValkeyURL, cfg.ValkeyAddr, cfg.ValkeyUser, cfg.ValkeyPass, cfg.ValkeyDB)
	if err != nil {
		log.Fatalf("Failed to connect to Valkey: %v", err)
	}
	log.Println("Connected to Valkey at", cfg.ValkeyAddr)

	// ─── Repositories ────────────────────────────────────
	userRepo := repository.NewUserRepository(db)
	settingsRepo := repository.NewSettingsRepository(db)
	callRepo := repository.NewCallRepository(db)
	blockRepo := repository.NewBlockRepository(db)
	fwdRepo := repository.NewForwardingRepository(db)
	soundRepo := repository.NewSoundRepository(db)
	recordingRepo := repository.NewRecordingRepository(db)
	ivrRepo := repository.NewIvrFlowRepository(db)
	auditRepo := repository.NewAuditRepository(db)
	vmRepo := repository.NewVoicemailRepository(db)
	systemSettingsRepo := repository.NewSystemSettingsRepository(db)
	rateRepo := repository.NewRateRepository(db)
	balanceRepo := repository.NewBalanceRepository(db)
	trunkRepo := repository.NewTrunkRepository(db)
	apiKeyRepo := repository.NewAPIKeyRepository(db)
	connectorRepo := repository.NewConnectorRepository(db)
	scheduleRepo := repository.NewScheduleRepository(db)
	contactRepo := repository.NewContactRepository(db)
	routingRuleRepo := repository.NewRoutingRuleRepository(db)
	webhookRepo := repository.NewWebhookRepository(db)
	aiAgentRepo := repository.NewAiAgentRepository(db)
	edgeRepo := repository.NewEdgeRepository(db)
	transcriptRepo := repository.NewTranscriptRepository(db)

	// ─── Audio ───────────────────────────────────────────
	// ffmpeg-backed transcoder for normalizing IVR sound uploads to the
	// FreeSWITCH-canonical WAV. Disabled gracefully when no ffmpeg is present.
	transcoder := audio.NewTranscoder(cfg.FFmpegPath)

	// ─── TTS ─────────────────────────────────────────────
	ttsDir := filepath.Join(cfg.IvrDir, "tts")
	t := cfg.Tts
	ttsSvc := service.NewTtsService(tts.Config{
		KokoroURL: t.KokoroURL, KokoroModel: t.KokoroModel, Timeout: t.Timeout,
		DeepgramKey: t.DeepgramKey, SarvamKey: t.SarvamKey,
		SpeechmaticsKey: t.SpeechmaticsKey, SpeechmaticsURL: t.SpeechmaticsURL, SpeechmaticsRate: t.SpeechmaticsRate,
		CartesiaKey: t.CartesiaKey, CartesiaVersion: t.CartesiaVersion, CartesiaModel: t.CartesiaModel,
	}, t.Provider, t.Voice, transcoder, valkey, ttsDir)
	ttsSvc.StartJanitor(context.Background(), time.Hour)

	// ─── Services ────────────────────────────────────────
	authSvc := service.NewAuthService(userRepo, settingsRepo, valkey)
	userSvc := service.NewUserService(userRepo, settingsRepo, blockRepo, fwdRepo, soundRepo, valkey)
	settingsSvc := service.NewSettingsService(settingsRepo, userRepo, valkey)
	callSvc := service.NewCallService(callRepo)
	blockSvc := service.NewBlockService(blockRepo, userRepo, valkey)
	fwdSvc := service.NewForwardingService(fwdRepo, userRepo, valkey)
	soundSvc := service.NewSoundService(soundRepo, userRepo, valkey, cfg.IvrDir)
	recordingSvc := service.NewRecordingService(recordingRepo)
	ivrSvc := service.NewIvrService(ivrRepo, valkey, ttsSvc)
	auditSvc := service.NewAuditService(auditRepo)
	vmSvc := service.NewVoicemailService(vmRepo)
	systemSettingsSvc := service.NewSystemSettingsService(systemSettingsRepo)
	rateSvc := service.NewRateService(rateRepo)
	balanceSvc := service.NewBalanceService(balanceRepo, cfg.Billing.Currency, cfg.Billing.PrepaidEnabled)
	trunkSvc := service.NewTrunkService(trunkRepo)
	apiKeySvc := service.NewAPIKeyService(apiKeyRepo)
	connectorSvc := service.NewConnectorService(connectorRepo)
	scheduleSvc := service.NewScheduleService(scheduleRepo)
	contactSvc := service.NewContactService(contactRepo)
	routingRuleSvc := service.NewRoutingRuleService(routingRuleRepo)
	callQueueSvc := service.NewCallQueueService(repository.NewCallQueueRepository(db), valkey)
	if n, err := callQueueSvc.Seed(context.Background(), acd.ParseQueues(os.Getenv("QUEUES"))); err != nil {
		log.Printf("Queue seed from QUEUES failed: %v", err)
	} else if n > 0 {
		log.Printf("Imported %d call queues from QUEUES", n)
	}
	webhookSvc := service.NewWebhookService(webhookRepo)
	aiAgentSvc := service.NewAiAgentService(aiAgentRepo)
	edgeSvc := service.NewEdgeService(edgeRepo)
	transcriptSvc := service.NewTranscriptService(transcriptRepo, callRepo)
	// Twilio client powers provider-native (BYON) caller-ID verification and OTP
	// SMS delivery. With no credentials configured it stays disabled and the
	// dependent endpoints return 503.
	twilioClient := twilio.NewClient(cfg.Twilio.AccountSID, cfg.Twilio.AuthToken, cfg.Twilio.SMSFrom)
	callerIDSvc := service.NewCallerIDService(settingsRepo, userRepo, twilioClient, valkey, cfg.CallerIDVerifyTTL)
	// OTP service: SMS one-time passwords for mobile-verified signup and
	// passwordless login. Reuses authSvc so signup-via-OTP shares account creation.
	// Codes go out on WhatsApp first, then SMS: +91 through the paired Android
	// phone when it is connected, everything else through Twilio.
	smsRelay := smsrelay.NewHub(cfg.SMSRelayToken, 30*time.Second)
	smsSender := service.NewFallbackSender(
		whatsapp.NewClient(cfg.WhatsApp.URL, cfg.WhatsApp.APIKey),
		service.NewSMSRouter(smsRelay, twilioClient),
	)
	otpSvc := service.NewOTPService(authSvc, userRepo, smsSender, valkey, cfg.OTPDevEcho, cfg.OTPDailyLimit)

	// ─── Tokens ──────────────────────────────────────────
	tokenMgr := token.NewManager(cfg.JWTSecret, cfg.JWTIssuer, cfg.AccessTTL, cfg.RefreshTTL)

	// ─── Handlers ────────────────────────────────────────
	cloudTrunks, err := cloudtrunk.FromConfig(cfg.CloudTrunks)
	if err != nil {
		log.Fatalf("Cloud trunks: %v", err)
	}
	conf := newConferences(cfg, db)
	handlers := &router.Handlers{
		Auth:           handler.NewAuthHandler(authSvc, otpSvc, tokenMgr, cfg.Sip, cfg.Cookie),
		User:           handler.NewUserHandler(userSvc),
		Settings:       handler.NewSettingsHandler(settingsSvc),
		Call:           handler.NewCallHandler(callSvc),
		Block:          handler.NewBlockHandler(blockSvc),
		Forwarding:     handler.NewForwardingHandler(fwdSvc),
		Sound:          handler.NewSoundHandler(soundSvc, cfg.UploadDir, cfg.IvrDir, transcoder),
		Ivr:            handler.NewIvrHandler(ivrSvc),
		Audit:          handler.NewAuditHandler(auditSvc),
		Voicemail:      handler.NewVoicemailHandler(vmSvc, cfg.VoicemailDir),
		Recording:      handler.NewRecordingHandler(recordingSvc, cfg.RecordingDir),
		SystemSettings: handler.NewSystemSettingsHandler(systemSettingsSvc),
		Rate:           handler.NewRateHandler(rateSvc),
		CallerID:       handler.NewCallerIDHandler(callerIDSvc),
		Balance:        handler.NewBalanceHandler(balanceSvc, cfg.AdminExtensions),
		Trunk:          handler.NewTrunkHandler(trunkSvc, cfg.AdminExtensions),
		APIKey:         handler.NewAPIKeyHandler(apiKeySvc),
		Connector:      handler.NewConnectorHandler(connectorSvc),
		Schedule:       handler.NewScheduleHandler(scheduleSvc, cfg.AdminExtensions),
		Contact:        handler.NewContactHandler(contactSvc),
		RoutingRule:    handler.NewRoutingRuleHandler(routingRuleSvc),
		CallQueue:      handler.NewCallQueueHandler(callQueueSvc),
		RingGroup:      handler.NewRingGroupHandler(service.NewRingGroupService(repository.NewRingGroupRepository(db))),
		FollowMe:       handler.NewFollowMeHandler(service.NewFollowMeService(repository.NewFollowMeRepository(db))),
		BlockedCaller:  handler.NewBlockedCallerHandler(service.NewBlockedCallerService(repository.NewBlockedCallerRepository(db))),
		Conference:     handler.NewConferenceHandler(conf.svc),
		Park:           handler.NewParkHandler(conf.rdb),
		Webhook:        handler.NewWebhookHandler(webhookSvc),
		AiAgent:        handler.NewAiAgentHandler(aiAgentSvc),
		Edge:           handler.NewEdgeHandler(edgeSvc, cfg.VoicemailDir),
		Tts:            handler.NewTtsHandler(ttsSvc, middleware.RateLimitBy(valkey, "tts-preview", 10, time.Minute, middleware.ByExtension)),
		Transcript:     handler.NewTranscriptHandler(transcriptSvc),
		SMSRelay:       handler.NewSMSRelayHandler(smsRelay),
		Push:           handler.NewPushHandler(service.NewPushTokenService(repository.NewPushTokenRepository(db))),
		System:         handler.NewSystemHandler(service.NewSystemService(userRepo, valkey, cfg)),
		CloudTrunk:     handler.NewCloudTrunkHandler(cloudTrunks),
		Widget:         handler.NewWidgetHandler(service.NewWidgetService(apiKeyRepo, valkey, cfg), middleware.RateLimit(valkey, "widget", 120, time.Minute)),
	}

	sipBox, err := sipsecret.New(sipsecret.Key(os.Getenv("SIP_SECRET_KEY"), cfg.JWTSecret))
	if err != nil {
		log.Fatalf("Failed to set up SIP credentials: %v", err)
	}
	handlers.Auth.WithSipCredentials(service.NewSipCredentialService(repository.NewSipCredentialRepository(db), sipBox))

	// ─── Ensure upload dir ───────────────────────────────
	if err := os.MkdirAll(cfg.UploadDir, 0755); err != nil {
		log.Fatalf("Failed to create upload dir: %v", err)
	}
	// IVR prompts are normalized here onto a FreeSWITCH-readable path.
	if err := os.MkdirAll(cfg.IvrDir, 0755); err != nil {
		log.Fatalf("Failed to create IVR sound dir: %v", err)
	}
	if err := os.MkdirAll(ttsDir, 0755); err != nil {
		log.Fatalf("Failed to create TTS cache dir: %v", err)
	}

	// ─── Router ──────────────────────────────────────────
	r := gin.Default()
	router.Setup(r, handlers, tokenMgr, middleware.AdminSet(cfg.AdminExtensions), cfg.InternalAPIKey)
	mountSignal(r, cfg, signalDeps{db: db, tokens: tokenMgr, users: userRepo, calls: callRepo, audit: auditRepo, valkey: valkey, conf: conf})
	mountVoiceHook(r, cfg, db, valkey)

	// ─── Start ───────────────────────────────────────────
	log.Printf("Enjoys Voice API starting on :%s", cfg.Port)
	if err := r.Run(":" + cfg.Port); err != nil {
		log.Fatalf("Server failed: %v", err)
	}
}
