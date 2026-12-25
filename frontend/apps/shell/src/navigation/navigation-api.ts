import type { MenuNode, NavigationLayout, PlatformClient, TenantClient } from '@crane199709/sdk'
import type { ShellRealm } from '../shell'

/** 管理页读取的导航布局；Platform 端不含 `menus`，Tenant 端 `menus` 按套餐裁剪。 */
export interface NavigationLayoutResponse {
  layout: NavigationLayout | null
  menus?: MenuNode[]
}

/** 导航布局接口：platform 需要 `platform:menu:manage`，tenant 需要 `iam:menu:manage`。 */
export function createNavigationApi(
  client: Pick<PlatformClient | TenantClient, 'api'>,
  realm: ShellRealm,
) {
  const path = realm === 'platform' ? '/iam/platform/navigation-layout' : '/iam/navigation-layout'
  return {
    read: () => client.api<NavigationLayoutResponse>(path, { method: 'GET' }),
    replace: (layout: NavigationLayout) =>
      client.api<NavigationLayout>(path, {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(layout),
      }),
    reset: () => client.api<null>(path, { method: 'DELETE' }),
  }
}
