package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadDefaults(t *testing.T) {
	cfg, err := Load("")
	if err != nil {
		t.Fatalf("Load(\"\") unexpected error: %v", err)
	}
	if cfg.Server.Port != 8080 {
		t.Fatalf("expected default port 8080, got %d", cfg.Server.Port)
	}
	if cfg.Server.Mode != "embedded" {
		t.Fatalf("expected default mode embedded, got %q", cfg.Server.Mode)
	}
	if cfg.Kafka.BatchSize != 200 {
		t.Fatalf("expected default batch size 200, got %d", cfg.Kafka.BatchSize)
	}
}

func TestLoadYAMLAndEnvOverrides(t *testing.T) {
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "config.yaml")
	yamlContent := `
server:
  port: 9090
  mode: production
  role: gateway
mysql:
  dsn: "user:pass@tcp(db:3306)/fg"
`
	if err := os.WriteFile(cfgPath, []byte(yamlContent), 0o600); err != nil {
		t.Fatalf("write temp config: %v", err)
	}

	t.Setenv("FLUXGATE_PORT", "18080")
	t.Setenv("FLUXGATE_REDIS_ADDR", "redis.internal:6379")
	t.Setenv("FLUXGATE_REDIS_PASSWORD", "redis-secret-123")
	t.Setenv("FLUXGATE_KAFKA_BROKERS", "k1:9092, k2:9092")
	t.Setenv("FLUXGATE_KAFKA_USAGE_TOPIC", "custom.usage.events")
	t.Setenv("FLUXGATE_KAFKA_WAL_DIR", "/var/lib/fluxgate/wal")
	t.Setenv("FLUXGATE_ADMIN_USERNAME", "ops-admin")
	t.Setenv("FLUXGATE_ADMIN_PASSWORD", "super-strong-pass")
	t.Setenv("FLUXGATE_LOG_FORMAT", "json")

	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load(%q) unexpected error: %v", cfgPath, err)
	}
	if cfg.Server.Port != 18080 {
		t.Fatalf("expected env override port 18080, got %d", cfg.Server.Port)
	}
	if cfg.Server.Mode != "production" || cfg.Server.Role != "gateway" {
		t.Fatalf("unexpected server mode/role: %+v", cfg.Server)
	}
	if cfg.MySQL.DSN != "user:pass@tcp(db:3306)/fg" {
		t.Fatalf("unexpected mysql dsn: %q", cfg.MySQL.DSN)
	}
	if cfg.Redis.Addr != "redis.internal:6379" || cfg.Redis.Password != "redis-secret-123" {
		t.Fatalf("unexpected redis config: %+v", cfg.Redis)
	}
	if len(cfg.Kafka.Brokers) != 2 || cfg.Kafka.Brokers[1] != "k2:9092" {
		t.Fatalf("unexpected kafka brokers: %+v", cfg.Kafka.Brokers)
	}
	if cfg.Kafka.UsageTopic != "custom.usage.events" || cfg.Kafka.WALDir != "/var/lib/fluxgate/wal" {
		t.Fatalf("unexpected kafka overrides: %+v", cfg.Kafka)
	}
	if cfg.Security.AdminUsername != "ops-admin" || cfg.Security.AdminPassword != "super-strong-pass" {
		t.Fatalf("unexpected admin overrides: %+v", cfg.Security)
	}
	if cfg.Log.Format != "json" {
		t.Fatalf("expected log format json, got %q", cfg.Log.Format)
	}
}

func TestValidateRejectsInvalidValues(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Server.Port = 70000
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected error for invalid port")
	}

	cfg = DefaultConfig()
	cfg.Server.Mode = "invalid"
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected error for invalid mode")
	}

	cfg = DefaultConfig()
	cfg.Security.ChannelAESKeyHex = "deadbeef"
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected error for short AES key")
	}
}

func TestLoadEmptyAndDisabledKafkaBrokers(t *testing.T) {
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "nokafka.yaml")
	yamlContent := `
server:
  mode: production
kafka:
  brokers: []
`
	if err := os.WriteFile(cfgPath, []byte(yamlContent), 0o600); err != nil {
		t.Fatalf("write temp config: %v", err)
	}

	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load empty kafka brokers: %v", err)
	}
	if len(cfg.Kafka.Brokers) != 0 {
		t.Fatalf("expected 0 kafka brokers from empty YAML list, got %v", cfg.Kafka.Brokers)
	}

	t.Setenv("FLUXGATE_KAFKA_BROKERS", "none")
	cfg2, err := Load("")
	if err != nil {
		t.Fatalf("Load with FLUXGATE_KAFKA_BROKERS=none: %v", err)
	}
	if len(cfg2.Kafka.Brokers) != 0 {
		t.Fatalf("expected 0 kafka brokers for none override, got %v", cfg2.Kafka.Brokers)
	}
}
