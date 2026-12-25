import type { Page, PlatformClient, TenantClient } from '@crane199709/sdk'
import type { ShellRealm } from '../shell'

/** IAM 审计查询接口返回的一条 Audit Event，由 Shell 维护，不属于通用 SDK。 */
export interface AuditEvent {
  id: string
  occurredAt: string
  category: 'login' | 'permission' | 'operation'
  action: string
  actorId: string | null
  /** 操作人未知或已删除时为 null。 */
  actorAccount: string | null
  actorName: string | null
  resourceType: string | null
  resourceId: string | null
  outcome: 'success' | 'failure'
  errorCode: string | null
  detail: Record<string, unknown>
  service: string
  traceId: string | null
}

export interface AuditQuery {
  page: number
  size: number
  /** ISO 8601 时间，含。 */
  from?: string
  /** ISO 8601 时间，不含。 */
  to?: string
  /** 操作人账号或显示名中包含的文字。 */
  actor?: string
  action?: string
  resourceType?: string
  resourceId?: string
}

/** 按 Realm 查询审计事件：platform 对应 `platform:audit:read`，tenant 对应 `iam:audit:read`。 */
export function createAuditApi(
  client: Pick<PlatformClient | TenantClient, 'page'>,
  realm: ShellRealm,
) {
  const path = realm === 'platform' ? '/iam/platform/audit/events' : '/iam/audit/events'
  return {
    events: (query: AuditQuery): Promise<Page<AuditEvent>> => {
      const params = new URLSearchParams()
      for (const [key, value] of Object.entries(query)) {
        if (value !== undefined && value !== '') params.set(key, String(value))
      }
      return client.page<AuditEvent>(`${path}?${params}`)
    },
  }
}

export type AuditApi = ReturnType<typeof createAuditApi>
