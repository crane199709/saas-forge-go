import { computed } from 'vue'
import { arrangeNavigation, type MenuItem } from '@crane199709/ui'
import { consolePageCatalog } from '../platform/console-pages'
import type { ConsoleAccess, ShellAppConfig } from '../shell'

/** 组装平台运营端的统一 ShellAppConfig。 */
export function createPlatformAppConfig(access: ConsoleAccess): ShellAppConfig {
  return {
    accessFailed: access.failed,
    // 菜单按当前 Operator 的平台权限显示，Token 换发后权限变化时随之出现或消失；位置按平台导航布局排列。
    createMenu: (t) =>
      computed<MenuItem[]>(() =>
        arrangeNavigation(
          consolePageCatalog
            .filter((page) => access.has(page.permission))
            .map((page) => ({
              page: page.path.slice(1),
              title: t(page.title),
              icon: page.icon,
              path: page.path,
            })),
          access.state.value.layout,
        ),
      ),
  }
}
