package config

import (
	"encoding/hex"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Config holds the complete runtime configuration for FluxGate.
type Config struct {
	Server   ServerConfig   `yaml:"server"`
	MySQL    MySQLConfig    `yaml:"mysql"`
	Redis    RedisConfig    `yaml:"redis"`
	Kafka    KafkaConfig    `yaml:"kafka"`
	Security SecurityConfig `yaml:"security"`
	Log      LogConfig      `yaml:"log"`
}

// ServerConfig configures the HTTP gateway and control plane server.
// WriteTimeout is intentionally omitted (remains 0) so long-lived SSE streams are never severed.
type ServerConfig struct {
	Host                     string `yaml:"host"`
	Port                     int    `yaml:"port"`
	Role                     string `yaml:"role"`
	Mode                     string `yaml:"mode"`
	ReadHeaderTimeoutMs      int    `yaml:"read_header_timeout_ms"`
	IdleTimeoutSec           int    `yaml:"idle_timeout_sec"`
	UpstreamHeaderTimeoutSec int    `yaml:"upstream_header_timeout_sec"`
	StreamIdleTimeoutSec     int    `yaml:"stream_idle_timeout_sec"`
	ShutdownTimeoutSec       int    `yaml:"shutdown_timeout_sec"`
}

// Address returns host:port listen address.
func (s ServerConfig) Address() string {
	return fmt.Sprintf("%s:%d", s.Host, s.Port)
}

// ReadHeaderTimeout returns the configured header read timeout duration.
func (s ServerConfig) ReadHeaderTimeout() time.Duration {
	return time.Duration(s.ReadHeaderTimeoutMs) * time.Millisecond
}

// IdleTimeout returns the HTTP keep-alive idle timeout duration.
func (s ServerConfig) IdleTimeout() time.Duration {
	return time.Duration(s.IdleTimeoutSec) * time.Second
}

// UpstreamHeaderTimeout returns the maximum wait for upstream HTTP response headers.
func (s ServerConfig) UpstreamHeaderTimeout() time.Duration {
	if s.UpstreamHeaderTimeoutSec <= 0 {
		return 180 * time.Second
	}
	return time.Duration(s.UpstreamHeaderTimeoutSec) * time.Second
}

// StreamIdleTimeout returns the max silence allowed between SSE stream reads before aborting a stalled stream.
func (s ServerConfig) StreamIdleTimeout() time.Duration {
	if s.StreamIdleTimeoutSec <= 0 {
		return 45 * time.Second
	}
	return time.Duration(s.StreamIdleTimeoutSec) * time.Second
}

// ShutdownTimeout returns the graceful HTTP shutdown drain grace period.
func (s ServerConfig) ShutdownTimeout() time.Duration {
	if s.ShutdownTimeoutSec <= 0 {
		return 30 * time.Second
	}
	return time.Duration(s.ShutdownTimeoutSec) * time.Second
}

// MySQLConfig configures database connectivity and pooling.
type MySQLConfig struct {
	DSN                string `yaml:"dsn"`
	MaxOpenConns       int    `yaml:"max_open_conns"`
	MaxIdleConns       int    `yaml:"max_idle_conns"`
	ConnMaxLifetimeSec int    `yaml:"conn_max_lifetime_sec"`
}

// RedisConfig configures Redis connectivity for rate limiting, quota, and pub/sub cache invalidation.
type RedisConfig struct {
	Addr     string `yaml:"addr"`
	Password string `yaml:"password"`
	DB       int    `yaml:"db"`
	PoolSize int    `yaml:"pool_size"`
}

// KafkaConfig configures asynchronous billing event streaming and local WAL fallback.
type KafkaConfig struct {
	Brokers         []string `yaml:"brokers"`
	UsageTopic      string   `yaml:"usage_topic"`
	WALDir          string   `yaml:"wal_dir"`
	BatchSize       int      `yaml:"batch_size"`
	FlushIntervalMs int      `yaml:"flush_interval_ms"`
}

// SecurityConfig configures JWT authentication, upstream secret encryption, and network hardening.
type SecurityConfig struct {
	JWTSecret          string   `yaml:"jwt_secret"`
	ChannelAESKeyHex   string   `yaml:"channel_aes_key_hex"`
	AdminUsername      string   `yaml:"admin_username"`
	AdminPassword      string   `yaml:"admin_password"`
	MetricsToken       string   `yaml:"metrics_token"`
	AdminCORSOrigins   []string `yaml:"admin_cors_origins"`
	OutboundAllowHosts []string `yaml:"outbound_allow_hosts"`
}

// LogConfig configures structured logging behavior.
type LogConfig struct {
	Level  string `yaml:"level"`
	Format string `yaml:"format"`
}

// DefaultConfig returns a Config populated with safe development defaults.
func DefaultConfig() *Config {
	return &Config{
		Server: ServerConfig{
			Host:                     "0.0.0.0",
			Port:                     8080,
			Role:                     "all",
			Mode:                     "embedded",
			ReadHeaderTimeoutMs:      10000,
			IdleTimeoutSec:           120,
			UpstreamHeaderTimeoutSec: 180,
			StreamIdleTimeoutSec:     45,
			ShutdownTimeoutSec:       30,
		},
		MySQL: MySQLConfig{
			DSN:                "root:fluxgate_root@tcp(127.0.0.1:3306)/fluxgate?charset=utf8mb4&parseTime=True&loc=Local",
			MaxOpenConns:       100,
			MaxIdleConns:       25,
			ConnMaxLifetimeSec: 300,
		},
		Redis: RedisConfig{
			Addr:     "127.0.0.1:6379",
			DB:       0,
			PoolSize: 128,
		},
		Kafka: KafkaConfig{
			Brokers:         []string{"127.0.0.1:9092"},
			UsageTopic:      "fluxgate.usage.events",
			WALDir:          "./data/wal",
			BatchSize:       200,
			FlushIntervalMs: 200,
		},
		Security: SecurityConfig{
			JWTSecret:        "fluxgate-dev-jwt-secret-change-in-production",
			ChannelAESKeyHex: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
			AdminUsername:    "admin",
			AdminPassword:    "fluxgate-admin-dev",
		},
		Log: LogConfig{
			Level:  "info",
			Format: "text",
		},
	}
}

// Load reads configuration from an optional YAML path, applies environment overrides,
// and validates the resulting configuration.
func Load(path string) (*Config, error) {
	cfg := DefaultConfig()
	if strings.TrimSpace(path) != "" {
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read config file %q: %w", path, err)
		}
		if err := yaml.Unmarshal(raw, cfg); err != nil {
			return nil, fmt.Errorf("parse config yaml %q: %w", path, err)
		}
	}

	if err := cfg.applyEnvOverrides(); err != nil {
		return nil, err
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

func (c *Config) applyEnvOverrides() error {
	if v := strings.TrimSpace(os.Getenv("FLUXGATE_MODE")); v != "" {
		c.Server.Mode = v
	}
	if v := strings.TrimSpace(os.Getenv("FLUXGATE_ROLE")); v != "" {
		c.Server.Role = v
	}
	if v := strings.TrimSpace(os.Getenv("FLUXGATE_HOST")); v != "" {
		c.Server.Host = v
	}
	if v := strings.TrimSpace(os.Getenv("FLUXGATE_PORT")); v != "" {
		port, err := strconv.Atoi(v)
		if err != nil {
			return fmt.Errorf("invalid FLUXGATE_PORT %q: %w", v, err)
		}
		c.Server.Port = port
	}
	if v := strings.TrimSpace(os.Getenv("FLUXGATE_UPSTREAM_HEADER_TIMEOUT_SEC")); v != "" {
		sec, err := strconv.Atoi(v)
		if err != nil || sec <= 0 {
			return fmt.Errorf("invalid FLUXGATE_UPSTREAM_HEADER_TIMEOUT_SEC %q", v)
		}
		c.Server.UpstreamHeaderTimeoutSec = sec
	}
	if v := strings.TrimSpace(os.Getenv("FLUXGATE_STREAM_IDLE_TIMEOUT_SEC")); v != "" {
		sec, err := strconv.Atoi(v)
		if err != nil || sec <= 0 {
			return fmt.Errorf("invalid FLUXGATE_STREAM_IDLE_TIMEOUT_SEC %q", v)
		}
		c.Server.StreamIdleTimeoutSec = sec
	}
	if v := strings.TrimSpace(os.Getenv("FLUXGATE_SHUTDOWN_TIMEOUT_SEC")); v != "" {
		sec, err := strconv.Atoi(v)
		if err != nil || sec <= 0 {
			return fmt.Errorf("invalid FLUXGATE_SHUTDOWN_TIMEOUT_SEC %q", v)
		}
		c.Server.ShutdownTimeoutSec = sec
	}
	if v := strings.TrimSpace(os.Getenv("FLUXGATE_MYSQL_DSN")); v != "" {
		c.MySQL.DSN = v
	}
	if v := strings.TrimSpace(os.Getenv("FLUXGATE_REDIS_ADDR")); v != "" {
		c.Redis.Addr = v
	}
	if v := strings.TrimSpace(os.Getenv("FLUXGATE_REDIS_PASSWORD")); v != "" {
		c.Redis.Password = v
	}
	if v := strings.TrimSpace(os.Getenv("FLUXGATE_KAFKA_BROKERS")); v != "" {
		switch strings.ToLower(v) {
		case "none", "disabled", "off":
			c.Kafka.Brokers = nil
		default:
			parts := strings.Split(v, ",")
			brokers := make([]string, 0, len(parts))
			for _, p := range parts {
				if trimmed := strings.TrimSpace(p); trimmed != "" {
					brokers = append(brokers, trimmed)
				}
			}
			if len(brokers) > 0 {
				c.Kafka.Brokers = brokers
			}
		}
	}
	if v := strings.TrimSpace(os.Getenv("FLUXGATE_KAFKA_USAGE_TOPIC")); v != "" {
		c.Kafka.UsageTopic = v
	}
	if v := strings.TrimSpace(os.Getenv("FLUXGATE_KAFKA_WAL_DIR")); v != "" {
		c.Kafka.WALDir = v
	}
	if v := strings.TrimSpace(os.Getenv("FLUXGATE_JWT_SECRET")); v != "" {
		c.Security.JWTSecret = v
	}
	if v := strings.TrimSpace(os.Getenv("FLUXGATE_CHANNEL_AES_KEY_HEX")); v != "" {
		c.Security.ChannelAESKeyHex = v
	}
	if v := strings.TrimSpace(os.Getenv("FLUXGATE_ADMIN_USERNAME")); v != "" {
		c.Security.AdminUsername = v
	}
	if v := strings.TrimSpace(os.Getenv("FLUXGATE_ADMIN_PASSWORD")); v != "" {
		c.Security.AdminPassword = v
	}
	if v := strings.TrimSpace(os.Getenv("FLUXGATE_METRICS_TOKEN")); v != "" {
		c.Security.MetricsToken = v
	}
	if v := strings.TrimSpace(os.Getenv("FLUXGATE_ADMIN_CORS_ORIGINS")); v != "" {
		c.Security.AdminCORSOrigins = splitCSV(v)
	}
	if v := strings.TrimSpace(os.Getenv("FLUXGATE_OUTBOUND_ALLOW_HOSTS")); v != "" {
		c.Security.OutboundAllowHosts = splitCSV(v)
	}
	if v := strings.TrimSpace(os.Getenv("FLUXGATE_LOG_LEVEL")); v != "" {
		c.Log.Level = v
	}
	if v := strings.TrimSpace(os.Getenv("FLUXGATE_LOG_FORMAT")); v != "" {
		c.Log.Format = v
	}
	return nil
}

// Validate enforces structural and security invariants on the loaded configuration.
func (c *Config) Validate() error {
	if c.Server.Port <= 0 || c.Server.Port > 65535 {
		return fmt.Errorf("server.port must be between 1 and 65535, got %d", c.Server.Port)
	}
	switch c.Server.Mode {
	case "embedded", "production":
	default:
		return fmt.Errorf("server.mode must be 'embedded' or 'production', got %q", c.Server.Mode)
	}
	switch c.Server.Role {
	case "all", "gateway", "worker":
	default:
		return fmt.Errorf("server.role must be 'all', 'gateway', or 'worker', got %q", c.Server.Role)
	}
	if strings.TrimSpace(c.Security.JWTSecret) == "" {
		return fmt.Errorf("security.jwt_secret must not be empty")
	}
	keyBytes, err := hex.DecodeString(strings.TrimSpace(c.Security.ChannelAESKeyHex))
	if err != nil || len(keyBytes) != 32 {
		return fmt.Errorf("security.channel_aes_key_hex must be a 64-char hex string (32 bytes)")
	}
	return nil
}

func splitCSV(raw string) []string {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}
