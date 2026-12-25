import type { Pinia } from 'pinia'
import { inject, ref, type Component, type ComputedRef, type InjectionKey, type Ref } from 'vue'
import type { RouteLocationNormalizedLoaded } from 'vue-router'
import {
  platformClientKey,
  tenantClientKey,
  type PlatformClient,
  type TenantClient,
} from '@crane199709/sdk'
import type { MenuItem } from '@crane199709/ui'
import { createPlatformAccess } from './platform/access'
import type { SubAppHost } from './tenant/sub-app-host'

/** 当前运行中的 Shell Realm：平台运营端或租户业务端。 */
export type ShellRealm = 'platform' | 'tenant'

/** 当前 Shell Realm 注入键；两个入口在启动时分别提供 `'platform'` 与 `'tenant'`。 */
export const shellRealmKey: InjectionKey<ShellRealm> = Symbol('forge.shell.realm')

/**
 * 统一 App 布局的 Realm 适配配置，由各入口或测试挂载辅助提供。
 * 将菜单计算、顶栏附加操作组件与权限失败态作为配置注入，使平台端构建不引入租户端专属组件。
 */
export interface ShellAppConfig {
  createMenu: (t: (key: string) => string) => ComputedRef<MenuItem[]>
  /** 顶栏左侧位于 UserMenu 之前的 Realm 专属操作组件（如租户端的通知铃铛与租户切换器）。 */
  actions?: Component[]
  /** 平台端权限读取失败标志；存在且为 true 时在内容区顶部展示失败提示。 */
  accessFailed?: Ref<boolean>
  /** 租户端窄屏路由样式开关。 */
  layoutClass?: (route: RouteLocationNormalizedLoaded) => Record<string, boolean>
  /** 挂载布局时执行的附加初始化（如租户端提供未读数上下文）。 */
  setup?: () => void
}

export const shellAppKey: InjectionKey<ShellAppConfig> = Symbol('forge.shell.app')

/** 读取当前组件所处 Realm；若组件单测未显式提供 `shellRealmKey`，则按注入的客户端类型推断。 */
export function useShellRealm(): ShellRealm {
  const provided = inject(shellRealmKey, undefined)
  if (provided) return provided
  if (inject(platformClientKey, undefined)) return 'platform'
  if (inject(tenantClientKey, undefined)) return 'tenant'
  throw new Error('Shell must provide shellRealmKey or a Realm client')
}

/**
 * Shell 持有的当前 Operator 平台权限：随会话读取，菜单、首页与路由守卫共用。
 * 读取失败时保留上一次的权限并记下 `failed`，避免一次故障就收起正在编辑的页面。
 */
export function createConsoleAccess(client: Pick<PlatformClient, 'api' | 'session'>) {
  const access = createPlatformAccess(client)
  const failed = ref(false)
  let current: Promise<void> = Promise.resolve()

  async function read() {
    if (!client.session()) {
      access.clear()
      failed.value = false
      return
    }
    try {
      await access.load()
      failed.value = false
    } catch (error) {
      console.error(error)
      failed.value = true
    }
  }

  return {
    ...access,
    failed,
    /** 按当前会话重新读取权限。 */
    reload() {
      current = read()
      return current
    },
    /** 最近一次读取完成。 */
    ready: () => current,
  }
}

export type ConsoleAccess = ReturnType<typeof createConsoleAccess>

export const consoleAccessKey: InjectionKey<ConsoleAccess> = Symbol('consoleAccess')

export function useConsoleAccess() {
  const access = inject(consoleAccessKey)
  if (!access) throw new Error('Shell must provide ConsoleAccess')
  return access
}

export function usePlatformClient(): PlatformClient {
  const client = inject(platformClientKey)
  if (!client) throw new Error('Shell must provide a PlatformClient')
  return client
}

export function useTenantShellClient(): TenantClient {
  const client = inject(tenantClientKey)
  if (!client) throw new Error('Shell must provide a TenantClient')
  return client
}

/** Shell 中的 Sub-App 宿主，供导航与占位区域读取加载状态。 */
export const subAppHostKey: InjectionKey<SubAppHost> = Symbol('forge.shell.subApps')

/** 切换或退出租户后重载 Shell：卸载全部 Sub-App、清空共享 Pinia 状态，再整页回到首页。 */
export const reloadShellKey: InjectionKey<() => void | Promise<void>> = Symbol('forge.shell.reload')

/**
 * 创建切换租户时的重载：Sub-App 与共享 Pinia 中都可能有属于旧租户的状态，先卸载全部 Sub-App、清空共享状态，再整页重载，
 * 以新 Token 重新加载菜单与 Sub-App。
 *
 * @param navigate 整页跳转，默认回到首页
 */
export function createShellReload(
  host: Pick<SubAppHost, 'unloadAll'>,
  pinia: Pinia,
  navigate: () => void = () => location.assign('/'),
) {
  return async () => {
    await host.unloadAll()
    pinia.state.value = {}
    navigate()
  }
}
