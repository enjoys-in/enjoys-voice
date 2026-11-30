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
	LogLevel     string
	LogFormat    string

	IVR       IVRConfig
	Registrar RegistrarConfig
}

type IVRConfig struct {
	// Enabled routes incoming INVITEs to the engine's IVR.
	Enabled bool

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
}

type RegistrarConfig struct {
	// Enabled routes REGISTER to the engine's registrar.
	Enabled     bool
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

func LoadEngine() EngineConfig {
	eslPort := getEnv("ENGINE_ESL_LISTEN_PORT", "8086")
	listenHost := getEnv("FREESWITCH_LISTEN_ADDRESS", "host.docker.internal")
	internalKey := getEnv("INTERNAL_API_KEY", "")
	fsRecordings := getEnv("FS_RECORDINGS_DIR", "/usr/local/freeswitch/recordings")
	hostRecordings := getEnv("RECORDINGS_DIR", "docker/recordings")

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
		DrainTimeout:         getEnvDuration("ENGINE_DRAIN_TIMEOUT", 60*time.Second),
		LogLevel:             getEnv("ENGINE_LOG_LEVEL", "info"),
		LogFormat:            getEnv("ENGINE_LOG_FORMAT", "text"),
		IVR: IVRConfig{
			Enabled:             getEnvBool("ENGINE_IVR", false),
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
		},
		Registrar: RegistrarConfig{
			Enabled:     getEnvBool("ENGINE_REGISTRAR", false),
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
	}
}
