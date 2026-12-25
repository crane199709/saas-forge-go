package iam

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/crane199709/saas-forge-go/sdk/auth"
	"github.com/crane199709/saas-forge-go/sdk/authctx"
	"github.com/redis/go-redis/v9"
)

var (
	// ErrLoginTicketInvalid 表示登录凭据不存在、已过期或不属于目标 Realm。
	ErrLoginTicketInvalid = errors.New("iam: login ticket invalid or expired")
	// ErrAuthCodeInvalid 表示 OAuth2 授权码不存在、已过期或已被消费。
	ErrAuthCodeInvalid = errors.New("iam: authorization code invalid or expired")
	// ErrRefreshTokenInvalid 表示 Refresh Token 无效或已过期。
	ErrRefreshTokenInvalid = errors.New("iam: refresh token invalid or expired")
	// ErrRefreshTokenRevoked 表示 Refresh Token 所属会话族已被撤销。
	ErrRefreshTokenRevoked = errors.New("iam: refresh token session family revoked")
	// ErrRefreshTokenReplayed 表示检测到已使用过的旧 Refresh Token 重放，整条会话族已被立即撤销。
	ErrRefreshTokenReplayed = errors.New("iam: refresh token replay detected and session family revoked")
)

// LoginTicket 保存在 Redis 中的短期第一因素登录凭据，严格绑定单一 Realm 与主体 ID。
type LoginTicket struct {
	Realm     authctx.Realm `json:"realm"`
	SubjectID string        `json:"subject_id"`
	IssuedAt  int64         `json:"issued_at"`
}

// AuthCodeRecord 保存在 Redis 中的一次性 OAuth2.1 + PKCE 授权码载荷。
type AuthCodeRecord struct {
	Realm         authctx.Realm `json:"realm"`
	ClientID      string        `json:"client_id"`
	RedirectURI   string        `json:"redirect_uri"`
	SubjectID     string        `json:"subject_id"`
	CodeChallenge string        `json:"code_challenge"`
	Scope         string        `json:"scope"`
	MembershipID  string        `json:"membership_id,omitempty"`
	TenantID      string        `json:"tenant_id,omitempty"`
}

// RefreshFamily 描述存储在 Redis 中的单条登录会话族元信息。
// SessionID 既作为会话族 ID，也作为 Access Token 的 sid 声明，实现刷新重放撤销与网关即时失效精准联动。
type RefreshFamily struct {
	SessionID    string        `json:"session_id"`
	Realm        authctx.Realm `json:"realm"`
	SubjectID    string        `json:"subject_id"`
	IdentityID   string        `json:"identity_id,omitempty"`
	MembershipID string        `json:"membership_id,omitempty"`
	TenantID     string        `json:"tenant_id,omitempty"`
	OperatorID   string        `json:"operator_id,omitempty"`
	ClientID     string        `json:"client_id,omitempty"`
	Scope        string        `json:"scope,omitempty"`
}

// rotateRefreshScript 以原子方式完成 Refresh Token 一次性轮换与重放检测：
//   - 若旧令牌键不存在，返回 NOT_FOUND；
//   - 若所属会话族不存在或已撤销，返回 REVOKED；
//   - 若旧令牌已被标记为 used 或与家族当前活跃哈希不一致，判定为重放攻击：
//     立即标记整条会话族为 revoked、清空 current_hash，并写入网关侧单会话吊销键（TTL = accessTTL），返回 REPLAY；
//   - 否则将旧令牌置为 used（保留至过期以持续捕获后续重放）、写入新令牌为 active、推进家族 current_hash 并续期。
var rotateRefreshScript = redis.NewScript(`
local oldTokKey = KEYS[1]
local famKeyPrefix = ARGV[1]
local newTokKey = KEYS[2]
local revokedKeyPrefix = ARGV[2]
local oldHash = ARGV[3]
local newHash = ARGV[4]
local refreshTTL = tonumber(ARGV[5])
local accessTTL = tonumber(ARGV[6])

local tokState = redis.call("HGET", oldTokKey, "state")
local familyID = redis.call("HGET", oldTokKey, "family_id")
if not tokState or not familyID then
	return {"NOT_FOUND"}
end

local famKey = famKeyPrefix .. familyID
local famExists = redis.call("EXISTS", famKey)
if famExists == 0 then
	return {"REVOKED", familyID}
end

local revoked = redis.call("HGET", famKey, "revoked")
local currentHash = redis.call("HGET", famKey, "current_hash")
local payload = redis.call("HGET", famKey, "payload")

if revoked == "1" then
	return {"REVOKED", familyID}
end

if tokState ~= "active" or currentHash ~= oldHash then
	redis.call("HSET", famKey, "revoked", "1", "current_hash", "")
	local famTTL = redis.call("TTL", famKey)
	if famTTL < accessTTL then
		redis.call("EXPIRE", famKey, accessTTL)
	end
	local revokedKey = revokedKeyPrefix .. familyID .. ":revoked"
	redis.call("SET", revokedKey, "1", "EX", accessTTL)
	return {"REPLAY", familyID}
end

redis.call("HSET", oldTokKey, "state", "used")
redis.call("HSET", newTokKey, "family_id", familyID, "state", "active")
redis.call("EXPIRE", newTokKey, refreshTTL)
redis.call("HSET", famKey, "current_hash", newHash)
redis.call("EXPIRE", famKey, refreshTTL)

return {"OK", familyID, payload}
`)

// revokeFamilyScript 原子撤销整条会话族，并写入与 Access Token 有效期对齐的单会话吊销键。
var revokeFamilyScript = redis.NewScript(`
local famKey = KEYS[1]
local revokedKey = KEYS[2]
local accessTTL = tonumber(ARGV[1])

if redis.call("EXISTS", famKey) == 1 then
	redis.call("HSET", famKey, "revoked", "1", "current_hash", "")
	local ttl = redis.call("TTL", famKey)
	if ttl < accessTTL then
		redis.call("EXPIRE", famKey, accessTTL)
	end
end
redis.call("SET", revokedKey, "1", "EX", accessTTL)
return 1
`)

// RedisStore 封装 IAM 在 Redis 中维护的登录票据、授权码、Refresh 会话族及网关实时认证状态键。
type RedisStore struct {
	client redis.Cmdable
	prefix string
}

// NewRedisStore 构造 RedisStore；prefix 必须与 forge-gateway 的 Redis KeyPrefix 保持一致。
func NewRedisStore(client redis.Cmdable, prefix string) (*RedisStore, error) {
	if client == nil {
		return nil, errors.New("iam: redis client is required")
	}
	return &RedisStore{
		client: client,
		prefix: prefix,
	}, nil
}

func (r *RedisStore) loginTicketKey(realm authctx.Realm, rawToken string) string {
	return fmt.Sprintf("%siam:%s:login:%s", r.prefix, realm, sha256Hex(rawToken))
}

func (r *RedisStore) authCodeKey(realm authctx.Realm, rawCode string) string {
	return fmt.Sprintf("%siam:%s:authcode:%s", r.prefix, realm, sha256Hex(rawCode))
}

func (r *RedisStore) refreshTokenKey(realm authctx.Realm, tokenHash string) string {
	return fmt.Sprintf("%siam:%s:rt:tok:%s", r.prefix, realm, tokenHash)
}

func (r *RedisStore) refreshFamilyKeyPrefix(realm authctx.Realm) string {
	return fmt.Sprintf("%siam:%s:rt:fam:", r.prefix, realm)
}

func (r *RedisStore) refreshFamilyKey(realm authctx.Realm, sessionID string) string {
	return r.refreshFamilyKeyPrefix(realm) + sessionID
}

func (r *RedisStore) sessionRevokedKeyPrefix(realm authctx.Realm) string {
	// 与 sdk/auth.SessionRevokedKey 的前缀结构保持完全一致（suffix 为 "<sid>:revoked"）。
	return fmt.Sprintf("%siam:%s:session:", r.prefix, realm)
}

// SaveLoginTicket 将第一因素登录凭据写入 Redis（仅存摘要键，不存明文令牌）。
func (r *RedisStore) SaveLoginTicket(ctx context.Context, rawToken string, ticket LoginTicket, ttl time.Duration) error {
	payload, err := json.Marshal(ticket)
	if err != nil {
		return fmt.Errorf("iam: marshal login ticket: %w", err)
	}
	if err := r.client.Set(ctx, r.loginTicketKey(ticket.Realm, rawToken), payload, ttl).Err(); err != nil {
		return fmt.Errorf("iam: save login ticket: %w", err)
	}
	return nil
}

// GetLoginTicket 按 Realm 与原始票据查询有效的第一因素登录凭据；跨 Realm 查询天然无法命中。
func (r *RedisStore) GetLoginTicket(ctx context.Context, realm authctx.Realm, rawToken string) (LoginTicket, error) {
	if strings.TrimSpace(rawToken) == "" {
		return LoginTicket{}, ErrLoginTicketInvalid
	}
	raw, err := r.client.Get(ctx, r.loginTicketKey(realm, rawToken)).Bytes()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return LoginTicket{}, ErrLoginTicketInvalid
		}
		return LoginTicket{}, fmt.Errorf("iam: get login ticket: %w", err)
	}
	var ticket LoginTicket
	if err := json.Unmarshal(raw, &ticket); err != nil {
		return LoginTicket{}, fmt.Errorf("iam: unmarshal login ticket: %w", err)
	}
	if ticket.Realm != realm {
		return LoginTicket{}, ErrLoginTicketInvalid
	}
	return ticket, nil
}

// DeleteLoginTicket 删除指定 Realm 下的登录凭据（用于登出清理）。
func (r *RedisStore) DeleteLoginTicket(ctx context.Context, realm authctx.Realm, rawToken string) error {
	if strings.TrimSpace(rawToken) == "" {
		return nil
	}
	return r.client.Del(ctx, r.loginTicketKey(realm, rawToken)).Err()
}

// SaveAuthCode 将一次性授权码元数据写入 Redis。
func (r *RedisStore) SaveAuthCode(ctx context.Context, rawCode string, rec AuthCodeRecord, ttl time.Duration) error {
	payload, err := json.Marshal(rec)
	if err != nil {
		return fmt.Errorf("iam: marshal auth code: %w", err)
	}
	if err := r.client.Set(ctx, r.authCodeKey(rec.Realm, rawCode), payload, ttl).Err(); err != nil {
		return fmt.Errorf("iam: save auth code: %w", err)
	}
	return nil
}

// ConsumeAuthCode 使用 Redis GETDEL 原子读取并销毁一次性授权码，彻底防止并发重复换票。
func (r *RedisStore) ConsumeAuthCode(ctx context.Context, realm authctx.Realm, rawCode string) (AuthCodeRecord, error) {
	if strings.TrimSpace(rawCode) == "" {
		return AuthCodeRecord{}, ErrAuthCodeInvalid
	}
	raw, err := r.client.GetDel(ctx, r.authCodeKey(realm, rawCode)).Bytes()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return AuthCodeRecord{}, ErrAuthCodeInvalid
		}
		return AuthCodeRecord{}, fmt.Errorf("iam: consume auth code: %w", err)
	}
	var rec AuthCodeRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		return AuthCodeRecord{}, fmt.Errorf("iam: unmarshal auth code: %w", err)
	}
	if rec.Realm != realm {
		return AuthCodeRecord{}, ErrAuthCodeInvalid
	}
	return rec, nil
}

// CreateRefreshFamily 创建新的 Refresh Token 会话族并绑定初始活跃 Refresh Token。
func (r *RedisStore) CreateRefreshFamily(ctx context.Context, fam RefreshFamily, rawToken string, refreshTTL time.Duration) error {
	payload, err := json.Marshal(fam)
	if err != nil {
		return fmt.Errorf("iam: marshal refresh family: %w", err)
	}
	tokHash := sha256Hex(rawToken)
	tokKey := r.refreshTokenKey(fam.Realm, tokHash)
	famKey := r.refreshFamilyKey(fam.Realm, fam.SessionID)

	pipe := r.client.TxPipeline()
	pipe.HSet(ctx, famKey,
		"revoked", "0",
		"current_hash", tokHash,
		"payload", string(payload),
	)
	pipe.Expire(ctx, famKey, refreshTTL)
	pipe.HSet(ctx, tokKey,
		"family_id", fam.SessionID,
		"state", "active",
	)
	pipe.Expire(ctx, tokKey, refreshTTL)
	if _, err := pipe.Exec(ctx); err != nil {
		return fmt.Errorf("iam: create refresh family: %w", err)
	}
	return nil
}

// RotateRefreshToken 原子轮换 Refresh Token；若检测到旧令牌重放，立即撤销整条会话族并返回 ErrRefreshTokenReplayed。
func (r *RedisStore) RotateRefreshToken(
	ctx context.Context,
	realm authctx.Realm,
	oldRawToken, newRawToken string,
	refreshTTL, accessTTL time.Duration,
) (RefreshFamily, error) {
	if strings.TrimSpace(oldRawToken) == "" {
		return RefreshFamily{}, ErrRefreshTokenInvalid
	}
	oldHash := sha256Hex(oldRawToken)
	newHash := sha256Hex(newRawToken)
	refreshSec := maxSeconds(refreshTTL)
	accessSec := maxSeconds(accessTTL)

	res, err := rotateRefreshScript.Run(
		ctx,
		r.client,
		[]string{
			r.refreshTokenKey(realm, oldHash),
			r.refreshTokenKey(realm, newHash),
		},
		r.refreshFamilyKeyPrefix(realm),
		r.sessionRevokedKeyPrefix(realm),
		oldHash,
		newHash,
		refreshSec,
		accessSec,
	).Slice()
	if err != nil {
		return RefreshFamily{}, fmt.Errorf("iam: rotate refresh token: %w", err)
	}
	if len(res) == 0 {
		return RefreshFamily{}, errors.New("iam: empty rotate refresh script result")
	}

	status := fmt.Sprint(res[0])
	switch status {
	case "NOT_FOUND":
		return RefreshFamily{}, ErrRefreshTokenInvalid
	case "REVOKED":
		return RefreshFamily{}, ErrRefreshTokenRevoked
	case "REPLAY":
		return RefreshFamily{}, ErrRefreshTokenReplayed
	case "OK":
		if len(res) < 3 {
			return RefreshFamily{}, errors.New("iam: malformed rotate refresh payload")
		}
		var fam RefreshFamily
		if err := json.Unmarshal([]byte(fmt.Sprint(res[2])), &fam); err != nil {
			return RefreshFamily{}, fmt.Errorf("iam: unmarshal refresh family: %w", err)
		}
		return fam, nil
	default:
		return RefreshFamily{}, fmt.Errorf("iam: unexpected rotate refresh status %q", status)
	}
}

// RevokeSessionFamily 撤销指定 Realm 下的整条会话族，并写入单会话吊销键使网关立即拦截该会话的 Access Token。
func (r *RedisStore) RevokeSessionFamily(ctx context.Context, realm authctx.Realm, sessionID string, accessTTL time.Duration) error {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil
	}
	err := revokeFamilyScript.Run(
		ctx,
		r.client,
		[]string{
			r.refreshFamilyKey(realm, sessionID),
			auth.SessionRevokedKey(r.prefix, realm, sessionID),
		},
		maxSeconds(accessTTL),
	).Err()
	if err != nil {
		return fmt.Errorf("iam: revoke session family: %w", err)
	}
	return nil
}

// SyncTenantMembershipState 将 Tenant 状态、Membership 状态与 Membership version 同步到 Redis，供 forge-gateway 实时核对。
func (r *RedisStore) SyncTenantMembershipState(
	ctx context.Context,
	tenantID, tenantStatus, membershipID, membershipStatus string,
	membershipVersion int64,
) error {
	pipe := r.client.Pipeline()
	pipe.Set(ctx, auth.TenantStatusKey(r.prefix, tenantID), tenantStatus, 0)
	pipe.Set(ctx, auth.MembershipStatusKey(r.prefix, tenantID, membershipID), membershipStatus, 0)
	pipe.Set(ctx, auth.MembershipVersionKey(r.prefix, tenantID, membershipID), strconv.FormatInt(membershipVersion, 10), 0)
	if _, err := pipe.Exec(ctx); err != nil {
		return fmt.Errorf("iam: sync tenant membership state to redis: %w", err)
	}
	return nil
}

// SyncTenantStatus 单独刷新指定 Tenant 的生命周期状态到 Redis（供租户停用/恢复即时生效使用）。
func (r *RedisStore) SyncTenantStatus(ctx context.Context, tenantID, tenantStatus string) error {
	if err := r.client.Set(ctx, auth.TenantStatusKey(r.prefix, tenantID), tenantStatus, 0).Err(); err != nil {
		return fmt.Errorf("iam: sync tenant status to redis: %w", err)
	}
	return nil
}

// SyncOperatorState 将 Platform Realm Operator 状态与 Operator version 同步到 Redis，供 forge-gateway 实时核对。
func (r *RedisStore) SyncOperatorState(ctx context.Context, operatorID, operatorStatus string, operatorVersion int64) error {
	pipe := r.client.Pipeline()
	pipe.Set(ctx, auth.OperatorStatusKey(r.prefix, operatorID), operatorStatus, 0)
	pipe.Set(ctx, auth.OperatorVersionKey(r.prefix, operatorID), strconv.FormatInt(operatorVersion, 10), 0)
	if _, err := pipe.Exec(ctx); err != nil {
		return fmt.Errorf("iam: sync operator state to redis: %w", err)
	}
	return nil
}

// generateOpaqueToken 生成 32 字节（256 位熵）URL 安全的随机不透明令牌（用于授权码、登录票据与 Refresh Token）。
func generateOpaqueToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("iam: generate random token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func sha256Hex(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func maxSeconds(d time.Duration) int64 {
	sec := int64(d / time.Second)
	if sec < 1 {
		return 1
	}
	return sec
}
