import { defineConfig } from '@playwright/test'

export default defineConfig({
  testDir: './e2e',
  testIgnore: ['**/main-flow/**', '**/visual/**', '**/template-dev/**'],
  fullyParallel: false,
  workers: 1,
  use: {
    channel: 'chromium',
    // 两种源地址都连接本测试启动的 IPv4 服务，避免误用用户已有的 IPv6 开发服务。
    launchOptions: { args: ['--host-resolver-rules=MAP localhost 127.0.0.1'] },
    baseURL: 'http://127.0.0.1:5174',
    viewport: { width: 1280, height: 900 },
    trace: 'retain-on-failure',
  },
  webServer: [
    {
      command: 'pnpm --filter @forge/demo-sub-app dev --host 127.0.0.1 --port 5177',
      url: 'http://127.0.0.1:5177',
      reuseExistingServer: false,
    },
    {
      command:
        'pnpm --filter @forge/shell preview:platform --host 127.0.0.1 --port 5173 --strictPort',
      url: 'http://127.0.0.1:5173',
      reuseExistingServer: false,
    },
    {
      command: 'pnpm --filter @forge/shell preview:tenant --host 127.0.0.1 --port 5174',
      url: 'http://127.0.0.1:5174',
      reuseExistingServer: false,
    },
    {
      command: 'pnpm --filter @forge/demo-sub-app preview --host 127.0.0.1 --port 5175',
      url: 'http://127.0.0.1:5175/remoteEntry.js',
      reuseExistingServer: false,
    },
    {
      command:
        'pnpm --filter @forge/demo-sub-app preview --outDir dist-v2 --host 127.0.0.1 --port 5176',
      url: 'http://127.0.0.1:5176/remoteEntry.js',
      reuseExistingServer: false,
    },
  ],
})
