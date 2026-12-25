import type { PlatformClient, TenantClient } from '@crane199709/sdk'
import type { ShellRealm } from '../shell'

export interface Announcement {
  id: string
  title: string
  body: string
  subApp: string | null
  route: string | null
  expiresAt: string | null
  publishedAt: string
  revoked: boolean
  /** 仅 Platform Realm 返回。 */
  allTenants?: boolean
  /** 仅 Platform Realm 返回。 */
  tenantIds?: string[]
}

export interface PublishAnnouncement {
  title: string
  body: string
  subApp: string | null
  route: string | null
  expiresAt: string | null
  allTenants?: boolean
  tenantIds?: string[]
}

export function createAnnouncementApi(
  client: Pick<PlatformClient | TenantClient, 'api'>,
  realm: ShellRealm,
) {
  const base = realm === 'platform' ? '/iam/platform/announcements' : '/iam/announcements/manage'
  return {
    list: () => client.api<Announcement[]>(base),
    publish: (input: PublishAnnouncement) =>
      client.api<Announcement>(base, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(input),
      }),
    revoke: (id: string) => client.api<null>(`${base}/${id}/revoke`, { method: 'POST' }),
  }
}
