package iam

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/crane199709/saas-forge-go/sdk/authctx"
	"github.com/crane199709/saas-forge-go/sdk/db"
	"github.com/crane199709/saas-forge-go/services/forge-core/internal/iam/internal/sqlcgen"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	// authDiscoveryIdentitySetting 仅供 IAM 受控认证发现只读事务使用，配合 memberships_auth_discovery_select 策略
	// 在未建立 Active Tenant 之前按已验证的 Identity ID 发现其名下有效 Membership。
	authDiscoveryIdentitySetting = "app.auth_discovery_identity_id"
)

// ErrNotFound 表示目标身份、运营人员、租户或成员关系在数据库中不存在（或已逻辑删除）。
var ErrNotFound = errors.New("iam: record not found")

// OperatorRecord 描述 Platform Realm 的 Operator 持久化模型。
type OperatorRecord struct {
	ID           uuid.UUID
	Username     string
	Email        string
	DisplayName  string
	PasswordHash string
	Status       string
	Version      int64
}

// IdentityRecord 描述 Tenant Realm 的全局 Identity 持久化模型。
type IdentityRecord struct {
	ID           uuid.UUID
	Username     string
	Email        string
	DisplayName  string
	PasswordHash string
	Status       string
}

// TenantRecord 描述 Tenant 持久化模型。
type TenantRecord struct {
	ID     uuid.UUID
	Code   string
	Name   string
	Status string
}

// MembershipSummary 描述 Identity 在某个 Tenant 下的有效成员关系及所属 Tenant 元信息。
type MembershipSummary struct {
	MembershipID uuid.UUID
	TenantID     uuid.UUID
	IdentityID   uuid.UUID
	DisplayName  string
	Status       string
	Version      int64
	IsOwner      bool
	TenantCode   string
	TenantName   string
	TenantStatus string
}

// Store 封装 IAM 认证所需的 PostgreSQL 访问层。
// 明确区分常规业务连接池（appPool，配合 TenantTx 执行租户写入/查询）与受控认证发现连接池（discoveryPool，
// 仅在只读事务中执行未建立 Active Tenant 前的 Identity/Membership 发现查询）。
type Store struct {
	appPool       *pgxpool.Pool
	discoveryPool *pgxpool.Pool
}

// NewStore 构造 IAM 数据存储；appPool 与 discoveryPool 均须由受限的 core_app 运行账号打开（无 BYPASSRLS）。
func NewStore(appPool, discoveryPool *pgxpool.Pool) (*Store, error) {
	if appPool == nil {
		return nil, errors.New("iam: appPool is required")
	}
	if discoveryPool == nil {
		return nil, errors.New("iam: discoveryPool is required")
	}
	return &Store{
		appPool:       appPool,
		discoveryPool: discoveryPool,
	}, nil
}

// withAuthDiscoveryTx 在独立的受控连接池上开启只读事务，清空 app.current_tenant_id 并按事务级（is_local=true）
// 注入已验证的 Identity ID，使 FORCE RLS 仅对当前 Identity 放行只读 Membership 发现查询。
func (s *Store) withAuthDiscoveryTx(
	ctx context.Context,
	identityID uuid.UUID,
	fn func(ctx context.Context, q *sqlcgen.Queries) error,
) error {
	if identityID == uuid.Nil {
		return errors.New("iam: discovery identity id must not be nil")
	}
	tx, err := s.discoveryPool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return fmt.Errorf("iam: begin auth discovery tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			rbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			_ = tx.Rollback(rbCtx)
		}
	}()

	// 显式清空租户变量并仅在当前事务内绑定认证发现主体，事务结束后自动失效，绝不污染连接池。
	if _, err := tx.Exec(ctx, "SELECT set_config($1, '', true), set_config($2, $3, true)",
		db.TenantSessionSetting, authDiscoveryIdentitySetting, identityID.String()); err != nil {
		return fmt.Errorf("iam: configure auth discovery settings: %w", err)
	}

	if err := fn(ctx, sqlcgen.New(tx)); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("iam: commit auth discovery tx: %w", err)
	}
	committed = true
	return nil
}

// GetOperatorByLogin 按用户名或邮箱查询 Platform Realm Operator（使用独立物理表 platform_operators）。
func (s *Store) GetOperatorByLogin(ctx context.Context, login string) (OperatorRecord, error) {
	row, err := sqlcgen.New(s.appPool).GetOperatorByLogin(ctx, login)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return OperatorRecord{}, ErrNotFound
		}
		return OperatorRecord{}, fmt.Errorf("iam: get operator by login: %w", err)
	}
	return OperatorRecord{
		ID:           row.ID,
		Username:     row.Username,
		Email:        row.Email,
		DisplayName:  row.DisplayName,
		PasswordHash: row.PasswordHash,
		Status:       row.Status,
		Version:      row.Version,
	}, nil
}

// GetOperatorByID 按主键查询 Platform Realm Operator。
func (s *Store) GetOperatorByID(ctx context.Context, id uuid.UUID) (OperatorRecord, error) {
	row, err := sqlcgen.New(s.appPool).GetOperatorByID(ctx, id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return OperatorRecord{}, ErrNotFound
		}
		return OperatorRecord{}, fmt.Errorf("iam: get operator by id: %w", err)
	}
	return OperatorRecord{
		ID:           row.ID,
		Username:     row.Username,
		Email:        row.Email,
		DisplayName:  row.DisplayName,
		PasswordHash: row.PasswordHash,
		Status:       row.Status,
		Version:      row.Version,
	}, nil
}

// GetIdentityByLogin 在受控认证发现连接上按用户名或邮箱查询全局 Identity。
func (s *Store) GetIdentityByLogin(ctx context.Context, login string) (IdentityRecord, error) {
	row, err := sqlcgen.New(s.discoveryPool).GetIdentityByLogin(ctx, login)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return IdentityRecord{}, ErrNotFound
		}
		return IdentityRecord{}, fmt.Errorf("iam: get identity by login: %w", err)
	}
	return IdentityRecord{
		ID:           row.ID,
		Username:     row.Username,
		Email:        row.Email,
		DisplayName:  row.DisplayName,
		PasswordHash: row.PasswordHash,
		Status:       row.Status,
	}, nil
}

// GetIdentityByID 在受控认证发现连接上按主键查询全局 Identity。
func (s *Store) GetIdentityByID(ctx context.Context, id uuid.UUID) (IdentityRecord, error) {
	row, err := sqlcgen.New(s.discoveryPool).GetIdentityByID(ctx, id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return IdentityRecord{}, ErrNotFound
		}
		return IdentityRecord{}, fmt.Errorf("iam: get identity by id: %w", err)
	}
	return IdentityRecord{
		ID:           row.ID,
		Username:     row.Username,
		Email:        row.Email,
		DisplayName:  row.DisplayName,
		PasswordHash: row.PasswordHash,
		Status:       row.Status,
	}, nil
}

// ListAccessibleMemberships 在受控只读认证发现事务内列出指定 Identity 可进入的全部有效 Membership。
func (s *Store) ListAccessibleMemberships(ctx context.Context, identityID uuid.UUID) ([]MembershipSummary, error) {
	var result []MembershipSummary
	err := s.withAuthDiscoveryTx(ctx, identityID, func(c context.Context, q *sqlcgen.Queries) error {
		rows, err := q.ListAccessibleMembershipsByIdentity(c, identityID)
		if err != nil {
			return fmt.Errorf("iam: list accessible memberships: %w", err)
		}
		result = make([]MembershipSummary, 0, len(rows))
		for _, r := range rows {
			result = append(result, MembershipSummary{
				MembershipID: r.ID,
				TenantID:     r.TenantID,
				IdentityID:   r.IdentityID,
				DisplayName:  r.DisplayName,
				Status:       r.Status,
				Version:      r.Version,
				IsOwner:      r.IsOwner,
				TenantCode:   r.TenantCode,
				TenantName:   r.TenantName,
				TenantStatus: r.TenantStatus,
			})
		}
		return nil
	})
	return result, err
}

// GetMembershipForIdentityByID 在受控只读认证发现事务内按 MembershipID 与 IdentityID 核对归属与状态。
func (s *Store) GetMembershipForIdentityByID(ctx context.Context, identityID, membershipID uuid.UUID) (MembershipSummary, error) {
	var result MembershipSummary
	err := s.withAuthDiscoveryTx(ctx, identityID, func(c context.Context, q *sqlcgen.Queries) error {
		r, err := q.GetMembershipForIdentityByID(c, sqlcgen.GetMembershipForIdentityByIDParams{
			ID:         membershipID,
			IdentityID: identityID,
		})
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return fmt.Errorf("iam: get membership by id: %w", err)
		}
		result = MembershipSummary{
			MembershipID: r.ID,
			TenantID:     r.TenantID,
			IdentityID:   r.IdentityID,
			DisplayName:  r.DisplayName,
			Status:       r.Status,
			Version:      r.Version,
			IsOwner:      r.IsOwner,
			TenantCode:   r.TenantCode,
			TenantName:   r.TenantName,
			TenantStatus: r.TenantStatus,
		}
		return nil
	})
	return result, err
}

// GetMembershipForIdentityByTenant 在受控只读认证发现事务内按 TenantID 与 IdentityID 核对归属与状态。
func (s *Store) GetMembershipForIdentityByTenant(ctx context.Context, identityID, tenantID uuid.UUID) (MembershipSummary, error) {
	var result MembershipSummary
	err := s.withAuthDiscoveryTx(ctx, identityID, func(c context.Context, q *sqlcgen.Queries) error {
		r, err := q.GetMembershipForIdentityByTenant(c, sqlcgen.GetMembershipForIdentityByTenantParams{
			TenantID:   tenantID,
			IdentityID: identityID,
		})
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return fmt.Errorf("iam: get membership by tenant: %w", err)
		}
		result = MembershipSummary{
			MembershipID: r.ID,
			TenantID:     r.TenantID,
			IdentityID:   r.IdentityID,
			DisplayName:  r.DisplayName,
			Status:       r.Status,
			Version:      r.Version,
			IsOwner:      r.IsOwner,
			TenantCode:   r.TenantCode,
			TenantName:   r.TenantName,
			TenantStatus: r.TenantStatus,
		}
		return nil
	})
	return result, err
}

// CreateOperatorParams 定义创建 Platform Realm Operator 所需字段。
type CreateOperatorParams struct {
	Username     string
	Email        string
	DisplayName  string
	PasswordHash string
	Status       string
}

// CreateOperator 创建一条 Platform Realm Operator 记录。
func (s *Store) CreateOperator(ctx context.Context, p CreateOperatorParams) (OperatorRecord, error) {
	audit, err := db.NewCreateAudit(ctx)
	if err != nil {
		return OperatorRecord{}, err
	}
	id, err := db.NewUUIDv7()
	if err != nil {
		return OperatorRecord{}, err
	}
	status := p.Status
	if status == "" {
		status = "active"
	}
	row, err := sqlcgen.New(s.appPool).CreateOperator(ctx, sqlcgen.CreateOperatorParams{
		ID:           id,
		Username:     p.Username,
		Email:        p.Email,
		DisplayName:  p.DisplayName,
		PasswordHash: p.PasswordHash,
		Status:       status,
		Version:      1,
		CreatedAt:    audit.CreatedAt,
		UpdatedAt:    audit.UpdatedAt,
		CreatedBy:    audit.CreatedBy,
		UpdatedBy:    audit.UpdatedBy,
	})
	if err != nil {
		return OperatorRecord{}, fmt.Errorf("iam: create operator: %w", err)
	}
	return OperatorRecord{
		ID:           row.ID,
		Username:     row.Username,
		Email:        row.Email,
		DisplayName:  row.DisplayName,
		PasswordHash: p.PasswordHash,
		Status:       row.Status,
		Version:      row.Version,
	}, nil
}

// CreateTenantParams 定义创建 Tenant 主记录所需字段。
type CreateTenantParams struct {
	Code   string
	Name   string
	Status string
}

// CreateTenant 创建一条 Tenant 记录。
func (s *Store) CreateTenant(ctx context.Context, p CreateTenantParams) (TenantRecord, error) {
	audit, err := db.NewCreateAudit(ctx)
	if err != nil {
		return TenantRecord{}, err
	}
	id, err := db.NewUUIDv7()
	if err != nil {
		return TenantRecord{}, err
	}
	status := p.Status
	if status == "" {
		status = "active"
	}
	row, err := sqlcgen.New(s.appPool).CreateTenant(ctx, sqlcgen.CreateTenantParams{
		ID:        id,
		Code:      p.Code,
		Name:      p.Name,
		Status:    status,
		CreatedAt: audit.CreatedAt,
		UpdatedAt: audit.UpdatedAt,
		CreatedBy: audit.CreatedBy,
		UpdatedBy: audit.UpdatedBy,
	})
	if err != nil {
		return TenantRecord{}, fmt.Errorf("iam: create tenant: %w", err)
	}
	return TenantRecord{
		ID:     row.ID,
		Code:   row.Code,
		Name:   row.Name,
		Status: row.Status,
	}, nil
}

// CreateIdentityParams 定义创建全局 Identity 所需字段。
type CreateIdentityParams struct {
	Username     string
	Email        string
	DisplayName  string
	PasswordHash string
	Status       string
}

// CreateIdentity 创建一条 Tenant Realm 全局 Identity 记录。
func (s *Store) CreateIdentity(ctx context.Context, p CreateIdentityParams) (IdentityRecord, error) {
	audit, err := db.NewCreateAudit(ctx)
	if err != nil {
		return IdentityRecord{}, err
	}
	id, err := db.NewUUIDv7()
	if err != nil {
		return IdentityRecord{}, err
	}
	status := p.Status
	if status == "" {
		status = "active"
	}
	row, err := sqlcgen.New(s.appPool).CreateIdentity(ctx, sqlcgen.CreateIdentityParams{
		ID:           id,
		Username:     p.Username,
		Email:        p.Email,
		DisplayName:  p.DisplayName,
		PasswordHash: p.PasswordHash,
		Status:       status,
		CreatedAt:    audit.CreatedAt,
		UpdatedAt:    audit.UpdatedAt,
		CreatedBy:    audit.CreatedBy,
		UpdatedBy:    audit.UpdatedBy,
	})
	if err != nil {
		return IdentityRecord{}, fmt.Errorf("iam: create identity: %w", err)
	}
	return IdentityRecord{
		ID:           row.ID,
		Username:     row.Username,
		Email:        row.Email,
		DisplayName:  row.DisplayName,
		PasswordHash: p.PasswordHash,
		Status:       row.Status,
	}, nil
}

// CreateMembershipParams 定义在目标 Tenant 内创建 Membership 所需字段。
type CreateMembershipParams struct {
	TenantID    uuid.UUID
	IdentityID  uuid.UUID
	DisplayName string
	Status      string
	IsOwner     bool
}

// CreateMembership 通过 sdk/db.WithTenantTx 在目标租户事务内写入 Membership，严格遵守 FORCE RLS。
func (s *Store) CreateMembership(ctx context.Context, p CreateMembershipParams) (MembershipSummary, error) {
	audit, err := db.NewCreateAudit(ctx)
	if err != nil {
		return MembershipSummary{}, err
	}
	id, err := db.NewUUIDv7()
	if err != nil {
		return MembershipSummary{}, err
	}
	status := p.Status
	if status == "" {
		status = "active"
	}

	tenantCtx := authctx.WithActiveTenant(ctx, p.TenantID.String())
	return db.WithTenantTxResult(tenantCtx, s.appPool, func(c context.Context, tx pgx.Tx) (MembershipSummary, error) {
		row, err := sqlcgen.New(tx).CreateMembership(c, sqlcgen.CreateMembershipParams{
			ID:          id,
			TenantID:    p.TenantID,
			IdentityID:  p.IdentityID,
			DisplayName: p.DisplayName,
			Status:      status,
			Version:     1,
			IsOwner:     p.IsOwner,
			CreatedAt:   audit.CreatedAt,
			UpdatedAt:   audit.UpdatedAt,
			CreatedBy:   audit.CreatedBy,
			UpdatedBy:   audit.UpdatedBy,
		})
		if err != nil {
			return MembershipSummary{}, fmt.Errorf("iam: create membership: %w", err)
		}
		return MembershipSummary{
			MembershipID: row.ID,
			TenantID:     row.TenantID,
			IdentityID:   row.IdentityID,
			DisplayName:  row.DisplayName,
			Status:       row.Status,
			Version:      row.Version,
			IsOwner:      row.IsOwner,
		}, nil
	})
}

// BumpMembershipVersion 在 TenantTx 内递增指定 Membership 的版本号，返回最新状态与版本号。
func (s *Store) BumpMembershipVersion(ctx context.Context, tenantID, membershipID uuid.UUID) (status string, version int64, err error) {
	audit, err := db.NewUpdateAudit(ctx)
	if err != nil {
		return "", 0, err
	}
	tenantCtx := authctx.WithActiveTenant(ctx, tenantID.String())
	err = db.WithTenantTx(tenantCtx, s.appPool, func(c context.Context, tx pgx.Tx) error {
		row, err := sqlcgen.New(tx).BumpMembershipVersion(c, sqlcgen.BumpMembershipVersionParams{
			ID:        membershipID,
			UpdatedAt: audit.UpdatedAt,
			UpdatedBy: audit.UpdatedBy,
		})
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			return fmt.Errorf("iam: bump membership version: %w", err)
		}
		status = row.Status
		version = row.Version
		return nil
	})
	return status, version, err
}

// BumpOperatorVersion 递增指定 Operator 的版本号，返回最新状态与版本号。
func (s *Store) BumpOperatorVersion(ctx context.Context, operatorID uuid.UUID) (status string, version int64, err error) {
	audit, err := db.NewUpdateAudit(ctx)
	if err != nil {
		return "", 0, err
	}
	row, err := sqlcgen.New(s.appPool).BumpOperatorVersion(ctx, sqlcgen.BumpOperatorVersionParams{
		ID:        operatorID,
		UpdatedAt: audit.UpdatedAt,
		UpdatedBy: audit.UpdatedBy,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", 0, ErrNotFound
		}
		return "", 0, fmt.Errorf("iam: bump operator version: %w", err)
	}
	return row.Status, row.Version, nil
}
