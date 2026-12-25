package server_test

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"strings"
	"testing"

	"github.com/crane199709/saas-forge-go/sdk/authctx"
	sdkcfg "github.com/crane199709/saas-forge-go/sdk/config"
	"github.com/crane199709/saas-forge-go/services/forge-core/internal/server"
)

func generateRSAPEM(t *testing.T) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}
	return string(pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(key),
	}))
}

func indentPEM(pemText string, spaces int) string {
	pad := strings.Repeat(" ", spaces)
	lines := strings.Split(strings.TrimSpace(pemText), "\n")
	for i := range lines {
		lines[i] = pad + lines[i]
	}
	return strings.Join(lines, "\n")
}

func TestLoadConfigValidationAndSignerBuild(t *testing.T) {
	tenantPEM := generateRSAPEM(t)
	platformPEM := generateRSAPEM(t)

	validYAML := `
server:
  listen_addr: ":8101"
database:
  migrator_dsn: "postgres://core_migrator:secret@127.0.0.1:5432/forge?sslmode=disable"
  app_dsn: "postgres://core_app:secret@127.0.0.1:5432/forge?sslmode=disable"
redis:
  addr: "127.0.0.1:6379"
auth:
  tenant:
    issuer: "http://localhost:8080/iam"
    key_id: "tenant-k1"
    private_key_pem: |
` + indentPEM(tenantPEM, 6) + `
    clients:
      - client_id: "tenant-shell"
        redirect_uris: ["http://localhost:5173/callback"]
  platform:
    issuer: "http://localhost:8080/platform"
    key_id: "platform-k1"
    private_key_pem: |
` + indentPEM(platformPEM, 6) + `
    clients:
      - client_id: "platform-shell"
        redirect_uris: ["http://localhost:5174/callback"]
`

	cfg, err := server.LoadConfig(sdkcfg.WithYAMLBytes([]byte(validYAML)))
	if err != nil {
		t.Fatalf("LoadConfig valid yaml failed: %v", err)
	}
	if _, err := cfg.Auth.Tenant.BuildRealmSigner(authctx.RealmTenant); err != nil {
		t.Fatalf("BuildRealmSigner(tenant): %v", err)
	}
	if _, err := cfg.Auth.Platform.BuildRealmSigner(authctx.RealmPlatform); err != nil {
		t.Fatalf("BuildRealmSigner(platform): %v", err)
	}

	// 双 Realm 使用相同 issuer 必须被配置校验拦截。
	sameIssuerYAML := strings.Replace(validYAML, "http://localhost:8080/platform", "http://localhost:8080/iam", 1)
	if _, err := server.LoadConfig(sdkcfg.WithYAMLBytes([]byte(sameIssuerYAML))); err == nil {
		t.Fatal("expected duplicate tenant/platform issuer to fail validation")
	}

	// 缺失数据库迁移 DSN 必须直接启动失败（不在代码中提供隐式默认值）。
	missingDSNYAML := strings.Replace(validYAML, `migrator_dsn: "postgres://core_migrator:secret@127.0.0.1:5432/forge?sslmode=disable"`, "", 1)
	if _, err := server.LoadConfig(sdkcfg.WithYAMLBytes([]byte(missingDSNYAML))); err == nil {
		t.Fatal("expected missing migrator_dsn to fail validation")
	}
}
