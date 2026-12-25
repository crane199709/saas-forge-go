import type { PlatformClient, TenantClient } from '@crane199709/sdk'
import type { ShellRealm } from '../shell'

export type Strategy =
  | 'mask_middle'
  | 'mask_tail4'
  | 'keepFirst'
  | 'replace'
  | 'email'
  | 'phone'
  | 'idcard'
  | 'bankcard'
  | 'name'

export interface MaskingRule {
  code: string
  name: string
  rule: { strategy: Strategy; keepFirst: number | null; replacement: string | null }
}

export interface DataGrade {
  grade: string
  name: string
  defaultRule: string
  exportAllowed: boolean
}

export interface SensitiveField {
  service: string
  path: string
  grade: string
  defaultRule: string | null
  overrideRule: string | null
  effectiveRule: string | null
  status: 'active' | 'missing-rule'
  exportAllowed: boolean
}

export interface MaskingPreview {
  success: boolean
  value: string | null
  errorCode: string | null
  errorMessage: string | null
}

/**
 * 数据安全接口：
 * - Platform Realm：维护全局脱敏规则与数据分级默认规则；
 * - Tenant Realm：查看敏感字段清单并配置租户级覆盖规则。
 */
export function createDataSecurityApi(
  client: Pick<PlatformClient | TenantClient, 'api'>,
  realm: ShellRealm,
) {
  const base = realm === 'platform' ? '/iam/platform/data-security' : '/iam/data-security'
  const fieldPath = (field: SensitiveField) =>
    `${base}/fields/${encodeURIComponent(field.service)}/${encodeURIComponent(field.path)}/rule`
  const send = <T>(method: string, path: string, body?: unknown) =>
    client.api<T>(path, {
      method,
      headers: body === undefined ? undefined : { 'Content-Type': 'application/json' },
      body: body === undefined ? undefined : JSON.stringify(body),
    })

  return {
    rules: () => client.api<MaskingRule[]>(`${base}/rules`),
    preview: (ruleCode: string, value: string) =>
      send<MaskingPreview>('POST', `${base}/preview`, { ruleCode, value }),
    // Platform Realm 专用
    create: (rule: MaskingRule) => send<MaskingRule>('POST', `${base}/rules`, rule),
    update: (rule: MaskingRule) =>
      send<MaskingRule>('PUT', `${base}/rules/${encodeURIComponent(rule.code)}`, {
        name: rule.name,
        rule: rule.rule,
      }),
    remove: (code: string) => send<null>('DELETE', `${base}/rules/${encodeURIComponent(code)}`),
    grades: () => client.api<DataGrade[]>(`${base}/grades`),
    setGrade: (grade: string, defaultRule: string) =>
      send<DataGrade>('PUT', `${base}/grades/${encodeURIComponent(grade)}`, { defaultRule }),
    // Tenant Realm 专用
    fields: () => client.api<SensitiveField[]>(`${base}/fields`),
    setRule: (field: SensitiveField, ruleCode: string) =>
      send<SensitiveField>('PUT', fieldPath(field), { ruleCode }),
    resetRule: (field: SensitiveField) => send<null>('DELETE', fieldPath(field)),
  }
}
