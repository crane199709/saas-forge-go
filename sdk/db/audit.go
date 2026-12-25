package db

import (
	"context"
	"errors"
	"time"

	"github.com/crane199709/saas-forge-go/sdk/authctx"
)

// ErrMissingActor 表示请求上下文中既没有已校验的认证主体，也没有通过 authctx.WithActorID 显式绑定审计操作人。
var ErrMissingActor = errors.New("db: missing audit actor in context")

// AuditColumns 承载 ADR-0006 规定的 5 个标准实体审计列，用于在 sqlc 或手写 SQL 中显式维护，
// 不依赖隐式 ORM 回调。
type AuditColumns struct {
	CreatedAt time.Time // 创建时间（UTC）
	UpdatedAt time.Time // 最后更新时间（UTC）
	CreatedBy string    // 创建人标识（MembershipID / OperatorID / 系统操作人）
	UpdatedBy string    // 最后更新人标识
	Deleted   bool      // 逻辑删除标记，新建时固定为 false
}

// UpdateAudit 承载常规更新（UPDATE）时需要显式写入的标准审计列。
type UpdateAudit struct {
	UpdatedAt time.Time // 更新时间（UTC）
	UpdatedBy string    // 更新人标识
}

// SoftDeleteAudit 承载逻辑删除（UPDATE ... SET deleted = true）时需要显式写入的标准审计列。
type SoftDeleteAudit struct {
	UpdatedAt time.Time // 删除时间（UTC）
	UpdatedBy string    // 执行删除的操作人标识
	Deleted   bool      // 固定为 true
}

// NewCreateAudit 从 ctx 提取当前操作人，构造 INSERT 语句所需的 5 个标准审计列。
// 可选参数 now（Go 可变参数语法 ...time.Time）用于在单元测试中注入固定时间；不传时默认使用 time.Now().UTC()。
func NewCreateAudit(ctx context.Context, now ...time.Time) (AuditColumns, error) {
	actor, ok := authctx.ActorIDFrom(ctx)
	if !ok {
		return AuditColumns{}, ErrMissingActor
	}
	ts := resolveTimestamp(now)
	return AuditColumns{
		CreatedAt: ts,
		UpdatedAt: ts,
		CreatedBy: actor,
		UpdatedBy: actor,
		Deleted:   false,
	}, nil
}

// NewUpdateAudit 从 ctx 提取当前操作人，构造 UPDATE 语句所需的审计列。
func NewUpdateAudit(ctx context.Context, now ...time.Time) (UpdateAudit, error) {
	actor, ok := authctx.ActorIDFrom(ctx)
	if !ok {
		return UpdateAudit{}, ErrMissingActor
	}
	return UpdateAudit{
		UpdatedAt: resolveTimestamp(now),
		UpdatedBy: actor,
	}, nil
}

// NewSoftDeleteAudit 从 ctx 提取当前操作人，构造逻辑删除（将 deleted 置为 true）所需的审计列。
func NewSoftDeleteAudit(ctx context.Context, now ...time.Time) (SoftDeleteAudit, error) {
	actor, ok := authctx.ActorIDFrom(ctx)
	if !ok {
		return SoftDeleteAudit{}, ErrMissingActor
	}
	return SoftDeleteAudit{
		UpdatedAt: resolveTimestamp(now),
		UpdatedBy: actor,
		Deleted:   true,
	}, nil
}

// resolveTimestamp 统一将时间戳归一化为 UTC，避免不同部署节点本地时区不一致导致时间偏差。
func resolveTimestamp(now []time.Time) time.Time {
	if len(now) > 0 && !now[0].IsZero() {
		return now[0].UTC()
	}
	return time.Now().UTC()
}
