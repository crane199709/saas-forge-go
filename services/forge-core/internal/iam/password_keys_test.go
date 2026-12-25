package iam_test

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/crane199709/saas-forge-go/sdk/auth"
	"github.com/crane199709/saas-forge-go/sdk/authctx"
	"github.com/crane199709/saas-forge-go/services/forge-core/internal/iam"
	"github.com/lestrrat-go/jwx/v3/jwt"
)

func TestPasswordHasherArgon2id(t *testing.T) {
	hasher, err := iam.NewPasswordHasher(iam.FastTestArgon2Params())
	if err != nil {
		t.Fatalf("NewPasswordHasher: %v", err)
	}

	h1, err := hasher.Hash("S3cure!Pass#2026")
	if err != nil {
		t.Fatalf("Hash 1: %v", err)
	}
	h2, err := hasher.Hash("S3cure!Pass#2026")
	if err != nil {
		t.Fatalf("Hash 2: %v", err)
	}

	if !strings.HasPrefix(h1, "$argon2id$v=19$") {
		t.Fatalf("expected argon2id PHC prefix, got %q", h1)
	}
	if h1 == h2 {
		t.Fatalf("expected unique random salt per hash, got identical hashes")
	}
	if !hasher.Verify("S3cure!Pass#2026", h1) {
		t.Fatal("expected valid password to verify true")
	}
	if hasher.Verify("WrongPassword!", h1) {
		t.Fatal("expected wrong password to verify false")
	}
	for _, malformed := range []string{"", "$bcrypt$foo", "$argon2id$v=18$m=8192,t=1,p=1$aa$bb", "$argon2id$v=19$bad$aa$bb"} {
		if hasher.Verify("S3cure!Pass#2026", malformed) {
			t.Errorf("expected malformed hash %q to fail verification", malformed)
		}
	}
	if _, err := hasher.Hash(""); err == nil {
		t.Fatal("expected empty password hash to return error")
	}
	// 验证 DummyVerify 不会 panic。
	hasher.DummyVerify("nonexistent-account-password")
}

func TestRealmSignerMinimalClaimsAndDualRealmIsolation(t *testing.T) {
	tenantSigner, err := iam.GenerateEphemeralRealmSigner(authctx.RealmTenant, "https://auth.example.com/iam", "tenant-k1")
	if err != nil {
		t.Fatalf("GenerateEphemeralRealmSigner(tenant): %v", err)
	}
	platformSigner, err := iam.GenerateEphemeralRealmSigner(authctx.RealmPlatform, "https://auth.example.com/platform", "platform-k1")
	if err != nil {
		t.Fatalf("GenerateEphemeralRealmSigner(platform): %v", err)
	}

	now := time.Now().UTC()
	tenantRaw, err := tenantSigner.SignAccessToken(iam.AccessTokenClaims{
		Subject:           "01950000-0000-7000-8000-000000000101",
		SessionID:         "01950000-0000-7000-8000-000000000201",
		IdentityID:        "01950000-0000-7000-8000-000000000101",
		MembershipID:      "01950000-0000-7000-8000-000000000301",
		MembershipVersion: 2,
		ActiveTenantID:    "01950000-0000-7000-8000-000000000401",
		Scope:             "tenant",
		ClientID:          "tenant-shell",
	}, now, 10*time.Minute)
	if err != nil {
		t.Fatalf("SignAccessToken(tenant): %v", err)
	}

	platformRaw, err := platformSigner.SignAccessToken(iam.AccessTokenClaims{
		Subject:         "01950000-0000-7000-8000-000000000901",
		SessionID:       "01950000-0000-7000-8000-000000000902",
		OperatorID:      "01950000-0000-7000-8000-000000000901",
		OperatorVersion: 4,
		Scope:           "platform",
		ClientID:        "platform-shell",
	}, now, 10*time.Minute)
	if err != nil {
		t.Fatalf("SignAccessToken(platform): %v", err)
	}

	// 验证 Access Token 载荷不包含完整权限列表（permissions / roles）。
	for name, raw := range map[string]string{"tenant": tenantRaw, "platform": platformRaw} {
		parsed, parseErr := jwt.Parse([]byte(raw), jwt.WithVerify(false), jwt.WithValidate(false))
		if parseErr != nil {
			t.Fatalf("parse %s jwt: %v", name, parseErr)
		}
		var unused any
		for _, forbidden := range []string{"permissions", "permission_codes", "roles"} {
			if err := parsed.Get(forbidden, &unused); err == nil {
				t.Errorf("%s access token unexpectedly contains %q claim", name, forbidden)
			}
		}
	}

	// 验证双 Realm 公钥集可被 sdk/auth.Verifier 正确验签且严格隔离。
	verifier, err := auth.NewVerifier(
		auth.RealmConfig{Realm: authctx.RealmTenant, Issuer: tenantSigner.Issuer(), StaticSet: tenantSigner.PublicKeySet()},
		auth.RealmConfig{Realm: authctx.RealmPlatform, Issuer: platformSigner.Issuer(), StaticSet: platformSigner.PublicKeySet()},
	)
	if err != nil {
		t.Fatalf("auth.NewVerifier: %v", err)
	}

	tp, err := verifier.Verify(t.Context(), tenantRaw, authctx.RealmTenant)
	if err != nil {
		t.Fatalf("verify tenant token: %v", err)
	}
	if tp.ActiveTenantID != "01950000-0000-7000-8000-000000000401" || tp.MembershipVersion != 2 {
		t.Fatalf("unexpected tenant principal: %+v", tp)
	}
	if _, err := verifier.Verify(t.Context(), tenantRaw, authctx.RealmPlatform); err == nil {
		t.Fatal("expected tenant token to be rejected for platform realm")
	}

	pp, err := verifier.Verify(t.Context(), platformRaw, authctx.RealmPlatform)
	if err != nil {
		t.Fatalf("verify platform token: %v", err)
	}
	if pp.OperatorID != "01950000-0000-7000-8000-000000000901" || pp.OperatorVersion != 4 {
		t.Fatalf("unexpected platform principal: %+v", pp)
	}
	if _, err := verifier.Verify(t.Context(), platformRaw, authctx.RealmTenant); err == nil {
		t.Fatal("expected platform token to be rejected for tenant realm")
	}

	// 验证 PublicJWKSJSON 仅输出公钥，不泄露私钥字段（d/p/q/dp/dq/qi）。
	var jwksObj map[string][]map[string]any
	if err := json.Unmarshal(tenantSigner.PublicJWKSJSON(), &jwksObj); err != nil {
		t.Fatalf("unmarshal tenant jwks: %v", err)
	}
	if len(jwksObj["keys"]) != 1 {
		t.Fatalf("expected 1 jwk key, got %d", len(jwksObj["keys"]))
	}
	for _, secretField := range []string{"d", "p", "q", "dp", "dq", "qi"} {
		if _, leaked := jwksObj["keys"][0][secretField]; leaked {
			t.Fatalf("jwks leaked private key field %q", secretField)
		}
	}

	// 顺带验证 S256 challenge 长度与标准算法匹配。
	verifierStr := strings.Repeat("a", 43)
	sum := sha256.Sum256([]byte(verifierStr))
	if gotLen := len(base64.RawURLEncoding.EncodeToString(sum[:])); gotLen != 43 {
		t.Fatalf("unexpected S256 challenge length %d", gotLen)
	}
}
