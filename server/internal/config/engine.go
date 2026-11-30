package config

import (
	"net"
	"time"
)

// EngineConfig configures the call engine (cmd/engine). It reads the same
// DRACHTIO_* / FREESWITCH_* variables as the Node engine, plus ENGINE_* ones
// that let both engines run side by side during the migration.
type EngineConfig struct {
	// HTTPAddr serves /healthz and /metrics.
	HTTPAddr string
	// DrachtioAddress / DrachtioSecret reach drachtio-server's control port.
	DrachtioAddress string
	DrachtioSecret  string
	// FreeSwitchAddress / FreeSwitchSecret reach FreeSWITCH's event socket.
	FreeSwitchAddress string
	FreeSwitchSecret  string
	// ESLListenAddress is where FreeSWITCH's outbound event sockets connect;
	// ESLAdvertisedAddress is the host:port FreeSWITCH is told to dial. The
	// default port (8086) differs from the Node engine's 8085 so both can run.
	ESLListenAddress     string
	ESLAdvertisedAddress string
	// SoundsPath is the FreeSWITCH sounds root (absolute paths are played).
	SoundsPath string
	// DrainTimeout bounds how long shutdown waits for live calls to end.
	DrainTimeout time.Duration
	// LogLevel is debug, info, warn or error; LogFormat is text or json.
	LogLevel  string
	LogFormat string
}

// LoadEngine reads the call engine configuration from the environment.
func LoadEngine() EngineConfig {
	eslPort := getEnv("ENGINE_ESL_LISTEN_PORT", "8086")
	return EngineConfig{
		HTTPAddr:          getEnv("ENGINE_HTTP_ADDR", ":3006"),
		DrachtioAddress:   net.JoinHostPort(getEnv("DRACHTIO_HOST", "127.0.0.1"), getEnv("DRACHTIO_PORT", "9022")),
		DrachtioSecret:    getEnv("DRACHTIO_SECRET", "siprocks"),
		FreeSwitchAddress: net.JoinHostPort(getEnv("FREESWITCH_HOST", "127.0.0.1"), getEnv("FREESWITCH_PORT", "8021")),
		FreeSwitchSecret:  getEnv("FREESWITCH_SECRET", "ClueCon"),
		ESLListenAddress:  ":" + eslPort,
		ESLAdvertisedAddress: net.JoinHostPort(
			getEnv("ENGINE_ESL_ADVERTISED_HOST", getEnv("FREESWITCH_LISTEN_ADDRESS", "host.docker.internal")),
			eslPort),
		SoundsPath:   getEnv("SOUNDS_PATH", "/usr/share/freeswitch/sounds"),
		DrainTimeout: getEnvDuration("ENGINE_DRAIN_TIMEOUT", 60*time.Second),
		LogLevel:     getEnv("ENGINE_LOG_LEVEL", "info"),
		LogFormat:    getEnv("ENGINE_LOG_FORMAT", "text"),
	}
}
