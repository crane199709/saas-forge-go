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

// dbConfig 和 sampleConfig 是测试用的强类型配置结构体，演示 yaml/env/required/default tag 的组合用法。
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

// Validate 实现 config.Validator 接口，用于校验业务级配置约束。
func (c sampleConfig) Validate() error {
	if c.Database.MaxConns <= 0 {
		return errors.New("database.max_conns must be positive")
	}
	return nil
}

// mapEnv 将内存 map 包装为环境变量查找函数，避免测试污染或依赖宿主机真实环境变量。
func mapEnv(values map[string]string) func(string) (string, bool) {
	return func(key string) (string, bool) {
		v, ok := values[key]
		return v, ok
	}
}

// TestLoad_FailsFastWhenRequiredFieldsMissing 验证缺失必填项时会一次性汇总所有缺失的环境变量并快速失败。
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

// TestLoad_RejectsWhitespaceOnlyRequiredValues 验证必填字段仅包含空白字符时仍会被判为空值。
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

// TestLoad_MergesYAMLWithEnvOverrideAndDefaults 验证配置合并优先级：环境变量 > YAML > default tag。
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

// TestLoad_RejectsSecretWithDefaultTag 验证 Secret 类型声明 default tag 会直接报错，杜绝硬编码密钥。
func TestLoad_RejectsSecretWithDefaultTag(t *testing.T) {
	type badConfig struct {
		SigningKey config.Secret `env:"SIGNING_KEY" default:"hardcoded-secret"`
	}
	_, err := config.Load[badConfig](config.WithEnvLookup(mapEnv(map[string]string{})))
	if err == nil {
		t.Fatal("expected error when Secret field declares a default tag")
	}
}

// TestLoad_RunsCustomValidateHook 验证 Load 会自动执行结构体实现的 Validate() 方法。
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

// TestSecret_RedactsInStringJSONAndSlog 验证 Secret 在 String()、JSON 序列化和 slog 日志中均自动脱敏。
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

// TestMustLoad_PanicsOnFailure 验证 MustLoad 遇到配置加载失败时会触发 panic（通过 defer + recover 捕获验证）。
func TestMustLoad_PanicsOnFailure(t *testing.T) {
	defer func() {
		if r := recover(); r == nil {
			t.Fatal("expected MustLoad to panic on missing required config")
		}
	}()
	_ = config.MustLoad[sampleConfig](config.WithEnvLookup(mapEnv(map[string]string{})))
}

// TestLoad_PreservesExplicitZeroValuesOverDefaultsAndPopulatesPointerSubStruct 验证：
// 1. YAML/环境变量中显式提供的零值（false、0、0s）不会被 default tag 覆盖；
// 2. 指针嵌套结构体在存在对应环境变量时会被自动初始化。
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

	// 来自 YAML 和环境变量的显式零值不得被 default tag 覆写。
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

// TestLoad_InvalidEnvValueReportsSingleParseErrorWithoutMissingNoise 验证环境变量格式解析失败时，
// 只报告解析错误，不附带误导性的“缺失或为空”噪声。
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
