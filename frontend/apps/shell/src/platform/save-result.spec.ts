import { flushPromises, mount } from '@vue/test-utils'
import ElementPlus, { ElDialog, ElDrawer } from 'element-plus'
import { afterEach, expect, it, vi } from 'vitest'
import { createPlatformClient } from '@crane199709/sdk'
import { createPlatformI18n } from '../i18n'
import PlanPanel from './plan/PlanPanel.vue'
import SubAppPanel from './subapp/SubAppPanel.vue'
import OperatorPanel from './operator/OperatorPanel.vue'
import PlatformRolePanel from './role/PlatformRolePanel.vue'
import { createPlanApi } from './plan/plan-api'
import { createSubAppApi } from './subapp/sub-app-api'
import { createOperatorApi } from './operator/operator-api'
import { createPlatformRoleApi } from './role/platform-role-api'

const record = {
  id: 'one',
  code: 'example',
  name: '示例记录',
  account: 'operator',
  displayName: '示例运营',
  region: null,
  status: 'active',
  roleIds: [],
  permissions: [],
  subApps: [],
  dataPolicies: [],
  builtin: false,
  operatorCount: 0,
  memberQuota: null,
  storageQuotaMb: null,
  tokenQuota: null,
  version: '1.0.0',
  remoteEntries: {},
  sharedRequirements: {},
  createdAt: 'x',
  updatedAt: 'x',
}
const cases = [
  ['plan', '/platform/plans'],
  ['sub-app', '/platform/sub-apps'],
  ['operator', '/iam/platform/operators'],
  ['platform-role', '/iam/platform/roles'],
] as const
const ok = (data: unknown) => new Response(JSON.stringify({ code: 'ok', httpStatus: 200, data }))
const failure = () =>
  new Response(
    JSON.stringify({
      code: 'system.error',
      httpStatus: 503,
      userTip: '读取服务暂不可用',
      traceId: 'read-trace',
    }),
    { status: 503 },
  )
const wrappers: { unmount(): void }[] = []
afterEach(() => {
  wrappers.splice(0).forEach((w) => w.unmount())
  document.body.innerHTML = ''
  localStorage.clear()
  vi.unstubAllGlobals()
})

function setup(kind: (typeof cases)[number][0]) {
  localStorage.setItem(
    'forge.platform.session',
    JSON.stringify({ accessToken: 'a', refreshToken: 'r', operatorName: '运营' }),
  )
  const client = createPlatformClient(localStorage)
  const options = {
    global: { plugins: [createPlatformI18n(), ElementPlus] },
    attachTo: document.body,
  }
  const wrapper =
    kind === 'plan'
      ? mount(PlanPanel, { ...options, props: { api: createPlanApi(client) } })
      : kind === 'sub-app'
        ? mount(SubAppPanel, { ...options, props: { api: createSubAppApi(client) } })
        : kind === 'operator'
          ? mount(OperatorPanel, {
              ...options,
              props: {
                api: createOperatorApi(client),
                roleApi: createPlatformRoleApi(client),
                canResetMfa: false,
              },
            })
          : mount(PlatformRolePanel, { ...options, props: { api: createPlatformRoleApi(client) } })
  wrappers.push(wrapper)
  return wrapper
}

for (const [kind, base] of cases) {
  for (const mode of ['create', 'edit'] as const) {
    it(`${kind} ${mode} 写入成功即结束编辑，读取失败后重试只读取列表`, async () => {
      let reads = 0
      let release!: () => void
      const pending = new Promise<void>((resolve) => {
        release = resolve
      })
      const writes: string[] = []
      vi.stubGlobal(
        'fetch',
        vi.fn(async (url: string, init?: RequestInit) => {
          const path = new URL(url, location.origin).pathname.replace(/^\/api(?=\/)/, '')
          if (init?.method === 'PUT' || init?.method === 'POST') {
            writes.push(path)
            await pending
            return ok(record)
          }
          if (path === base) return ++reads === 2 ? failure() : ok([record])
          if (path.endsWith('permission-tree')) return ok({ menus: [], others: [] })
          return ok([])
        }),
      )
      const wrapper = setup(kind)
      await flushPromises()
      const action =
        mode === 'create'
          ? `${kind}-create`
          : `${kind}-edit-${kind === 'operator' ? record.account : record.code}`
      await wrapper.get(`[data-testid="${action}"]`).trigger('click')
      await flushPromises()
      const form = document.body.querySelector('form')!
      form.dispatchEvent(new Event('submit'))
      form.dispatchEvent(new Event('submit'))
      await flushPromises()
      expect(writes).toHaveLength(1)
      release()
      await flushPromises()
      expect(
        wrapper.findComponent(kind === 'operator' ? ElDialog : ElDrawer).props('modelValue'),
      ).toBe(false)
      expect(wrapper.text()).toContain('保存已成功')
      expect(wrapper.text()).toContain('读取服务暂不可用')
      await wrapper.get('[data-testid="list-refresh-retry"]').trigger('click')
      await flushPromises()
      expect(reads).toBe(3)
      expect(writes).toHaveLength(1)
      expect(wrapper.text()).not.toContain('读取服务暂不可用')
    })
  }
}

it('运营资料成功而角色分配失败时保留草稿，重试只分配角色', async () => {
  const writes: string[] = []
  vi.stubGlobal(
    'fetch',
    vi.fn(async (url: string, init?: RequestInit) => {
      const path = new URL(url, location.origin).pathname.replace(/^\/api(?=\/)/, '')
      if (init?.method === 'PUT') {
        writes.push(path)
        return path.endsWith('/roles') && writes.length === 2 ? failure() : ok(null)
      }
      return ok([record])
    }),
  )
  const wrapper = setup('operator')
  await flushPromises()
  await wrapper.get('[data-testid="operator-edit-operator"]').trigger('click')
  await flushPromises()
  const checkbox = document.body.querySelector(
    '.el-dialog input[type="checkbox"]',
  ) as HTMLInputElement
  checkbox.click()
  await flushPromises()
  const form = document.body.querySelector('form')!
  form.dispatchEvent(new Event('submit'))
  await flushPromises()
  expect(document.body.textContent).toContain('资料已保存，角色分配失败')
  expect(checkbox.checked).toBe(true)
  form.dispatchEvent(new Event('submit'))
  await flushPromises()
  expect(writes).toEqual([
    '/iam/platform/operators/one',
    '/iam/platform/operators/one/roles',
    '/iam/platform/operators/one/roles',
  ])
  expect(wrapper.findComponent(ElDialog).props('modelValue')).toBe(false)
})
