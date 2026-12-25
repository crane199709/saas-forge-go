package iam

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/crane199709/saas-forge-go/sdk/auth"
	"github.com/crane199709/saas-forge-go/sdk/authctx"
	"github.com/crane199709/saas-forge-go/sdk/db"
	"github.com/lestrrat-go/jwx/v3/jwa"
	"github.com/lestrrat-go/jwx/v3/jwk"
	"github.com/lestrrat-go/jwx/v3/jwt"
)

const minRSABitSize = 2048

// AccessTokenClaims 描述签发短期 Access Token 所需的最小主体与会话声明（严禁塞入完整权限明细）。
type AccessTokenClaims struct {
	Subject           string // 标准 sub 声明（Tenant Realm 为 IdentityID，Platform Realm 为 OperatorID）
	SessionID         string // 会话族标识（sid），用于单会话登出与重放撤销联动网关即时失效
	IdentityID        string // 仅 Tenant Realm 填充
	MembershipID      string // 仅 Tenant Realm 填充
	MembershipVersion int64  // 仅 Tenant Realm 填充
	ActiveTenantID    string // 仅 Tenant Realm 填充
	OperatorID        string // 仅 Platform Realm 填充
	OperatorVersion   int64  // 仅 Platform Realm 填充
	Scope             string // 可选 OAuth2 scope 声明
	ClientID          string // 签发目标 OAuth2 client_id
	Nonce             string // 可选 OIDC nonce 声明（授权请求传入时透传以防重放）
}

// RealmSigner 封装单个 Realm（Platform Realm 或 Tenant Realm）独立的 RS256 签名密钥、Issuer 与公钥 JWKS。
type RealmSigner struct {
	realm      authctx.Realm
	issuer     string
	kid        string
	audience   string
	privateKey jwk.Key
	publicSet  jwk.Set
	jwksJSON   []byte
}

// NewRealmSignerFromPEM 从 RSA PEM 私钥（兼容 PKCS#1 与 PKCS#8）构造单 Realm 签名器。
func NewRealmSignerFromPEM(realm authctx.Realm, issuer, kid, audience string, privateKeyPEM []byte) (*RealmSigner, error) {
	rawKey, err := parseRSAPrivateKeyPEM(privateKeyPEM)
	if err != nil {
		return nil, err
	}
	return newRealmSigner(realm, issuer, kid, audience, rawKey)
}

// GenerateEphemeralRealmSigner 生成临时 2048 位 RSA 密钥对并构造 RealmSigner，仅供集成测试与单元测试使用。
func GenerateEphemeralRealmSigner(realm authctx.Realm, issuer, kid string) (*RealmSigner, error) {
	rawKey, err := rsa.GenerateKey(rand.Reader, minRSABitSize)
	if err != nil {
		return nil, fmt.Errorf("iam: generate ephemeral rsa key: %w", err)
	}
	return newRealmSigner(realm, issuer, kid, "", rawKey)
}

func newRealmSigner(realm authctx.Realm, issuer, kid, audience string, rawKey *rsa.PrivateKey) (*RealmSigner, error) {
	if realm != authctx.RealmTenant && realm != authctx.RealmPlatform {
		return nil, fmt.Errorf("iam: unsupported realm %q", realm)
	}
	issuer = strings.TrimRight(strings.TrimSpace(issuer), "/")
	if issuer == "" {
		return nil, fmt.Errorf("iam: issuer is required for realm %q", realm)
	}
	kid = strings.TrimSpace(kid)
	if kid == "" {
		return nil, fmt.Errorf("iam: key id (kid) is required for realm %q", realm)
	}
	if rawKey == nil || rawKey.N.BitLen() < minRSABitSize {
		return nil, fmt.Errorf("iam: rsa private key must be at least %d bits", minRSABitSize)
	}

	priv, err := jwk.Import(rawKey)
	if err != nil {
		return nil, fmt.Errorf("iam: import rsa private jwk: %w", err)
	}
	if err := priv.Set(jwk.KeyIDKey, kid); err != nil {
		return nil, fmt.Errorf("iam: set private jwk kid: %w", err)
	}
	if err := priv.Set(jwk.AlgorithmKey, jwa.RS256()); err != nil {
		return nil, fmt.Errorf("iam: set private jwk alg: %w", err)
	}
	if err := priv.Set(jwk.KeyUsageKey, jwk.ForSignature); err != nil {
		return nil, fmt.Errorf("iam: set private jwk use: %w", err)
	}

	pub, err := priv.PublicKey()
	if err != nil {
		return nil, fmt.Errorf("iam: derive public jwk: %w", err)
	}
	pubSet := jwk.NewSet()
	if err := pubSet.AddKey(pub); err != nil {
		return nil, fmt.Errorf("iam: add public key to jwks set: %w", err)
	}

	jwksBytes, err := json.Marshal(pubSet)
	if err != nil {
		return nil, fmt.Errorf("iam: marshal public jwks: %w", err)
	}

	return &RealmSigner{
		realm:      realm,
		issuer:     issuer,
		kid:        kid,
		audience:   strings.TrimSpace(audience),
		privateKey: priv,
		publicSet:  pubSet,
		jwksJSON:   jwksBytes,
	}, nil
}

// Realm 返回当前签名器所属的域（Realm）。
func (s *RealmSigner) Realm() authctx.Realm {
	return s.realm
}

// Issuer 返回当前 Realm 的规范化签发者 URL（无尾部斜杠）。
func (s *RealmSigner) Issuer() string {
	return s.issuer
}

// Audience 返回当前 Realm 配置的可选受众标识。
func (s *RealmSigner) Audience() string {
	return s.audience
}

// PublicKeySet 返回当前 Realm 仅含公钥的 jwk.Set，用于构造本服务内嵌的 auth.Verifier。
func (s *RealmSigner) PublicKeySet() jwk.Set {
	return s.publicSet
}

// PublicJWKSJSON 返回预序列化的 RFC 7517 JWKS JSON 副本。
func (s *RealmSigner) PublicJWKSJSON() []byte {
	cp := make([]byte, len(s.jwksJSON))
	copy(cp, s.jwksJSON)
	return cp
}

// SignAccessToken 使用当前 Realm 独立的 RS256 私钥签发短期 Access Token。
// 令牌严格限制仅包含身份、会话与版本号声明，绝不嵌入完整权限列表。
func (s *RealmSigner) SignAccessToken(c AccessTokenClaims, now time.Time, ttl time.Duration) (string, error) {
	if strings.TrimSpace(c.Subject) == "" {
		return "", errors.New("iam: access token subject is required")
	}
	if strings.TrimSpace(c.SessionID) == "" {
		return "", errors.New("iam: access token session id (sid) is required")
	}
	if ttl <= 0 {
		return "", errors.New("iam: access token ttl must be positive")
	}

	jti, err := db.NewUUIDv7()
	if err != nil {
		return "", fmt.Errorf("iam: generate jwt jti: %w", err)
	}

	builder := jwt.NewBuilder().
		Issuer(s.issuer).
		Subject(c.Subject).
		JwtID(jti.String()).
		IssuedAt(now.UTC()).
		Expiration(now.UTC().Add(ttl)).
		Claim(auth.ClaimRealm, string(s.realm)).
		Claim(auth.ClaimSessionID, c.SessionID)

	if s.audience != "" {
		builder = builder.Audience([]string{s.audience})
	}
	if strings.TrimSpace(c.Scope) != "" {
		builder = builder.Claim("scope", strings.TrimSpace(c.Scope))
	}
	if strings.TrimSpace(c.ClientID) != "" {
		builder = builder.Claim("client_id", strings.TrimSpace(c.ClientID))
	}
	if strings.TrimSpace(c.Nonce) != "" {
		builder = builder.Claim("nonce", strings.TrimSpace(c.Nonce))
	}

	switch s.realm {
	case authctx.RealmTenant:
		if c.ActiveTenantID == "" || c.MembershipID == "" || c.MembershipVersion <= 0 || c.IdentityID == "" {
			return "", errors.New("iam: tenant access token missing required membership or tenant claims")
		}
		builder = builder.
			Claim(auth.ClaimTenantID, c.ActiveTenantID).
			Claim(auth.ClaimIdentityID, c.IdentityID).
			Claim(auth.ClaimMembershipID, c.MembershipID).
			Claim(auth.ClaimMembershipVersion, c.MembershipVersion)
	case authctx.RealmPlatform:
		if c.OperatorID == "" || c.OperatorVersion <= 0 {
			return "", errors.New("iam: platform access token missing required operator claims")
		}
		builder = builder.
			Claim(auth.ClaimOperatorID, c.OperatorID).
			Claim(auth.ClaimOperatorVersion, c.OperatorVersion)
	}

	tok, err := builder.Build()
	if err != nil {
		return "", fmt.Errorf("iam: build access token: %w", err)
	}
	signed, err := jwt.Sign(tok, jwt.WithKey(jwa.RS256(), s.privateKey))
	if err != nil {
		return "", fmt.Errorf("iam: sign access token: %w", err)
	}
	return string(signed), nil
}

func parseRSAPrivateKeyPEM(pemBytes []byte) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil, errors.New("iam: invalid rsa private key pem")
	}
	if key, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return key, nil
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("iam: parse rsa private key (pkcs1/pkcs8): %w", err)
	}
	rsaKey, ok := parsed.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("iam: private key pem is not an RSA key")
	}
	return rsaKey, nil
}
