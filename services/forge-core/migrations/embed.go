// Package migrations 将 forge-core 的 goose SQL 迁移脚本通过 embed.FS 嵌入服务二进制，
// 供启动阶段由独立迁移账号（core_migrator）执行。
package migrations

import "embed"

// FS 包含 core schema 下的全部版本化 SQL 迁移文件。
//
//go:embed *.sql
var FS embed.FS
