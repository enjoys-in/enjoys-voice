package config

import (
	"net"
	"strings"
	"time"
)

// EngineConfig configures the call engine (cmd/engine). It reads the same
// variables as the Node engine, plus ENGINE_* ones that let both run side by
// side during the migration.
type EngineConfig struct {
	HTTPAddr string

	DrachtioAddress string
	DrachtioSecret  string

	FreeSwitchAddress string
	FreeSwitchSecret  string
	// The default ESL port (8086) differs from the Node engine's 8085.
	ESLListenAddress     string
	ESLAdvertisedAddress string

	SoundsPath   string
	DrainTimeout time.Duration
	// InternalKey (INTERNAL_API_KEY) guards the engine's /internal endpoints.
	InternalKey string
	LogLevel    string
	LogFormat   string

	// Registrar routes REGISTER to the engine; Invite routes new calls.
	Registrar bool
	Invite    bool

	SIP         SIPConfig
	Routing     RoutingConfig
	Queues      QueuesConfig
	Teams       TeamsConfig
	Conferences ConferencesConfig
	Push        PushConfig
	Webhooks    WebhooksConfig
	// Transcription turns voicemails into text; off without WHISPER_URL.
	Transcription TranscriptionConfig
	MediaStream   MediaStreamConfig
	Trunk         EngineTrunkConfig
	Billing       EngineBillingConfig
	IVR           IVRConfig
}

// WebhooksConfig drives delivery of users' call webhooks.
type WebhooksConfig struct {
	// AllowPrivate lets webhooks reach loopback and private addresses (local
	// testing); otherwise only public hosts are delivered to.
	AllowPrivate bool
}

// MediaStreamConfig is the server FreeSWITCH forks call audio to (on when
// IVR.AIStreamEnabled) and the speech-to-text it feeds.
type MediaStreamConfig struct {
	ListenAddr string
	// BridgeAddr serves browsers answering cloud trunk calls.
	BridgeAddr string
	// Provider is the cloud trunk streams come from: twilio or plivo.
	Provider       string
	AllowedOrigins []string
	// LiveSTT is the provider for live call transcription.
	LiveSTT      string
	LiveLanguage string

	VoskURL         string
	DeepgramKey     string
	DeepgramModel   string
	SpeechmaticsKey string
	SpeechmaticsURL string
	// OpenAIKey and GeminiKey answer for AI voice agents.
	OpenAIKey string
	GeminiKey string
	// The agent voices for cloud trunk streams; Deepgram reuses DeepgramKey.
	SarvamKey           string
	SpeechmaticsTTSURL  string
	SpeechmaticsTTSRate int
	// Cartesia serves both TTS (Sonic) and STT (Ink); empty models and
	// version use the provider package defaults.
	CartesiaKey      string
	CartesiaVersion  string
	CartesiaTTSModel string
	CartesiaSTTModel string
	// GeminiLiveModel is the speech-to-speech model for realtime agents
	// (reuses GeminiKey); empty uses the package default.
	GeminiLiveModel string
}

// TranscriptionConfig points at an OpenAI-compatible faster-whisper server.
type TranscriptionConfig struct {
	URL      string
	Model    string
	Language string
	Timeout  time.Duration
}

// PushConfig wakes the mobile app for incoming calls through FCM.
type PushConfig struct {
	Enabled bool
	// CredentialsFile is the Firebase service-account JSON key.
	CredentialsFile string
	// Always pushes even to a registered callee (a backgrounded app).
	Always bool
	// WakeWait is how long a call to an offline callee waits for the woken
	// app to register before falling back to voicemail.
	WakeWait time.Duration
}

// ConferencesConfig mirrors the Node engine's conference settings.
type ConferencesConfig struct {
	Enabled        bool
	Profile        string
	MaxMembers     int
	PINMaxFailures int
	PINLockout     time.Duration
	// RecordingsDir is FreeSWITCH's recordings root (FS_RECORDINGS_DIR).
	RecordingsDir string
}

type TeamsConfig struct {
	DefaultDialIn string
	DTMFDelay     time.Duration
	JoinFail      time.Duration
}

// QueuesConfig mirrors the Node engine's queue settings.
type QueuesConfig struct {
	Enabled bool
	// Definitions is QUEUES: "id:Name:ext1,ext2[:strategy]" entries joined by ";".
	Definitions string
	MOH         string
	RingTimeout time.Duration
	MaxWait     time.Duration
}

// EngineTrunkConfig is the PSTN trunk; no host means no trunk.
type EngineTrunkConfig struct {
	Name         string
	Host         string
	Port         int
	Transport    string
	Username     string
	Password     string
	CallerNumber string
	Prefix       string
}

type EngineBillingConfig struct {
	Prepaid      bool
	BlockUnrated bool
	RatesTTL     time.Duration
	// CallerIDVerifyTTL is how long a verified caller ID may be presented.
	CallerIDVerifyTTL time.Duration
}

// SIPConfig secures REGISTER and INVITE: digest authentication against
// users' SIP passwords and per-IP rate limiting and banning.
type SIPConfig struct {
	RequireAuth bool
	Realm       string
	SecretKey   string

	RateLimit   int
	RateWindow  time.Duration
	BanAfter    int
	BanWindow   time.Duration
	BanDuration time.Duration
	FirewallCmd string
	TrustedIPs  []string
}

type RoutingConfig struct {
	EmergencyNumbers []string
	SipPeers         string
	// TrunkSources are IPs or CIDRs of inbound PSTN trunks.
	TrunkSources []string
	RuleCacheTTL time.Duration
	// RingTimeout is how long an extension rings before no-answer handling.
	RingTimeout time.Duration
	// BlockedRing is how long a blocked caller hears ringing before busy.
	BlockedRing time.Duration
	// AnchorInternal puts extension-to-extension media on FreeSWITCH (for
	// hold, transfer, recording) instead of directly between the devices.
	AnchorInternal bool
	// ParkLot is dialled (or transferred to) to park a call in the first
	// free slot; ParkSlots slots follow it (701..720 for lot 700). A slot
	// number picks the call up. Calls unanswered after ParkTimeout ring the
	// person who parked them.
	ParkLot     int
	ParkSlots   int
	ParkTimeout time.Duration
}

type IVRConfig struct {
	TTSEngine string
	TTSVoice  string

	TTSCacheEnabled bool
	TTSRenderURL    string
	TTSInternalKey  string
	TTSCacheVoice   string
	TTSTimeout      time.Duration

	VoicemailEnabled    bool
	VoicemailFSDir      string
	VoicemailHostDir    string
	VoicemailMaxSeconds int

	HTTPAllowPrivate bool
	HTTPAllowedHosts []string
	HTTPTimeout      time.Duration

	AIStreamEnabled bool
	AIStreamAddress string
	AIStreamToken   string
	// AudioFork streams every IVR call to the media server in AudioForkMode
	// (transcribe or log).
	AudioFork     bool
	AudioForkMode string
}

func LoadEngine() EngineConfig {
	eslPort := getEnv("ENGINE_ESL_LISTEN_PORT", "8086")
	listenHost := getEnv("FREESWITCH_LISTEN_ADDRESS", "host.docker.internal")
	internalKey := getEnv("INTERNAL_API_KEY", "")
	fsRecordings := getEnv("FS_RECORDINGS_DIR", "/usr/local/freeswitch/recordings")
	hostRecordings := getEnv("RECORDINGS_DIR", "docker/recordings")

	emergency := getEnvList("EMERGENCY_NUMBERS")
	if len(emergency) == 0 {
		emergency = []string{"911", "112", "100", "101", "102", "108"}
	}

	hosts := getEnvList("IVR_HTTP_ALLOWED_HOSTS")
	for i, h := range hosts {
		hosts[i] = strings.ToLower(h)
	}

	return EngineConfig{
		HTTPAddr:             getEnv("ENGINE_HTTP_ADDR", ":3006"),
		DrachtioAddress:      net.JoinHostPort(getEnv("DRACHTIO_HOST", "127.0.0.1"), getEnv("DRACHTIO_PORT", "9022")),
		DrachtioSecret:       getEnv("DRACHTIO_SECRET", "siprocks"),
		FreeSwitchAddress:    net.JoinHostPort(getEnv("FREESWITCH_HOST", "127.0.0.1"), getEnv("FREESWITCH_PORT", "8021")),
		FreeSwitchSecret:     getEnv("FREESWITCH_SECRET", "ClueCon"),
		ESLListenAddress:     ":" + eslPort,
		ESLAdvertisedAddress: net.JoinHostPort(getEnv("ENGINE_ESL_ADVERTISED_HOST", listenHost), eslPort),
		SoundsPath:           getEnv("SOUNDS_PATH", "/usr/share/freeswitch/sounds"),
		InternalKey:          internalKey,
		DrainTimeout:         getEnvDuration("ENGINE_DRAIN_TIMEOUT", 60*time.Second),
		LogLevel:             getEnv("ENGINE_LOG_LEVEL", "info"),
		LogFormat:            getEnv("ENGINE_LOG_FORMAT", "text"),
		Registrar:            getEnvBool("ENGINE_REGISTRAR", false),
		Invite:               getEnvBool("ENGINE_INVITE", false),
		SIP: SIPConfig{
			RequireAuth: !strings.EqualFold(getEnv("ENGINE_SIP_AUTH", "required"), "off"),
			Realm:       getEnv("SIP_DOMAIN", getEnv("DOMAIN", "localhost")),
			SecretKey:   getEnv("SIP_SECRET_KEY", ""),
			RateLimit:   getEnvInt("SIP_RATE_LIMIT", 30),
			RateWindow:  time.Duration(getEnvInt("SIP_RATE_WINDOW_MS", 60000)) * time.Millisecond,
			BanAfter:    getEnvInt("SIP_BAN_THRESHOLD", 10),
			BanWindow:   time.Duration(getEnvInt("SIP_BAN_WINDOW_MS", 600000)) * time.Millisecond,
			BanDuration: time.Duration(getEnvInt("SIP_BAN_DURATION_MS", 3600000)) * time.Millisecond,
			FirewallCmd: getEnv("SIP_FIREWALL_CMD", ""),
			TrustedIPs:  getEnvList("SIP_TRUSTED_IPS"),
		},
		Routing: RoutingConfig{
			EmergencyNumbers: emergency,
			SipPeers:         getEnv("SIP_PEERS", ""),
			TrunkSources:     append(getEnvList("TRUNK_HOST"), getEnvList("TRUNK_INBOUND_IPS")...),
			RuleCacheTTL:     getEnvDuration("ENGINE_RULE_CACHE_TTL", 15*time.Second),
			RingTimeout:      getEnvDuration("ENGINE_RING_TIMEOUT", 15*time.Second),
			BlockedRing:      getEnvDuration("ENGINE_BLOCKED_RING", 6*time.Second),
			AnchorInternal:   getEnvBool("ANCHOR_INTERNAL_CALLS", false),
			ParkLot:          getEnvInt("PARK_LOT", 700),
			ParkSlots:        getEnvInt("PARK_SLOTS", 20),
			ParkTimeout:      getEnvDuration("PARK_TIMEOUT", 2*time.Minute),
		},
		Push: PushConfig{
			Enabled:         getEnvBool("PUSH_ENABLED", false),
			CredentialsFile: getEnv("FCM_SERVICE_ACCOUNT_FILE", getEnv("GOOGLE_APPLICATION_CREDENTIALS", "")),
			Always:          getEnvBool("PUSH_ALWAYS", false),
			WakeWait:        time.Duration(getEnvInt("PUSH_WAKE_WAIT_MS", 10000)) * time.Millisecond,
		},
		Transcription: TranscriptionConfig{
			URL:      strings.TrimRight(getEnv("WHISPER_URL", ""), "/"),
			Model:    getEnv("WHISPER_MODEL", "Systran/faster-whisper-small"),
			Language: getEnv("WHISPER_LANGUAGE", ""),
			Timeout:  time.Duration(getEnvInt("WHISPER_TIMEOUT_MS", 600000)) * time.Millisecond,
		},
		MediaStream: MediaStreamConfig{
			ListenAddr:          ":" + getEnv("MEDIA_STREAM_WS_PORT", "3004"),
			BridgeAddr:          ":" + getEnv("MEDIA_STREAM_BRIDGE_PORT", "3005"),
			Provider:            streamProvider(),
			AllowedOrigins:      getEnvList("ALLOWED_ORIGINS"),
			LiveSTT:             getEnv("LIVE_STT_PROVIDER", "vosk"),
			LiveLanguage:        getEnv("LIVE_STT_LANGUAGE", getEnv("MEDIA_STREAM_AI_LANGUAGE", "en")),
			VoskURL:             getEnv("VOSK_URL", "ws://localhost:2700"),
			DeepgramKey:         getEnv("DEEPGRAM_API_KEY", ""),
			DeepgramModel:       getEnv("DEEPGRAM_MODEL", ""),
			SpeechmaticsKey:     getEnv("SPEECHMATICS_API_KEY", ""),
			SpeechmaticsURL:     getEnv("SPEECHMATICS_RT_URL", ""),
			OpenAIKey:           getEnv("OPENAI_API_KEY", ""),
			GeminiKey:           getEnv("GEMINI_API_KEY", ""),
			SarvamKey:           getEnv("SARVAM_API_KEY", ""),
			SpeechmaticsTTSURL:  getEnv("SPEECHMATICS_TTS_URL", ""),
			SpeechmaticsTTSRate: getEnvInt("SPEECHMATICS_TTS_SAMPLE_RATE", 16000),
			CartesiaKey:         getEnv("CARTESIA_API_KEY", ""),
			CartesiaVersion:     getEnv("CARTESIA_VERSION", ""),
			CartesiaTTSModel:    getEnv("CARTESIA_TTS_MODEL", ""),
			CartesiaSTTModel:    getEnv("CARTESIA_STT_MODEL", ""),
			GeminiLiveModel:     getEnv("GEMINI_LIVE_MODEL", ""),
		},
		Webhooks: WebhooksConfig{
			AllowPrivate: getEnvBool("WEBHOOK_ALLOW_PRIVATE", false),
		},
		Conferences: ConferencesConfig{
			Enabled:        getEnv("CONFERENCE_ENABLED", "true") != "false",
			Profile:        strings.TrimSpace(getEnv("CONFERENCE_PROFILE", "default")),
			MaxMembers:     getEnvInt("CONFERENCE_MAX_MEMBERS", 16),
			PINMaxFailures: max(1, getEnvInt("CONFERENCE_PIN_MAX_FAILURES", 5)),
			PINLockout:     time.Duration(max(1, getEnvInt("CONFERENCE_PIN_LOCKOUT_MIN", 15))) * time.Minute,
			RecordingsDir:  fsRecordings,
		},
		Teams: TeamsConfig{
			DefaultDialIn: strings.TrimSpace(getEnv("TEAMS_DEFAULT_DIALIN", "")),
			DTMFDelay:     time.Duration(getEnvInt("TEAMS_DTMF_DELAY_MS", 4000)) * time.Millisecond,
			JoinFail:      time.Duration(getEnvInt("TEAMS_JOIN_FAIL_MS", 8000)) * time.Millisecond,
		},
		Queues: QueuesConfig{
			Enabled:     getEnv("QUEUE_ENABLED", "true") != "false",
			Definitions: getEnv("QUEUES", ""),
			MOH:         strings.TrimSpace(getEnv("QUEUE_MOH", "local_stream://moh")),
			RingTimeout: time.Duration(getEnvInt("QUEUE_RING_TIMEOUT_SECS", 20)) * time.Second,
			MaxWait:     time.Duration(getEnvInt("QUEUE_MAX_WAIT_SECS", 300)) * time.Second,
		},
		Trunk: EngineTrunkConfig{
			Name:         getEnv("TRUNK_NAME", "custom"),
			Host:         getEnv("TRUNK_HOST", ""),
			Port:         getEnvInt("TRUNK_PORT", 5060),
			Transport:    strings.ToLower(getEnv("TRUNK_TRANSPORT", "udp")),
			Username:     getEnv("TRUNK_USERNAME", ""),
			Password:     getEnv("TRUNK_PASSWORD", ""),
			CallerNumber: getEnv("TRUNK_CALLER_NUMBER", ""),
			Prefix:       getEnv("TRUNK_PREFIX", ""),
		},
		Billing: EngineBillingConfig{
			Prepaid:           getEnvBool("BILLING_PREPAID_ENABLED", false),
			BlockUnrated:      getEnvBool("BILLING_BLOCK_UNRATED", false),
			RatesTTL:          getEnvDuration("ENGINE_RATES_TTL", time.Minute),
			CallerIDVerifyTTL: time.Duration(getEnvInt("CALLER_ID_VERIFY_TTL_DAYS", 90)) * 24 * time.Hour,
		},
		IVR: IVRConfig{
			TTSEngine:           getEnv("TTS_ENGINE", "tts_commandline"),
			TTSVoice:            getEnv("TTS_VOICE", "en_US-amy-medium"),
			TTSCacheEnabled:     internalKey != "" && getEnvBool("TTS_CACHE_ENABLED", true),
			TTSRenderURL:        getEnv("GO_INTERNAL_URL", "http://localhost:3003"),
			TTSInternalKey:      internalKey,
			TTSCacheVoice:       getEnv("KOKORO_VOICE", "af_heart"),
			TTSTimeout:          time.Duration(getEnvInt("TTS_RENDER_TIMEOUT_MS", 5000)) * time.Millisecond,
			VoicemailEnabled:    getEnvBool("VOICEMAIL_ENABLED", true),
			VoicemailFSDir:      getEnv("VOICEMAIL_FS_DIR", fsRecordings+"/voicemail"),
			VoicemailHostDir:    getEnv("VOICEMAIL_HOST_DIR", hostRecordings+"/voicemail"),
			VoicemailMaxSeconds: getEnvInt("MAX_VOICEMAIL_SEC", 180),
			HTTPAllowPrivate:    getEnvBool("IVR_HTTP_ALLOW_PRIVATE", false),
			HTTPAllowedHosts:    hosts,
			HTTPTimeout:         time.Duration(getEnvInt("IVR_HTTP_TIMEOUT_MS", 5000)) * time.Millisecond,
			AIStreamEnabled:     getEnvBool("MEDIA_STREAM_ENABLED", false),
			AIStreamAddress:     net.JoinHostPort(listenHost, getEnv("MEDIA_STREAM_WS_PORT", "3004")),
			AIStreamToken:       getEnv("MEDIA_STREAM_AUTH_TOKEN", ""),
			AudioFork:           getEnvBool("FS_AUDIO_STREAM_ENABLED", false),
			AudioForkMode:       getEnv("FS_AUDIO_STREAM_MODE", "log"),
		},
	}
}

// streamProvider is MEDIA_STREAM_PROVIDER (or SIP_TRUNK_PROVIDER): plivo,
// else twilio.
func streamProvider() string {
	if strings.EqualFold(getEnv("MEDIA_STREAM_PROVIDER", getEnv("SIP_TRUNK_PROVIDER", "twilio")), "plivo") {
		return "plivo"
	}
	return "twilio"
}
