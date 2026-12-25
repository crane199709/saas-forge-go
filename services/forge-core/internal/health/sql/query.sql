-- name: Ping :one
-- Ping 验证 forge-core 数据库连接与查询通道正常。
SELECT 1::int AS ok;
