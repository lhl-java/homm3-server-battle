package config

import (
	"os"
	"strconv"
	"strings"
)

type Config struct {
	ListenAddr          string
	CORSAllowedOrigins  string
	InternalSecret      string
	PlatformCallbackURL string
	FreeLLMConfigPath   string
	RateLimitIPRPS      float64
	MaxConnsPerIP       int
	MaxMessageBytes     int64
}

func LoadFromEnv() Config {
	return Config{
		ListenAddr:          envOr("BATTLE_WS_ADDR", ":8090"),
		CORSAllowedOrigins:  envOr("DAO_CORS_ALLOWED_ORIGINS", "*"),
		InternalSecret:      envOr("INTERNAL_TICKET_SECRET", "dev-homm3-ticket-secret-change-in-prod"),
		PlatformCallbackURL: envOr("PLATFORM_INTERNAL_URL", "http://127.0.0.1:8080"),
		FreeLLMConfigPath:   envOr("FREE_LLM_CONFIG_PATH", "../config/free_llm_providers.json"),
		RateLimitIPRPS:      envFloat("RATE_LIMIT_IP_RPS", 30),
		MaxConnsPerIP:       envInt("WS_MAX_CONNS_PER_IP", 8),
		MaxMessageBytes:     int64(envInt("WS_MAX_MESSAGE_BYTES", 32768)),
	}
}

func envOr(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}

func envInt(k string, def int) int {
	v := strings.TrimSpace(os.Getenv(k))
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return def
	}
	return n
}

func envFloat(k string, def float64) float64 {
	v := strings.TrimSpace(os.Getenv(k))
	if v == "" {
		return def
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil || f <= 0 {
		return def
	}
	return f
}
