// Package db 提供 PostgreSQL 17 运行期连接池辅助函数、使用独立迁移账号执行的嵌入式 goose 迁移、
// 应用侧 UUIDv7 主键生成、标准实体审计列构造器，以及基于事务级 RLS 绑定当前租户的 TenantTx 工具。
package db

import (
	"fmt"

	"github.com/google/uuid"
)

// NewUUIDv7 生成按时间递增的 RFC 9562 UUIDv7 标识（平台统一用作实体主键，对 B-Tree 索引写入更友好）。
func NewUUIDv7() (uuid.UUID, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return uuid.Nil, fmt.Errorf("db: generate uuidv7: %w", err)
	}
	return id, nil
}

// MustUUIDv7 生成一个 UUIDv7；若系统随机数源异常导致失败则直接 panic，常用于测试或不可恢复场景。
func MustUUIDv7() uuid.UUID {
	id, err := NewUUIDv7()
	if err != nil {
		panic(err)
	}
	return id
}

// ParseUUID 校验并解析标准格式的 UUID 字符串。
func ParseUUID(raw string) (uuid.UUID, error) {
	id, err := uuid.Parse(raw)
	if err != nil {
		return uuid.Nil, fmt.Errorf("db: parse uuid %q: %w", raw, err)
	}
	return id, nil
}
