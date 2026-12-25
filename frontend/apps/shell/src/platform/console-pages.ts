import type { MenuIconName } from '@crane199709/ui'
import { permissions } from './access'

/** 平台管理页元信息，按此顺序列在侧边菜单中；`/` 跳到其中第一个有权限的页面。 */
export const consolePageCatalog = [
  {
    path: '/tenants',
    title: 'tenant.title',
    icon: 'office-building',
    permission: permissions.tenantRead,
  },
  {
    path: '/plans',
    title: 'plan.title',
    icon: 'price-tag',
    permission: permissions.planManage,
  },
  {
    path: '/sub-apps',
    title: 'subApp.title',
    icon: 'grid',
    permission: permissions.subAppManage,
  },
  {
    path: '/ai-models',
    title: 'aiModel.title',
    icon: 'collection',
    permission: permissions.opsManage,
  },
  {
    path: '/operators',
    title: 'operator.title',
    icon: 'user',
    permission: permissions.operatorManage,
  },
  {
    path: '/identities',
    title: 'identity.title',
    icon: 'search',
    permission: permissions.identityMfaReset,
  },
  {
    path: '/roles',
    title: 'platformRole.title',
    icon: 'avatar',
    permission: permissions.roleManage,
  },
  {
    path: '/audit',
    title: 'audit.title',
    icon: 'document',
    permission: permissions.auditRead,
  },
  {
    path: '/onboarding',
    title: 'onboarding.title',
    icon: 'guide',
    permission: permissions.onboardingRead,
  },
  {
    path: '/service-credentials',
    title: 'serviceCredential.title',
    icon: 'key',
    permission: permissions.serviceCredentialManage,
  },
  {
    path: '/task-runs',
    title: 'taskRun.title',
    icon: 'timer',
    permission: permissions.opsRead,
  },
  {
    path: '/dead-events',
    title: 'deadEvent.title',
    icon: 'warning',
    permission: permissions.opsRead,
  },
  {
    path: '/announcements',
    title: 'announcement.title',
    icon: 'bell',
    permission: permissions.announcementManage,
  },
  {
    path: '/data-security',
    title: 'dataSecurity.title',
    icon: 'lock',
    permission: permissions.dataSecurityRead,
  },
  // 菜单管理页在默认导航中放在最后。
  {
    path: '/menu-layout',
    title: 'menuLayout.title',
    icon: 'menu',
    permission: permissions.menuManage,
  },
] as const satisfies readonly {
  path: string
  title: string
  /** 图标名，见 `@crane199709/ui` 的 `resolveMenuIcon` 白名单；写错名字在编译期暴露。 */
  icon: MenuIconName
  permission: string
}[]
