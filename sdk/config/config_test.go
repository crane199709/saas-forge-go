package config_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/crane199709/saas-forge-go/sdk/config"
)

type dbConfig struct {
	AppDSN      config.Secret `yaml:"app_dsn" env:"DB_APP_DSN" required:"true"`
	MigratorDSN config.Secret `yaml:"migrator_dsn" env:"DB_MIGRATOR_DSN" required:"true"`
	MaxConns    int           `yaml:"max_conns" env:"DB_MAX_CONNS" default:"10"`
}

type sampleConfig struct {
	ListenAddr   string        `yaml:"listen_addr" env:"LISTEN_ADDR" required:"true"`
	ReadTimeout  time.Duration `yaml:"read_timeout" env:"READ_TIMEOUT" default:"5s"`
	AllowOrigins []string      `yaml:"allow_origins" env:"ALLOW_ORIGINS"`
	Debug        bool          `yaml:"debug" env:"DEBUG" default:"false"`
	Database     dbConfig      `yaml:"database"`
}

func (c sampleConfig) Validate() error {
	if c.Database.MaxConns <= 0 {
		return errors.New("database.max_conns must be positive")
	}
	return nil
}

func mapEnv(values map[string]string) func(string) (string, bool) {
	return func(key string) (string, bool) {
		v, ok := values[key]
		return v, ok
	}
}

func TestLoad_FailsFastWhenRequiredFieldsMissing(t *testing.T) {
	_, err := config.Load[sampleConfig](config.WithEnvLookup(mapEnv(map[string]string{})))
	if err == nil {
		t.Fatal("expected error when required fields are missing, got nil")
	}
	msg := err.Error()
	for _, field := range []string{"LISTEN_ADDR", "DB_APP_DSN", "DB_MIGRATOR_DSN"} {
		if !strings.Contains(msg, field) {
			t.Errorf("expected error to mention missing env %q, got: %s", field, msg)
		}
	}
}

func TestLoad_RejectsWhitespaceOnlyRequiredValues(t *testing.T) {
	_, err := config.Load[sampleConfig](config.WithEnvLookup(mapEnv(map[string]string{
		"LISTEN_ADDR":     "   ",
		"DB_APP_DSN":      "postgres://app:pw@localhost:5432/db",
		"DB_MIGRATOR_DSN": "postgres://mig:pw@localhost:5432/db",
	})))
	if err == nil {
		t.Fatal("expected error when required field is whitespace-only")
	}
}

func TestLoad_MergesYAMLWithEnvOverrideAndDefaults(t *testing.T) {
	yamlData := []byte(`
listen_addr: ":8080"
allow_origins:
  - "https://a.example.com"
database:
  app_dsn: "postgres://from-yaml@localhost:5432/app"
  migrator_dsn: "postgres://mig@localhost:5432/app"
  max_conns: 25
`)
	cfg, err := config.Load[sampleConfig](
		config.WithYAMLBytes(yamlData),
		config.WithEnvLookup(mapEnv(map[string]string{
			"DB_APP_DSN":    "postgres://from-env@localhost:5432/app",
			"ALLOW_ORIGINS": "https://one.example.com, https://two.example.com",
			"DEBUG":         "true",
		})),
	)
	if err != nil {
		t.Fatalf("unexpected load error: %v", err)
	}
	if cfg.ListenAddr != ":8080" {
		t.Errorf("ListenAddr = %q, want :8080", cfg.ListenAddr)
	}
	if cfg.Database.AppDSN.Value() != "postgres://from-env@localhost:5432/app" {
		t.Errorf("AppDSN = %q, want env override", cfg.Database.AppDSN.Value())
	}
	if cfg.Database.MaxConns != 25 {
		t.Errorf("MaxConns = %d, want 25", cfg.Database.MaxConns)
	}
	if cfg.ReadTimeout != 5*time.Second {
		t.Errorf("ReadTimeout = %v, want 5s", cfg.ReadTimeout)
	}
	if !cfg.Debug {
		t.Errorf("Debug = false, want true")
	}
	if len(cfg.AllowOrigins) != 2 || cfg.AllowOrigins[0] != "https://one.example.com" || cfg.AllowOrigins[1] != "https://two.example.com" {
		t.Errorf("AllowOrigins = %#v, want 2 trimmed origins", cfg.AllowOrigins)
	}
}

func TestLoad_RejectsSecretWithDefaultTag(t *testing.T) {
	type badConfig struct {
		SigningKey config.Secret `env:"SIGNING_KEY" default:"hardcoded-secret"`
	}
	_, err := config.Load[badConfig](config.WithEnvLookup(mapEnv(map[string]string{})))
	if err == nil {
		t.Fatal("expected error when Secret field declares a default tag")
	}
}

func TestLoad_RunsCustomValidateHook(t *testing.T) {
	_, err := config.Load[sampleConfig](config.WithEnvLookup(mapEnv(map[string]string{
		"LISTEN_ADDR":     ":8080",
		"DB_APP_DSN":      "postgres://app@localhost:5432/app",
		"DB_MIGRATOR_DSN": "postgres://mig@localhost:5432/app",
		"DB_MAX_CONNS":    "-1",
	})))
	if err == nil || !strings.Contains(err.Error(), "must be positive") {
		t.Fatalf("expected validation error, got: %v", err)
	}
}

func TestSecret_RedactsInStringJSONAndSlog(t *testing.T) {
	raw := "super-secret-value-123"
	sec := config.Secret(raw)

	if sec.String() == raw || sec.String() != "[REDACTED]" {
		t.Errorf("String() = %q, want [REDACTED]", sec.String())
	}
	if sec.Value() != raw {
		t.Errorf("Value() = %q, want raw secret", sec.Value())
	}

	encoded, err := json.Marshal(struct {
		Key config.Secret `json:"key"`
	}{Key: sec})
	if err != nil {
		t.Fatalf("json.Marshal failed: %v", err)
	}
	if strings.Contains(string(encoded), raw) {
		t.Errorf("json output leaked secret: %s", string(encoded))
	}

	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))
	logger.Info("loaded", "dsn", sec)
	if strings.Contains(buf.String(), raw) {
		t.Errorf("slog output leaked secret: %s", buf.String())
	}
}

func TestMustLoad_PanicsOnFailure(t *testing.T) {
	defer func() {
		if r := recover(); r == nil {
			t.Fatal("expected MustLoad to panic on missing required config")
		}
	}()
	_ = config.MustLoad[sampleConfig](config.WithEnvLookup(mapEnv(map[string]string{})))
}

func TestLoad_PreservesExplicitZeroValuesOverDefaultsAndPopulatesPointerSubStruct(t *testing.T) {
	type tlsConfig struct {
		Enabled bool `yaml:"enabled" env:"TLS_ENABLED" default:"true"`
		Port    int  `yaml:"port" env:"TLS_PORT" default:"443"`
	}
	type zeroTestConfig struct {
		EnableCache bool          `yaml:"enable_cache" env:"ENABLE_CACHE" default:"true"`
		RetryCount  int           `yaml:"retry_count" env:"RETRY_COUNT" default:"3"`
		Timeout     time.Duration `yaml:"timeout" env:"TIMEOUT" default:"5s"`
		TLS         *tlsConfig    `yaml:"tls"`
	}

	// Explicit zero values from YAML and env must NOT be overwritten by default tags.
	cfg, err := config.Load[zeroTestConfig](
		config.WithYAMLBytes([]byte("enable_cache: false\nretry_count: 0\n")),
		config.WithEnvLookup(mapEnv(map[string]string{
			"TIMEOUT":     "0s",
			"TLS_ENABLED": "false",
		})),
	)
	if err != nil {
		t.Fatalf("unexpected load error: %v", err)
	}
	if cfg.EnableCache {
		t.Error("EnableCache = true, want explicit YAML false")
	}
	if cfg.RetryCount != 0 {
		t.Errorf("RetryCount = %d, want explicit YAML 0", cfg.RetryCount)
	}
	if cfg.Timeout != 0 {
		t.Errorf("Timeout = %v, want explicit env 0s", cfg.Timeout)
	}
	if cfg.TLS == nil || cfg.TLS.Enabled || cfg.TLS.Port != 443 {
		t.Errorf("TLS = %+v, want non-nil {Enabled:false Port:443}", cfg.TLS)
	}
}

func TestLoad_InvalidEnvValueReportsSingleParseErrorWithoutMissingNoise(t *testing.T) {
	type intReqConfig struct {
		Port int `env:"PORT" required:"true"`
	}
	_, err := config.Load[intReqConfig](config.WithEnvLookup(mapEnv(map[string]string{
		"PORT": "not-a-number",
	})))
	if err == nil {
		t.Fatal("expected parse error")
	}
	if strings.Contains(err.Error(), "missing or empty") {
		t.Errorf("unexpected misleading missing-or-empty message alongside parse error: %v", err)
	}
}
