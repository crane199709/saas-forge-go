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
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/crane199709/saas-forge-go/sdk/auth"
	"github.com/crane199709/saas-forge-go/sdk/authctx"
	"github.com/crane199709/saas-forge-go/sdk/rest"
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
	Nonce         string        `json:"nonce,omitempty"`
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

// TenantAuthStateSnapshot 聚合同步 Tenant 侧 Redis 实时认证状态所需的全部字段。
type TenantAuthStateSnapshot struct {
	TenantID          string
	TenantStatus      string
	MembershipID      string
	MembershipStatus  string
	MembershipVersion int64
}

// inspectRefreshScript 在不消费当前活跃 Refresh Token 的前提下预检令牌状态：
//   - 若为已使用的旧令牌（重放攻击），立即原子撤销整条会话族并写入网关吊销键，返回 REPLAY；
//   - 若为当前唯一活跃令牌，仅返回家族载荷以便上层先完成 DB 与 client_id 校验，避免数据库瞬时抖动误烧令牌。
var inspectRefreshScript = redis.NewScript(`
local oldTokKey = KEYS[1]
local famKeyPrefix = ARGV[1]
local revokedPrefix = ARGV[2]
local revokedSuffix = ARGV[3]
local oldHash = ARGV[4]
local accessTTL = tonumber(ARGV[5])

local tokState = redis.call("HGET", oldTokKey, "state")
local familyID = redis.call("HGET", oldTokKey, "family_id")
if not tokState or not familyID then
	return {"NOT_FOUND"}
end

local famKey = famKeyPrefix .. familyID
if redis.call("EXISTS", famKey) == 0 then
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
	redis.call("SET", revokedPrefix .. familyID .. revokedSuffix, "1", "EX", accessTTL)
	return {"REPLAY", familyID}
end

return {"ACTIVE", familyID, payload}
`)

// rotateRefreshScript 以原子方式完成 Refresh Token 一次性轮换与并发重放检测：
// 即使多个协程同时通过了预检，也只有一个能成功推进 current_hash，其余并发重放将立刻触发整族撤销。
var rotateRefreshScript = redis.NewScript(`
local oldTokKey = KEYS[1]
local newTokKey = KEYS[2]
local famKeyPrefix = ARGV[1]
local revokedPrefix = ARGV[2]
local revokedSuffix = ARGV[3]
local oldHash = ARGV[4]
local newHash = ARGV[5]
local refreshTTL = tonumber(ARGV[6])
local accessTTL = tonumber(ARGV[7])

local tokState = redis.call("HGET", oldTokKey, "state")
local familyID = redis.call("HGET", oldTokKey, "family_id")
if not tokState or not familyID then
	return {"NOT_FOUND"}
end

local famKey = famKeyPrefix .. familyID
if redis.call("EXISTS", famKey) == 0 then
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
	redis.call("SET", revokedPrefix .. familyID .. revokedSuffix, "1", "EX", accessTTL)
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

// syncMonotonicVersionScript 按单调递增语义同步版本号，并仅在键缺失或版本号前进时更新状态键，
// 防止并发登录/刷新读到的旧快照将已递增的版本或已停用的状态覆写回旧值。
var syncMonotonicVersionScript = redis.NewScript(`
local verKey = KEYS[1]
local statusKey1 = KEYS[2]
local statusKey2 = KEYS[3]
local newVer = tonumber(ARGV[1])
local statusVal1 = ARGV[2]
local statusVal2 = ARGV[3]

local cur = redis.call("GET", verKey)
local curNum = tonumber(cur)
if not curNum or newVer > curNum then
	redis.call("SET", verKey, tostring(newVer))
	redis.call("SET", statusKey1, statusVal1)
	if statusKey2 and statusKey2 ~= "" then
		redis.call("SET", statusKey2, statusVal2, "NX")
	end
	return 1
end

-- 版本未前进时仅补全缺失键，绝不覆写并发管理面可能刚写入的停用状态。
redis.call("SET", statusKey1, statusVal1, "NX")
if statusKey2 and statusKey2 ~= "" then
	redis.call("SET", statusKey2, statusVal2, "NX")
end
return 0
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

// sessionRevokedKeyParts 直接从 sdk/auth.SessionRevokedKey 派生前后缀，保持全仓键格式单一事实来源。
func (r *RedisStore) sessionRevokedKeyParts(realm authctx.Realm) (prefix, suffix string) {
	const placeholder = "__SID__"
	tpl := auth.SessionRevokedKey(r.prefix, realm, placeholder)
	prefix, suffix, _ = strings.Cut(tpl, placeholder)
	return prefix, suffix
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

// GetRefreshFamily 按 Realm 与 SessionID 读取现存未撤销的会话族元数据（供 Tenant Switch 继承 client_id 与 scope）。
func (r *RedisStore) GetRefreshFamily(ctx context.Context, realm authctx.Realm, sessionID string) (RefreshFamily, bool, error) {
	if strings.TrimSpace(sessionID) == "" {
		return RefreshFamily{}, false, nil
	}
	vals, err := r.client.HMGet(ctx, r.refreshFamilyKey(realm, sessionID), "revoked", "payload").Result()
	if err != nil {
		return RefreshFamily{}, false, fmt.Errorf("iam: get refresh family: %w", err)
	}
	if len(vals) != 2 || vals[1] == nil {
		return RefreshFamily{}, false, nil
	}
	if vals[0] != nil && fmt.Sprint(vals[0]) == "1" {
		return RefreshFamily{}, false, nil
	}
	var fam RefreshFamily
	if err := json.Unmarshal([]byte(fmt.Sprint(vals[1])), &fam); err != nil {
		return RefreshFamily{}, false, fmt.Errorf("iam: unmarshal refresh family: %w", err)
	}
	return fam, true, nil
}

// InspectRefreshToken 预检 Refresh Token 状态：
// 检测到已使用旧令牌重放时立即撤销整条会话族并返回 ErrRefreshTokenReplayed；
// 若当前有效则只返回 RefreshFamily 而不提前烧毁令牌，便于上层先校验 client_id 与数据库状态。
func (r *RedisStore) InspectRefreshToken(
	ctx context.Context,
	realm authctx.Realm,
	rawToken string,
	accessTTL time.Duration,
) (RefreshFamily, error) {
	if strings.TrimSpace(rawToken) == "" {
		return RefreshFamily{}, ErrRefreshTokenInvalid
	}
	oldHash := sha256Hex(rawToken)
	revPrefix, revSuffix := r.sessionRevokedKeyParts(realm)

	res, err := inspectRefreshScript.Run(
		ctx,
		r.client,
		[]string{r.refreshTokenKey(realm, oldHash)},
		r.refreshFamilyKeyPrefix(realm),
		revPrefix,
		revSuffix,
		oldHash,
		maxSeconds(accessTTL),
	).Slice()
	if err != nil {
		return RefreshFamily{}, fmt.Errorf("iam: inspect refresh token: %w", err)
	}
	return parseRefreshScriptResult(res, "ACTIVE")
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
	revPrefix, revSuffix := r.sessionRevokedKeyParts(realm)

	res, err := rotateRefreshScript.Run(
		ctx,
		r.client,
		[]string{
			r.refreshTokenKey(realm, oldHash),
			r.refreshTokenKey(realm, newHash),
		},
		r.refreshFamilyKeyPrefix(realm),
		revPrefix,
		revSuffix,
		oldHash,
		newHash,
		maxSeconds(refreshTTL),
		maxSeconds(accessTTL),
	).Slice()
	if err != nil {
		return RefreshFamily{}, fmt.Errorf("iam: rotate refresh token: %w", err)
	}
	return parseRefreshScriptResult(res, "OK")
}

func parseRefreshScriptResult(res []any, successTag string) (RefreshFamily, error) {
	if len(res) == 0 {
		return RefreshFamily{}, errors.New("iam: empty refresh script result")
	}
	status := fmt.Sprint(res[0])
	switch status {
	case "NOT_FOUND":
		return RefreshFamily{}, ErrRefreshTokenInvalid
	case "REVOKED":
		return RefreshFamily{}, ErrRefreshTokenRevoked
	case "REPLAY":
		return RefreshFamily{}, ErrRefreshTokenReplayed
	case successTag:
		if len(res) < 3 {
			return RefreshFamily{}, errors.New("iam: malformed refresh family payload")
		}
		var fam RefreshFamily
		if err := json.Unmarshal([]byte(fmt.Sprint(res[2])), &fam); err != nil {
			return RefreshFamily{}, fmt.Errorf("iam: unmarshal refresh family: %w", err)
		}
		return fam, nil
	default:
		return RefreshFamily{}, fmt.Errorf("iam: unexpected refresh script status %q", status)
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

// VerifyActiveSession 与 forge-gateway 使用同一套 Redis 键契约执行单次 MGET 实时核对，
// 作为 forge-core 的纵深防御：即使请求绕过网关直达本服务，已登出、重放撤销或版本过期的令牌也会立即被拒。
func (r *RedisStore) VerifyActiveSession(ctx context.Context, p authctx.Principal) error {
	switch p.Realm {
	case authctx.RealmTenant:
		if p.ActiveTenantID == "" || p.MembershipID == "" || p.MembershipVersion <= 0 {
			return rest.NewError(http.StatusUnauthorized, rest.CodeAuthInvalidToken, "token missing required tenant membership claims")
		}
		keys := []string{
			auth.MembershipVersionKey(r.prefix, p.ActiveTenantID, p.MembershipID),
			auth.MembershipStatusKey(r.prefix, p.ActiveTenantID, p.MembershipID),
			auth.TenantStatusKey(r.prefix, p.ActiveTenantID),
		}
		checkSession := p.SessionID != ""
		if checkSession {
			keys = append(keys, auth.SessionRevokedKey(r.prefix, authctx.RealmTenant, p.SessionID))
		}
		vals, err := r.client.MGet(ctx, keys...).Result()
		if err != nil {
			return rest.NewError(http.StatusServiceUnavailable, rest.CodeSystemUnavailable, "auth state store unavailable").WithCause(err)
		}
		if len(vals) != len(keys) {
			return rest.NewError(http.StatusServiceUnavailable, rest.CodeSystemUnavailable, "unexpected auth state response length")
		}
		if checkSession {
			if revoked, ok := redisValString(vals[3]); ok && revoked != "" {
				return rest.NewError(http.StatusUnauthorized, rest.CodeAuthInvalidToken, "session revoked")
			}
		}
		if curVer, ok := redisValString(vals[0]); !ok || curVer != strconv.FormatInt(p.MembershipVersion, 10) {
			return rest.NewError(http.StatusUnauthorized, rest.CodeAuthInvalidToken, "membership version mismatch")
		}
		if memStatus, ok := redisValString(vals[1]); !ok || !auth.MembershipStatusAccessible(memStatus) {
			return rest.NewError(http.StatusUnauthorized, rest.CodeAuthInvalidToken, "membership is not active")
		}
		if tenStatus, ok := redisValString(vals[2]); !ok || !auth.TenantStatusAccessible(tenStatus) {
			return rest.NewError(http.StatusUnauthorized, rest.CodeAuthInvalidToken, "tenant is not active")
		}
		return nil

	case authctx.RealmPlatform:
		if p.OperatorID == "" || p.OperatorVersion <= 0 {
			return rest.NewError(http.StatusUnauthorized, rest.CodeAuthInvalidToken, "token missing required operator claims")
		}
		keys := []string{
			auth.OperatorStatusKey(r.prefix, p.OperatorID),
			auth.OperatorVersionKey(r.prefix, p.OperatorID),
		}
		checkSession := p.SessionID != ""
		if checkSession {
			keys = append(keys, auth.SessionRevokedKey(r.prefix, authctx.RealmPlatform, p.SessionID))
		}
		vals, err := r.client.MGet(ctx, keys...).Result()
		if err != nil {
			return rest.NewError(http.StatusServiceUnavailable, rest.CodeSystemUnavailable, "auth state store unavailable").WithCause(err)
		}
		if len(vals) != len(keys) {
			return rest.NewError(http.StatusServiceUnavailable, rest.CodeSystemUnavailable, "unexpected auth state response length")
		}
		if checkSession {
			if revoked, ok := redisValString(vals[2]); ok && revoked != "" {
				return rest.NewError(http.StatusUnauthorized, rest.CodeAuthInvalidToken, "session revoked")
			}
		}
		if opStatus, ok := redisValString(vals[0]); !ok || !auth.OperatorStatusAccessible(opStatus) {
			return rest.NewError(http.StatusUnauthorized, rest.CodeAuthInvalidToken, "operator is not active")
		}
		if curVer, ok := redisValString(vals[1]); !ok || curVer != strconv.FormatInt(p.OperatorVersion, 10) {
			return rest.NewError(http.StatusUnauthorized, rest.CodeAuthInvalidToken, "operator version mismatch")
		}
		return nil

	default:
		return rest.NewError(http.StatusUnauthorized, rest.CodeAuthInvalidToken, "unsupported token realm")
	}
}

// SyncTenantMembershipState 以单调版本守卫将 Tenant 状态、Membership 状态与 Membership version 同步到 Redis。
func (r *RedisStore) SyncTenantMembershipState(ctx context.Context, snap TenantAuthStateSnapshot) error {
	err := syncMonotonicVersionScript.Run(
		ctx,
		r.client,
		[]string{
			auth.MembershipVersionKey(r.prefix, snap.TenantID, snap.MembershipID),
			auth.MembershipStatusKey(r.prefix, snap.TenantID, snap.MembershipID),
			auth.TenantStatusKey(r.prefix, snap.TenantID),
		},
		snap.MembershipVersion,
		snap.MembershipStatus,
		snap.TenantStatus,
	).Err()
	if err != nil {
		return fmt.Errorf("iam: sync tenant membership state to redis: %w", err)
	}
	return nil
}

// SyncOperatorState 以单调版本守卫将 Platform Realm Operator 状态与版本号同步到 Redis。
func (r *RedisStore) SyncOperatorState(ctx context.Context, operatorID, operatorStatus string, operatorVersion int64) error {
	err := syncMonotonicVersionScript.Run(
		ctx,
		r.client,
		[]string{
			auth.OperatorVersionKey(r.prefix, operatorID),
			auth.OperatorStatusKey(r.prefix, operatorID),
		},
		operatorVersion,
		operatorStatus,
		"",
	).Err()
	if err != nil {
		return fmt.Errorf("iam: sync operator state to redis: %w", err)
	}
	return nil
}

func redisValString(raw any) (string, bool) {
	if raw == nil {
		return "", false
	}
	switch v := raw.(type) {
	case string:
		return strings.TrimSpace(v), true
	case []byte:
		return strings.TrimSpace(string(v)), true
	default:
		return strings.TrimSpace(fmt.Sprint(v)), true
	}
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
