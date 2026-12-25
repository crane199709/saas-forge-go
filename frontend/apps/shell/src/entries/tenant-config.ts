import { computed, inject, provide } from 'vue'
import { useAccessControl, useTenantClient } from '@crane199709/sdk'
import { arrangeNavigation, type MenuItem } from '@crane199709/ui'
import { defaultNavigation, shellPages } from '../navigation/shell-pages'
import { subAppHostKey, type ShellAppConfig } from '../shell'
import { menuEntries } from '../tenant/menu-routes'
import NotificationBell from '../tenant/notification/NotificationBell.vue'
import { unreadCountKey, useUnreadCount } from '../tenant/notification/unread-count'
import TenantSwitcher from '../tenant/TenantSwitcher.vue'

/** 组装租户业务端的统一 ShellAppConfig。 */
export function createTenantAppConfig(): ShellAppConfig {
  return {
    actions: [NotificationBell, TenantSwitcher],
    setup() {
      provide(unreadCountKey, useUnreadCount(useTenantClient()))
    },
    layoutClass: (route) => ({
      'security-layout': route.path === '/security-settings',
      'workbench-layout': route.path === '/',
    }),
    createMenu(t) {
      const access = useAccessControl()
      const host = inject(subAppHostKey, undefined)
      return computed<MenuItem[]>(() => [
        { key: 'home', title: t('app.workbench'), icon: 'home', path: '/' },
        ...(access.has(['todo:read', 'notification:read', 'announcement:read'])
          ? [
              {
                key: 'notifications',
                title: '通知中心',
                icon: 'bell',
                path: '/notifications',
              } satisfies MenuItem,
            ]
          : []),
        // 工作台与通知中心固定在顶部，其余按租户的导航布局排列。
        ...arrangeNavigation(
          defaultNavigation(
            // Shell 自带的租户管理页按 iam 的管理权限码显示，授权被撤销后随权限刷新隐藏。
            shellPages(t).filter((page) => access.has(page.permission)),
            // 导航只列出已注册的 Sub-App：菜单可见、套餐允许且在当前环境登记了入口地址
            menuEntries(access.menus(), host?.codes() ?? new Set()),
          ),
          access.layout(),
        ),
      ])
    },
  }
}
