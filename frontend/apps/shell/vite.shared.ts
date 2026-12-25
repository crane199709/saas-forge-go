import vue from '@vitejs/plugin-vue'
import { federation } from '@module-federation/vite'
import ElementPlus from 'unplugin-element-plus/vite'
import { ElementPlusResolver } from 'unplugin-vue-components/resolvers'
import Components from 'unplugin-vue-components/vite'
import type { Plugin, UserConfig } from 'vite'
import { sharedDependencies, sharedVersions } from '../../federation.shared.ts'

export type ShellBuildRealm = 'platform' | 'tenant'

function shellEntryPlugin(realm: ShellBuildRealm): Plugin {
  const title = realm === 'platform' ? 'SaaS Forge 平台控制台' : 'SaaS Forge'
  const entry = `/src/entries/${realm}.ts`
  return {
    name: `forge-shell-entry-${realm}`,
    transformIndexHtml: {
      order: 'pre',
      handler(html) {
        return html
          .replace(/<title>[^<]*<\/title>/, `<title>${title}</title>`)
          .replace('/src/entries/tenant.ts', entry)
      },
    },
  }
}

function gatewayProxy() {
  const target = process.env.FORGE_DEV_GATEWAY ?? 'http://localhost:8080'
  return {
    '^/api(?:/|\\?|$)': {
      target,
      rewrite: (path: string) => path.replace(/^\/api(?:\/|(?=\?|$))/, '/'),
    },
    '^/iam(?:/|\\?|$)': target,
  }
}

/**
 * 构建或启动指定 Realm 的独立 Shell 入口：
 * - platform（默认 5173）：按需引入 Element Plus，不加载 Module Federation 运行时；
 * - tenant（默认 5174）：全量共享 Element Plus 并以 Module Federation 宿主加载外部 Sub-App。
 */
export function createShellViteConfig(realm: ShellBuildRealm): UserConfig {
  const isPlatform = realm === 'platform'
  const port = isPlatform ? 5173 : 5174
  const proxy = gatewayProxy()

  return {
    plugins: [
      vue(),
      shellEntryPlugin(realm),
      ...(isPlatform
        ? [
            // 按需引入 Element Plus：模板中的 <el-*> 由 Components 解析，脚本中具名导入的组件（含 @crane199709/ui）由 ElementPlus 补上样式。
            Components({
              resolvers: [ElementPlusResolver({ importStyle: 'css' })],
              dts: false,
            }),
            ElementPlus({}),
          ]
        : [
            federation({
              name: 'tenant_shell',
              remotes: {},
              shared: sharedDependencies(true),
              shareStrategy: 'loaded-first',
              dts: false,
            }),
          ]),
    ],
    ...(isPlatform ? {} : { define: { __SHARED_VERSIONS__: JSON.stringify(sharedVersions()) } }),
    build: {
      outDir: isPlatform ? 'dist/platform-console' : 'dist/tenant-app',
      emptyOutDir: true,
    },
    server: {
      port,
      strictPort: true,
      proxy,
    },
    preview: {
      port,
      proxy,
    },
  }
}
