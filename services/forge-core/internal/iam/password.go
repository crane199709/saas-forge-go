// Package iam 实现 forge-core 的双 Realm（Platform Realm 与 Tenant Realm）OAuth2.1 + PKCE 认证、
// OIDC Discovery / JWKS、Refresh Token 严格轮换防重放、Tenant Switch 与 Redis 即时失效状态维护。
package iam

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/crypto/argon2"
)

// Argon2Params 配置 Argon2id 密码哈希算法的内存、时间与并行度参数。
type Argon2Params struct {
	MemoryKiB uint32 // 内存占用（单位 KiB），生产推荐至少 64 MiB（65536 KiB）
	Time      uint32 // 迭代轮次
	Threads   uint8  // 并行线程数
	SaltLen   uint32 // 随机盐字节长度（建议 16 字节）
	KeyLen    uint32 // 派生密钥字节长度（建议 32 字节）
}

// DefaultArgon2Params 返回符合 OWASP 推荐基线的 Argon2id 参数。
func DefaultArgon2Params() Argon2Params {
	return Argon2Params{
		MemoryKiB: 64 * 1024,
		Time:      3,
		Threads:   2,
		SaltLen:   16,
		KeyLen:    32,
	}
}

// FastTestArgon2Params 返回用于自动化测试的低开销 Argon2id 参数，保持算法与格式完全一致但加快测试执行速度。
func FastTestArgon2Params() Argon2Params {
	return Argon2Params{
		MemoryKiB: 8 * 1024,
		Time:      1,
		Threads:   1,
		SaltLen:   16,
		KeyLen:    32,
	}
}

// PasswordHasher 提供 Argon2id 密码哈希、常量时间校验及防账号枚举的虚拟校验能力。
type PasswordHasher struct {
	params    Argon2Params
	dummyHash string // 当登录账号不存在时执行同等开销校验，缓解响应耗时侧信道枚举
}

// NewPasswordHasher 构造 Argon2id 密码哈希器；零值参数将自动回退到 DefaultArgon2Params。
func NewPasswordHasher(params Argon2Params) (*PasswordHasher, error) {
	if params.MemoryKiB == 0 && params.Time == 0 && params.Threads == 0 {
		params = DefaultArgon2Params()
	}
	if params.MemoryKiB < 1024 || params.Time < 1 || params.Threads < 1 || params.SaltLen < 8 || params.KeyLen < 16 {
		return nil, errors.New("iam: argon2id parameters below minimum safety threshold")
	}
	h := &PasswordHasher{params: params}
	dummy, err := h.Hash("forge-dummy-password-for-constant-timing")
	if err != nil {
		return nil, fmt.Errorf("iam: initialize dummy argon2id hash: %w", err)
	}
	h.dummyHash = dummy
	return h, nil
}

// Hash 使用密码学安全随机盐将明文密码编码为标准 PHC 格式的 Argon2id 字符串：
// $argon2id$v=19$m=<memory>,t=<time>,p=<threads>$<salt>$<hash>
func (h *PasswordHasher) Hash(password string) (string, error) {
	if password == "" {
		return "", errors.New("iam: password must not be empty")
	}
	salt := make([]byte, h.params.SaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("iam: generate argon2id salt: %w", err)
	}
	derived := argon2.IDKey([]byte(password), salt, h.params.Time, h.params.MemoryKiB, h.params.Threads, h.params.KeyLen)
	return fmt.Sprintf(
		"$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version,
		h.params.MemoryKiB,
		h.params.Time,
		h.params.Threads,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(derived),
	), nil
}

// Verify 按 PHC 字符串中记录的 Argon2id 参数重新派生密钥，并以常量时间比对摘要。
func (h *PasswordHasher) Verify(password, encoded string) bool {
	if password == "" || encoded == "" {
		return false
	}
	parts := strings.Split(encoded, "$")
	// 合法 PHC 字符串以 "$" 开头，拆分后固定为 6 段：["", "argon2id", "v=19", "m=...,t=...,p=...", salt, hash]。
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" {
		return false
	}
	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return false
	}
	var memory, iterations uint32
	var threads uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &memory, &iterations, &threads); err != nil {
		return false
	}
	if memory == 0 || iterations == 0 || threads == 0 {
		return false
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil || len(salt) == 0 {
		return false
	}
	expectedHash, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil || len(expectedHash) == 0 {
		return false
	}
	if len(expectedHash) > 1024 {
		return false
	}

	computed := argon2.IDKey([]byte(password), salt, iterations, memory, threads, uint32(len(expectedHash)))
	return subtle.ConstantTimeCompare(computed, expectedHash) == 1
}

// DummyVerify 在账号不存在时消耗与真实 Argon2id 校验相近的 CPU 时间，降低时序枚举风险。
func (h *PasswordHasher) DummyVerify(password string) {
	if h == nil || h.dummyHash == "" {
		return
	}
	_ = h.Verify(password, h.dummyHash)
}
