package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Port        string
	DatabaseURL string
	// ValkeyURL, when set, is a full redis:// / rediss:// URL (may carry an ACL
	// username + TLS scheme) and takes precedence over the Addr/User/Pass fields.
	ValkeyURL     string
	ValkeyAddr    string
	ValkeyUser    string
	ValkeyPass    string
	ValkeyDB      int
	JWTSecret     string
	JWTIssuer     string
	AccessTTL     time.Duration
	RefreshTTL    time.Duration
	UploadDir     string
	VoicemailDir  string
	RecordingDir  string
	MigrationsDir string
	// FFmpegPath is the ffmpeg binary used to normalize IVR sound uploads to the
	// FreeSWITCH-canonical format. Defaults to "ffmpeg" (resolved on PATH); a
	// sidecar/installed ffmpeg satisfies it. Empty disables IVR transcoding.
	FFmpegPath string
	// ConferenceRecordingsDir is where the API reads room recordings
	// (FreeSWITCH's <recordings>/conference).
	ConferenceRecordingsDir string
	// IvrDir is where normalized IVR prompts (.wav) are written. It must be on a
	// volume the FreeSWITCH container can read (IVR prompts are played server-side
	// by FS), so it is configured separately from UploadDir (browser-fetched tunes).
	IvrDir string
	Sip    SipConfig
	Widget WidgetConfig
	// Media answers cloud trunk (Twilio or Plivo) voice webhooks.
	Media MediaConfig
	// CloudTrunks are the PSTN providers' REST APIs.
	CloudTrunks CloudTrunksConfig
	Cookie      CookieConfig
	Twilio      TwilioConfig
	WhatsApp    WhatsAppConfig
	// Billing holds the prepaid-wallet settings shared with the Node engine
	// (which owns the call-path debit). Both read the same env so they agree on
	// whether prepaid is on and which currency the workspace uses.
	Billing BillingConfig
	// AdminExtensions is the allow-list of extensions permitted to perform admin
	// billing operations (top-ups, reading another user's wallet). There is no
	// role column in this schema, so admin identity is configured here. Empty =
	// no admins, which denies every admin-only endpoint (safe default).
	AdminExtensions []string
	// OTPDevEcho, when true, logs generated OTP codes to the server console
	// instead of requiring a live SMS gateway. It NEVER returns the code in an
	// HTTP response. Intended for local development only; leave false in prod.
	OTPDevEcho bool
	// OTPDailyLimit caps OTP codes sent per IST day across all numbers (0 = no cap).
	OTPDailyLimit int
	// SMSRelayToken authenticates the Android SMS relay app. Empty disables it.
	SMSRelayToken string
	// CallerIDVerifyTTL is how long a provider-verified outbound caller ID stays
	// valid before the user must re-verify. The Go status API and the Node SQL
	// gate both read the same window (CALLER_ID_VERIFY_TTL_DAYS) so they agree on
	// when a verification has gone stale. Zero disables expiry.
	CallerIDVerifyTTL time.Duration
	// EngineURL is the Go call engine's internal HTTP address (GO_ENGINE_URL),
	// used for its health. IvrEnabled/IvrEntry describe the IVR for the admin.
	EngineURL  string
	IvrEnabled bool
	IvrEntry   string
	// InternalAPIKey authenticates Node → Go calls on /internal/*. Empty disables them.
	InternalAPIKey string
	Tts            TtsConfig
}

// TtsConfig holds the TTS providers that pre-render IVR prompts. A prompt
// whose provider is not configured falls back to Piper on the engine.
type TtsConfig struct {
	// Provider renders prompts that don't choose one (TTS_PROVIDER).
	Provider    string
	KokoroURL   string
	KokoroModel string
	Voice       string
	Timeout     time.Duration
	// Cloud TTS providers an IVR prompt or phrase may choose instead of Kokoro.
	DeepgramKey      string
	SarvamKey        string
	SpeechmaticsKey  string
	SpeechmaticsURL  string
	SpeechmaticsRate int
	CartesiaKey      string
	CartesiaVersion  string
	CartesiaModel    string
}

// BillingConfig controls the prepaid wallet. When PrepaidEnabled is false the
// wallet UI is hidden, top-ups are rejected and the Node engine applies no
// pre-call gate or debit — billing is purely informational (rating still runs).
type BillingConfig struct {
	PrepaidEnabled bool
	Currency       string
}

// TwilioConfig holds Twilio REST credentials used for provider-native outbound
// caller-ID verification (the Outgoing Caller IDs / Validation Requests API)
// and for sending OTP SMS (the Messages API). An empty AccountSID disables the
// BYON caller-ID feature; an empty SMSFrom disables OTP delivery over Twilio.
type TwilioConfig struct {
	AccountSID string
	AuthToken  string
	// SMSFrom is the sender used for OTP texts: either a Twilio phone number in
	// E.164 (+1...) or a Messaging Service SID (starts with "MG"). Empty disables
	// SMS sending (OTP endpoints then return 503 unless OTP_DEV_ECHO is set).
	SMSFrom string
}

// WhatsAppConfig is the WA relay that delivers OTP codes and account details
// over WhatsApp before SMS is tried. An empty APIKey disables it.
type WhatsAppConfig struct {
	APIKey string
	URL    string
}

// CookieConfig controls the auth cookies set on login/signup/refresh. The
// access + refresh tokens are also mirrored into httpOnly cookies so the
// browser can authenticate with `credentials: "include"` without JS handling
// the token. Secure should be true in production (HTTPS); SameSite is "lax"
// for same-site dev and should be "none" (with Secure) for cross-site setups.
type CookieConfig struct {
	Secure        bool
	Domain        string
	SameSite      string
	AccessMaxAge  int // seconds
	RefreshMaxAge int // seconds
}

// SipConfig holds the values returned to the browser in the login response so
// the SIP.js client knows where to connect. Mirrors the Node config env vars.
type SipConfig struct {
	Domain         string
	PublicIP       string
	WsPort         string
	SipWsPort      string
	PublicWsURL    string
	PublicSipWsURL string
	TrunkEnabled   bool
}

// MediaConfig drives the cloud trunk voice webhook and where it sends calls'
// media streams.
type MediaConfig struct {
	Enabled bool
	// Provider is twilio or plivo.
	Provider string
	// StreamURL is the engine media server's public WebSocket URL.
	StreamURL   string
	StreamToken string
	// PublicURL is the public https base the provider calls.
	PublicURL      string
	AI             bool
	Voicemail      bool
	VoicemailMax   int
	PlivoAuthID    string
	PlivoAuthToken string
}

// CloudTrunkConfig is one PSTN provider: its credentials and where it
// terminates calls the engine sends it. Each provider uses the credential
// fields it needs.
type CloudTrunkConfig struct {
	Enabled      bool
	AccountID    string
	Key          string
	Secret       string
	AppID        string
	PrivateKey   string
	ConnectionID string
	SIPHost      string
	SIPPort      int
	Transport    string
	SIPUser      string
	SIPPassword  string
	CallerID     string
}

type CloudTrunksConfig struct {
	Twilio CloudTrunkConfig
	Telnyx CloudTrunkConfig
	Plivo  CloudTrunkConfig
	Vonage CloudTrunkConfig
}

// cloudTrunk reads a provider's <PREFIX>_ENABLED, _SIP_HOST, _SIP_PORT,
// _SIP_TRANSPORT, _SIP_USERNAME, _SIP_PASSWORD and _CALLER_ID.
func cloudTrunk(prefix, defaultHost string) CloudTrunkConfig {
	return CloudTrunkConfig{
		Enabled:     getEnv(prefix+"_ENABLED", "") == "true",
		SIPHost:     getEnv(prefix+"_SIP_HOST", defaultHost),
		SIPPort:     getEnvInt(prefix+"_SIP_PORT", 5060),
		Transport:   getEnv(prefix+"_SIP_TRANSPORT", "udp"),
		SIPUser:     getEnv(prefix+"_SIP_USERNAME", ""),
		SIPPassword: getEnv(prefix+"_SIP_PASSWORD", ""),
		CallerID:    getEnv(prefix+"_CALLER_ID", ""),
	}
}

func loadCloudTrunks() CloudTrunksConfig {
	c := CloudTrunksConfig{
		Twilio: cloudTrunk("TWILIO", getEnv("TWILIO_SIP_DOMAIN", "")),
		Telnyx: cloudTrunk("TELNYX", "sip.telnyx.com"),
		Plivo:  cloudTrunk("PLIVO", "sip.plivo.com"),
		Vonage: cloudTrunk("VONAGE", "sip.nexmo.com"),
	}
	c.Twilio.AccountID, c.Twilio.Secret = getEnv("TWILIO_ACCOUNT_SID", ""), getEnv("TWILIO_AUTH_TOKEN", "")
	c.Telnyx.Key, c.Telnyx.ConnectionID = getEnv("TELNYX_API_KEY", ""), getEnv("TELNYX_CONNECTION_ID", "")
	c.Plivo.AccountID, c.Plivo.Secret = getEnv("PLIVO_AUTH_ID", ""), getEnv("PLIVO_AUTH_TOKEN", "")
	c.Vonage.AppID, c.Vonage.PrivateKey = getEnv("VONAGE_APPLICATION_ID", ""), getEnv("VONAGE_PRIVATE_KEY", "")
	c.Vonage.Key, c.Vonage.Secret = getEnv("VONAGE_API_KEY", ""), getEnv("VONAGE_API_SECRET", "")
	return c
}

// WidgetConfig drives the public click-to-call widget endpoints.
type WidgetConfig struct {
	Enabled bool
	// IceServers is PUBLIC_ICE_SERVERS: a JSON array of RTCIceServer entries.
	IceServers string
	// TurnSecret is coturn's static-auth-secret; when set, TURN entries get
	// short-lived HMAC credentials instead of the static ones.
	TurnSecret string
	TurnTTL    time.Duration
}

// WsURL is the app WebSocket URL (signaling). Prefers the full-URL override.
func (s SipConfig) WsURL() string {
	if s.PublicWsURL != "" {
		return s.PublicWsURL
	}
	return fmt.Sprintf("ws://%s:%s", s.PublicIP, s.WsPort)
}

// SipWsURL is the SIP-over-WebSocket URL. Prefers the full-URL override.
func (s SipConfig) SipWsURL() string {
	if s.PublicSipWsURL != "" {
		return s.PublicSipWsURL
	}
	return fmt.Sprintf("ws://%s:%s", s.PublicIP, s.SipWsPort)
}

func Load() *Config {
	return &Config{
		// 3003 by default: Node already owns 3001 (HTTP) and 3002 (WS) during
		// the migration, so the Go API listens on the next free port.
		Port:          getEnv("PORT", "3003"),
		DatabaseURL:   getEnv("DATABASE_URL", "postgres://postgres:postgres@localhost:5432/postgres?sslmode=disable"),
		ValkeyURL:     getEnv("VALKEY_URL", ""),
		ValkeyAddr:    getEnv("VALKEY_ADDR", "localhost:6379"),
		ValkeyUser:    getEnv("VALKEY_USERNAME", ""),
		ValkeyPass:    getEnv("VALKEY_PASSWORD", ""),
		ValkeyDB:      getEnvInt("VALKEY_DB", 0),
		JWTSecret:     getEnv("JWT_SECRET", "enjoys-voice-secret-change-me"),
		EngineURL:     strings.TrimRight(getEnv("GO_ENGINE_URL", ""), "/"),
		IvrEnabled:    getEnv("IVR_ENABLED", "true") != "false",
		IvrEntry:      getEnv("IVR_ENTRY", "5000"),
		JWTIssuer:     getEnv("JWT_ISSUER", "enjoys-voice"),
		AccessTTL:     getEnvDuration("ACCESS_TOKEN_TTL", 24*time.Hour),
		RefreshTTL:    getEnvDuration("REFRESH_TOKEN_TTL", 30*24*time.Hour),
		UploadDir:     getEnv("UPLOAD_DIR", "./uploads/sounds"),
		VoicemailDir:  getEnv("VOICEMAIL_DIR", "./recordings/voicemail"),
		RecordingDir:  getEnv("CALL_RECORDING_HOST_DIR", "./recordings/calls"),
		MigrationsDir: getEnv("MIGRATIONS_DIR", "migrations"),
		FFmpegPath:    getEnv("FFMPEG_PATH", "ffmpeg"),
		// FreeSWITCH writes conference/<room>/<ms>.wav under its recordings root.
		ConferenceRecordingsDir: getEnv("CONFERENCE_RECORDINGS_DIR", "./recordings/conference"),
		// Dev default points into the docker/ FreeSWITCH-shared sounds tree (sibling
		// of server/), so a native `go run .` writes IVR prompts where the dockerized
		// FS reads them. Prod/containers override IVR_SOUND_DIR to their bind-mounted
		// path. Mirrors the FS_SYSTEM_SOUNDS_DIR dev default.
		IvrDir: getEnv("IVR_SOUND_DIR", "../docker/freeswitch_sounds/ivr"),
		Cookie: CookieConfig{
			Secure:        getEnvBool("COOKIE_SECURE", false),
			Domain:        getEnv("COOKIE_DOMAIN", ""),
			SameSite:      getEnv("COOKIE_SAMESITE", "lax"),
			AccessMaxAge:  int(getEnvDuration("ACCESS_TOKEN_TTL", 24*time.Hour).Seconds()),
			RefreshMaxAge: int(getEnvDuration("REFRESH_TOKEN_TTL", 30*24*time.Hour).Seconds()),
		},
		Sip: SipConfig{
			// SIP realm/URI domain (the @host in sip:<ext>@<domain>). A dedicated
			// SIP_DOMAIN lets the SIP realm differ from the app DOMAIN; falls back
			// to DOMAIN, then localhost, so existing single-DOMAIN deploys are unchanged.
			Domain:         getEnv("SIP_DOMAIN", getEnv("DOMAIN", "localhost")),
			PublicIP:       getEnv("PUBLIC_IP", "127.0.0.1"),
			WsPort:         getEnv("WS_PORT", "3002"),
			SipWsPort:      getEnv("SIP_WS_PORT", "5065"),
			PublicWsURL:    getEnv("PUBLIC_WS_URL", ""),
			PublicSipWsURL: getEnv("PUBLIC_SIP_WS_URL", ""),
			TrunkEnabled:   os.Getenv("TRUNK_HOST") != "",
		},
		Media: MediaConfig{
			Enabled:        getEnvBool("MEDIA_STREAM_ENABLED", false),
			Provider:       mediaProvider(),
			StreamURL:      getEnv("MEDIA_STREAM_PUBLIC_URL", "ws://localhost:"+getEnv("MEDIA_STREAM_WS_PORT", "3004")),
			StreamToken:    getEnv("MEDIA_STREAM_AUTH_TOKEN", ""),
			PublicURL:      strings.TrimRight(getEnv("MEDIA_STREAM_PUBLIC_HTTP_URL", ""), "/"),
			AI:             getEnvBool("MEDIA_STREAM_AI_ENABLED", false),
			Voicemail:      getEnv("VOICEMAIL_ENABLED", "true") != "false",
			VoicemailMax:   getEnvInt("MAX_VOICEMAIL_SEC", 180),
			PlivoAuthID:    getEnv("PLIVO_AUTH_ID", ""),
			PlivoAuthToken: getEnv("PLIVO_AUTH_TOKEN", ""),
		},
		CloudTrunks: loadCloudTrunks(),
		Widget: WidgetConfig{
			Enabled:    getEnv("WIDGET_ENABLED", "true") != "false",
			IceServers: getEnv("PUBLIC_ICE_SERVERS", ""),
			TurnSecret: getEnv("TURN_STATIC_AUTH_SECRET", ""),
			TurnTTL:    time.Duration(getEnvInt("TURN_CRED_TTL", 3600)) * time.Second,
		},
		Twilio: TwilioConfig{
			AccountSID: getEnv("TWILIO_ACCOUNT_SID", ""),
			AuthToken:  getEnv("TWILIO_AUTH_TOKEN", ""),
			SMSFrom:    getEnv("TWILIO_SMS_FROM", ""),
		},
		WhatsApp: WhatsAppConfig{
			APIKey: getEnv("WHATSAPP_OTP_API_KEY", ""),
			URL:    getEnv("WHATSAPP_API_URL", "https://wa.enjoys.in"),
		},
		Billing: BillingConfig{
			PrepaidEnabled: getEnvBool("BILLING_PREPAID_ENABLED", false),
			Currency:       getEnv("BILLING_CURRENCY", "USD"),
		},
		AdminExtensions: getEnvList("ADMIN_EXTENSIONS"),
		OTPDevEcho:      getEnvBool("OTP_DEV_ECHO", false),
		OTPDailyLimit:   getEnvInt("OTP_DAILY_LIMIT", 100),
		SMSRelayToken:   getEnv("SMS_RELAY_TOKEN", ""),
		// Days a verified caller ID stays fresh; 0 disables expiry. Converted to a
		// duration here so the service can compare against caller_id_verified_at.
		CallerIDVerifyTTL: time.Duration(getEnvInt("CALLER_ID_VERIFY_TTL_DAYS", 90)) * 24 * time.Hour,
		InternalAPIKey:    getEnv("INTERNAL_API_KEY", ""),
		Tts: TtsConfig{
			Provider:    getEnv("TTS_PROVIDER", "kokoro"),
			KokoroURL:   getEnv("KOKORO_URL", ""),
			KokoroModel: getEnv("KOKORO_MODEL", "kokoro"),
			Voice:       getEnv("KOKORO_VOICE", "af_heart"),
			Timeout:     getEnvDuration("KOKORO_TIMEOUT", 45*time.Second),

			DeepgramKey:      getEnv("DEEPGRAM_API_KEY", ""),
			SarvamKey:        getEnv("SARVAM_API_KEY", ""),
			SpeechmaticsKey:  getEnv("SPEECHMATICS_API_KEY", ""),
			SpeechmaticsURL:  getEnv("SPEECHMATICS_TTS_URL", ""),
			SpeechmaticsRate: getEnvInt("SPEECHMATICS_TTS_SAMPLE_RATE", 16000),
			CartesiaKey:      getEnv("CARTESIA_API_KEY", ""),
			CartesiaVersion:  getEnv("CARTESIA_VERSION", ""),
			CartesiaModel:    getEnv("CARTESIA_TTS_MODEL", ""),
		},
	}
}

func getEnvDuration(key string, fallback time.Duration) time.Duration {
	if v := os.Getenv(key); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			return d
		}
	}
	return fallback
}

func getEnv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func getEnvInt(key string, fallback int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return fallback
}

func getEnvBool(key string, fallback bool) bool {
	if v := os.Getenv(key); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			return b
		}
	}
	return fallback
}

// getEnvList splits a comma-separated env var into a trimmed, non-empty slice.
func getEnvList(key string) []string {
	raw := os.Getenv(key)
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if v := strings.TrimSpace(p); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// mediaProvider is MEDIA_STREAM_PROVIDER (or SIP_TRUNK_PROVIDER): plivo, else
// twilio.
func mediaProvider() string {
	if strings.EqualFold(getEnv("MEDIA_STREAM_PROVIDER", getEnv("SIP_TRUNK_PROVIDER", "twilio")), "plivo") {
		return "plivo"
	}
	return "twilio"
}
