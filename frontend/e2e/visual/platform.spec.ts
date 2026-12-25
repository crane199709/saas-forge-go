import { expect, test, type Page, type Route } from '@playwright/test'
import { expectExpandedMenusSettled, expectTableDensity, ok, onePage, viewports } from './support'

test.use({ baseURL: 'http://127.0.0.1:5183' })

const permissions = [
  'platform:announcement:manage',
  'platform:tenant:read',
  'platform:tenant:manage',
  'platform:plan:manage',
  'platform:sub-app:manage',
  'platform:operator:manage',
  'platform:role:manage',
  'platform:audit:read',
  'platform:ops:read',
  'platform:ops:manage',
  'platform:identity-mfa:reset',
  'platform:menu:manage',
]

// 数据覆盖最长值、空值和各种状态，截图才能暴露布局问题。
const tenant = (
  id: string,
  name: string,
  status: string,
  adminContact: string,
  region: string | null,
  planId: string | null,
) => ({
  id,
  name,
  status,
  adminContact,
  region,
  planId,
  expiresAt: null,
  purgeAt: null,
  purgedAt: null,
  createdAt: '2026-10-28T00:00:00Z',
})
const tenants = [
  tenant('t1', '示例科技有限公司', 'active', 'owner@example.com', 'east', 'pro'),
  tenant(
    't2',
    '华东大区供应链协同服务股份有限公司',
    'trial',
    'supply.chain.administrator@example-enterprise.com',
    null,
    'basic',
  ),
  tenant('t3', '已停用客户', 'suspended', '13800000000', 'west', null),
]
const detail = {
  tenant: tenants[0],
  allowedTransitions: ['suspended', 'deleted'],
  statusChanges: [
    {
      fromStatus: null,
      toStatus: 'active',
      reason: '开通',
      changedAt: '2026-10-28T00:00:00Z',
    },
  ],
  initializations: [
    { service: 'forge-iam', status: 'succeeded', error: null },
    { service: 'demo-service', status: 'failed', error: 'ForgeException: tenant.initFailed' },
  ],
}

const treePermission = (code: string, name: string, sharedWith: string[] = []) => ({
  code,
  name,
  sharedWith,
})
const treePage = (
  code: string,
  name: string,
  app: string,
  permission: ReturnType<typeof treePermission>,
  actions: ReturnType<typeof treePermission>[] = [],
) => ({ code, name, icon: null, app, permission, actions, children: [] })
const treeGroup = (code: string, name: string, children: ReturnType<typeof treePage>[]) => ({
  code,
  name,
  icon: 'grid',
  app: null,
  permission: null,
  actions: [],
  children,
})
const catalogTree = {
  menus: [
    treeGroup('demo', '示例应用', [
      treePage(
        'demo.overview',
        '订单概览',
        'demo',
        treePermission('order:read', '查看订单', ['demo.attachments']),
        [
          treePermission('order:create', '创建订单'),
          treePermission('order:update', '修改订单'),
          treePermission('order:delete', '删除订单'),
          treePermission('order:import', '导入订单'),
          treePermission('order:export', '导出订单'),
        ],
      ),
      treePage(
        'demo.attachments',
        '订单附件',
        'demo',
        treePermission('order:read', '查看订单', ['demo.overview']),
      ),
    ]),
    treeGroup('crm', '客户管理', [
      treePage('crm.customers', '客户列表', 'crm', treePermission('customer:read', '查看客户'), [
        treePermission('customer:export', '导出客户'),
      ]),
    ]),
  ],
  others: [
    ['report:view', '查看报表', '报表'],
    ['member:invite', '邀请成员', '成员'],
  ].map(([code, name, group]) => ({ code, name, service: 'demo-service', group })),
}
const plan = (
  id: string,
  name: string,
  granted: string[],
  subApps: string[],
  memberQuota: number | null,
  storageQuotaMb: number | null,
  tokenQuota: number | null = null,
) => ({
  id,
  code: id,
  name,
  permissions: granted,
  subApps,
  memberQuota,
  storageQuotaMb,
  tokenQuota,
  updatedAt: '2026-10-28T00:00:00Z',
})
const plans = [
  plan(
    'pro',
    '专业版',
    ['customer:read', 'order:read'],
    ['demo', 'crm', 'wms'],
    200,
    102400,
    5_000_000_000,
  ),
  plan('basic', '基础版', ['order:read'], [], 5, 1024),
  plan('enterprise', '旗舰企业定制版', [], ['demo'], null, null),
]
const subApps = [
  {
    id: 's1',
    code: 'demo',
    name: '示例子应用',
    version: '1.2.0',
    remoteEntries: {
      production: 'https://cdn.example.com/sub-apps/demo/1.2.0/remoteEntry.js',
      staging: 'https://staging.example.com/remoteEntry.js',
    },
    sharedRequirements: { vue: '3.5.0', 'element-plus': '2.14.0' },
    updatedAt: '2026-10-28T00:00:00Z',
  },
]
const roles = [
  {
    id: 'r1',
    code: 'super-admin',
    name: '超级管理员',
    builtin: true,
    operatorCount: 2,
    permissions: [],
    dataPolicies: [],
  },
  {
    id: 'r2',
    code: 'east-operations',
    name: '华东区域运营',
    builtin: false,
    operatorCount: 12,
    permissions: ['platform:tenant:read', 'platform:plan:manage'],
    dataPolicies: [{ resource: 'tenant', scope: 'all' }],
  },
]
const resources = [
  {
    code: 'tenant',
    name: '租户',
    service: 'forge-platform',
    scopes: ['all'],
    attributes: [{ name: 'resource.region', label: '区域', type: 'string', multiValued: false }],
  },
]
const rolePermissions = [
  ['platform:tenant:read', '查看租户', '租户'],
  ['platform:tenant:manage', '管理租户', '租户'],
  ['platform:plan:manage', '管理套餐', '套餐'],
].map(([code, name, group]) => ({ code, name, service: 'forge-platform', group }))
const operators = [
  {
    id: 'o1',
    account: 'zhangwei',
    displayName: '张伟',
    region: 'east',
    status: 'active',
    roleIds: ['r1', 'r2'],
    createdAt: '2026-10-28T00:00:00Z',
  },
  {
    id: 'o2',
    account: 'contractor.operations.long',
    displayName: '外包运营人员',
    region: null,
    status: 'disabled',
    roleIds: [],
    createdAt: '2026-10-28T00:00:00Z',
  },
]
const events = [
  {
    id: 'a',
    occurredAt: '2026-11-08T09:30:00Z',
    category: 'operation',
    action: 'platform.tenant.create',
    actorId: 'u',
    actorAccount: 'zhangwei',
    actorName: '张伟',
    resourceType: 'tenant',
    resourceId: 't1',
    outcome: 'success',
    errorCode: null,
    detail: {},
    service: 'forge-platform',
    traceId: 't',
  },
  {
    id: 'b',
    occurredAt: '2026-11-08T09:40:00Z',
    category: 'login',
    action: 'auth.login',
    actorId: null,
    actorAccount: null,
    actorName: null,
    resourceType: null,
    resourceId: null,
    outcome: 'failure',
    errorCode: 'auth.invalidCredentials',
    detail: {},
    service: 'forge-iam',
    traceId: 't',
  },
]
const services = [
  { service: 'demo-service', available: true },
  { service: 'crm-service', available: false },
]
const aiModels = [
  {
    id: 'deepseek-chat',
    name: 'DeepSeek Chat',
    provider: 'DEEPSEEK',
    modelId: 'deepseek-chat',
    baseUrl: 'https://api.deepseek.com',
    capabilities: ['CHAT', 'TOOLS'],
    contextWindow: 65536,
    credentialKind: 'API_KEY',
    status: 'ENABLED',
  },
  {
    id: 'reference-model',
    name: '华东研发团队多模态推理与代码协作专用模型',
    provider: 'OPENAI_COMPATIBLE',
    modelId: 'research/qwen3.5-397b-a17b-thinking-2026-11',
    baseUrl: 'https://models.example-enterprise.com/compatible/v1',
    capabilities: ['CHAT', 'TOOLS', 'VISION', 'REASONING'],
    contextWindow: 1048576,
    credentialKind: 'REFERENCE',
    status: 'DISABLED',
  },
  {
    id: 'legacy-model',
    name: '历史目录项',
    provider: 'OPENAI_COMPATIBLE',
    modelId: 'legacy-chat',
    baseUrl: 'https://legacy.example.com/v1',
    capabilities: ['CHAT'],
    contextWindow: 8192,
    credentialKind: null,
    status: 'ENABLED',
  },
]
const deadEvents = ['PENDING', 'REPLAYED', 'ABANDONED'].map((status, index) => ({
  id: `d${index}`,
  consumerGroup: 'orders-group',
  eventId: `e${index}`,
  tenantId: index === 2 ? null : '018d0000-0000-7000-8000-000000000010',
  topic: 'order-created',
  tag: 'created',
  deliveryAttempt: 16,
  lastError: '库存服务超时，消费事务已回滚，下游依赖在重试窗口内持续不可用',
  status,
  createdAt: '2026-11-07T03:00:00Z',
  resolvedAt: null,
  resolutionReason: null,
}))
const taskRun = {
  id: '018d0000-0000-7000-8000-000000000001',
  name: '租户清理',
  type: 'TENANT',
  trigger: 'SCHEDULED',
  operatorId: null,
  targetTenantId: null,
  status: 'PARTIALLY_FAILED',
  startedAt: '2026-11-07T03:00:00Z',
  finishedAt: '2026-11-07T03:02:00Z',
  successCount: 12,
  failureCount: 3,
  failedTenants: [],
  errorSummary: null,
}
const tasks = [
  {
    name: '租户清理',
    type: 'TENANT',
    cron: '0 0 3 * * *',
    fixedDelay: null,
    zone: 'Asia/Shanghai',
    latestRun: taskRun,
  },
  {
    name: 'health-check',
    type: 'GLOBAL',
    cron: null,
    fixedDelay: 'PT1H',
    zone: null,
    latestRun: null,
  },
]
const announcements = [
  {
    id: 'n1',
    title: '系统维护通知',
    body: '本周六凌晨 2 点至 4 点进行数据库升级，期间服务可能短暂不可用。',
    subApp: null,
    route: null,
    expiresAt: '2026-11-15T00:00:00Z',
    publishedAt: '2026-11-08T09:00:00Z',
    revoked: false,
    allTenants: true,
    tenantIds: [],
  },
  {
    id: 'n2',
    title: '已撤回的旧公告',
    body: '这条公告已经撤回。',
    subApp: null,
    route: null,
    expiresAt: null,
    publishedAt: '2026-11-01T09:00:00Z',
    revoked: true,
    allTenants: false,
    tenantIds: ['t1', 't2'],
  },
]

// 菜单管理页编辑的布局：自定义分组、跨分组移动的页面与已下线的引用；分组名取接近真实的最长值。
const editedLayout = {
  nodes: [
    { page: 'tenants' },
    {
      group: 'ops',
      name: '运维监控与故障排查',
      children: [{ page: 'task-runs' }, { page: 'dead-events' }, { page: 'retired-report' }],
    },
    { page: 'announcements' },
    { group: 'access', name: '访问控制', children: [{ page: 'roles' }, { page: 'audit' }] },
  ],
}

function respond(
  path: string,
  route: Route,
  layout: unknown = null,
  overrides: Record<string, unknown> = {},
) {
  const table: Record<string, unknown> = {
    '/ai-platform/models': ok(aiModels),
    '/platform/plans': ok(plans),
    '/platform/plans/permission-tree': ok(catalogTree),
    '/platform/sub-apps': ok(subApps),
    '/platform/tenants': onePage(tenants),
    '/platform/tenants/t1': ok(detail),
    '/platform/tenants/t1/ai-usage': ok({
      month: '2026-11',
      businessZone: 'Asia/Shanghai',
      received: true,
      inputTokens: 9000,
      outputTokens: 1200,
      cachedInputTokens: 2000,
      totalTokens: 10200,
      estimatedTokens: 65536,
      turnCount: 3,
      toolCalls: 2,
      unknownUsageTurns: 1,
      days: [
        {
          usageDate: '2026-11-14',
          version: 2,
          inputTokens: 9000,
          outputTokens: 1200,
          cachedInputTokens: 2000,
          turnCount: 3,
          toolCalls: 2,
          unknownUsageTurns: 1,
          estimatedTokens: 65536,
          reportedAt: '2026-11-14T05:10:00Z',
        },
      ],
    }),
    '/platform/ops/services': ok(services),
    '/platform/ops/services/demo-service/dead-events': onePage(deadEvents),
    '/platform/ops/services/demo-service/tasks': ok(tasks),
    [`/platform/ops/services/demo-service/tasks/${encodeURIComponent('租户清理')}/runs`]: ok([
      taskRun,
    ]),
    '/iam/platform/access': ok({ roles: [], permissions, layout }),
    '/iam/platform/operators': ok(operators),
    '/iam/platform/roles': ok(roles),
    '/iam/platform/roles/permissions': ok(rolePermissions),
    '/iam/platform/roles/data-resources': ok(resources),
    '/iam/platform/audit/events': onePage(events),
    '/iam/platform/announcements': ok(announcements),
    '/iam/platform/identities/lookup': ok({
      identityId: 'i1',
      displayName: '李娜',
      mfaBound: true,
    }),
    '/iam/platform/navigation-layout': ok({ layout: editedLayout }),
    ...overrides,
  }
  return route.fulfill((table[path] ?? ok([])) as Parameters<Route['fulfill']>[0])
}

async function open(
  page: Page,
  url: string,
  layout: unknown = null,
  overrides: Record<string, unknown> = {},
) {
  await page.addInitScript(() =>
    localStorage.setItem(
      'forge.platform.session',
      JSON.stringify({
        accessToken: 'operator-access',
        refreshToken: 'operator-refresh',
        operatorName: '值班运营',
      }),
    ),
  )
  await page.route('**/platform/**', (route) =>
    respond(
      new URL(route.request().url()).pathname.replace(/^\/api(?=\/)/, ''),
      route,
      layout,
      overrides,
    ),
  )
  // ai-platform 是独立服务前缀，不能被 /platform/ 的通配规则匹配。
  await page.route('**/ai-platform/models', (route) =>
    respond('/ai-platform/models', route, layout, overrides),
  )
  await page.goto(url)
}

const pages = [
  ['tenants', '/tenants', () => '示例科技有限公司'],
  ['plans', '/plans', () => '专业版'],
  ['sub-apps', '/sub-apps', () => '示例子应用'],
  ['operators', '/operators', () => '外包运营人员'],
  ['roles', '/roles', () => '华东区域运营'],
  ['audit', '/audit', () => 'platform.tenant.create'],
  ['task-runs', '/task-runs', () => 'health-check'],
  ['dead-events', '/dead-events', () => 'order-created'],
  ['announcements', '/announcements', () => '这条公告已经撤回。'],
] as const

for (const [label, width, height] of viewports) {
  test.describe(label, () => {
    test.use({ viewport: { width, height } })

    for (const [name, url, anchor] of pages) {
      test(name, async ({ page }) => {
        // 公告夹具在 11 月 15 日过期，固定业务时间以免基线随执行日期变成“已到期”。
        if (name === 'announcements')
          await page.clock.setFixedTime(new Date('2026-11-14T00:00:00Z'))
        await open(page, url)
        await expect(page.getByText(anchor(), { exact: true }).first()).toBeVisible()
        if (name === 'announcements')
          await expect(page.getByRole('row').filter({ hasText: '系统维护通知' })).toContainText(
            '发布中',
          )
        await expect(page).toHaveScreenshot(`platform-${name}-${label}.png`)
      })
    }

    // 表格密度是硬约束：平台列表页的数据行固定 40px，只允许亚像素舍入。
    test('表格行高 40px', async ({ page }) => {
      for (const [url, anchor] of [
        ['/tenants', '示例科技有限公司'],
        ['/roles', '华东区域运营'],
        ['/task-runs', 'health-check'],
      ] as const) {
        await open(page, url)
        await expect(page.getByText(anchor, { exact: true }).first()).toBeVisible()
        await expectTableDensity(page)
      }
    })

    test('ai models list', async ({ page }) => {
      await open(page, '/ai-models')
      await expect(page.getByRole('heading', { name: 'AI 模型', exact: true })).toBeVisible()
      await expect(page.getByRole('cell', { name: 'DeepSeek Chat', exact: true })).toBeVisible()
      await expectTableDensity(page)
      await expect(page).toHaveScreenshot(`platform-ai-models-list-${label}.png`)
    })

    test('ai model create', async ({ page }) => {
      await open(page, '/ai-models')
      await expect(page.getByRole('cell', { name: 'DeepSeek Chat', exact: true })).toBeVisible()
      await page.getByTestId('ai-model-create').click()
      const drawer = page.getByRole('dialog', { name: '新增模型', exact: true })
      await expect(drawer.getByLabel('API Key', { exact: true })).toHaveAttribute(
        'type',
        'password',
      )
      await expect(drawer.getByLabel('API Key', { exact: true })).toHaveValue('')
      await expect(drawer.getByRole('button', { name: '保存', exact: true })).toBeInViewport()
      await page.mouse.move(0, 0)
      await expect(page).toHaveScreenshot(`platform-ai-models-create-${label}.png`)
    })

    test('ai model edit reference', async ({ page }) => {
      await open(page, '/ai-models')
      await page.getByTestId('ai-model-edit-reference-model').click({ scroll: 'none' })
      const drawer = page.getByRole('dialog', {
        name: `编辑模型：${aiModels[1]!.name}`,
        exact: true,
      })
      await expect(drawer.getByRole('alert')).toContainText(
        '当前密钥由部署环境注入，填写新密钥将改为平台加密保存，原引用不再使用。',
      )
      await expect(drawer.getByLabel('API Key', { exact: true })).toHaveValue('')
      const tableScroll = page.locator('.el-table__body-wrapper .el-scrollbar__wrap')
      expect(await tableScroll.evaluate((element) => element.scrollLeft)).toBe(0)
      await page.mouse.move(0, 0)
      await expect(page).toHaveScreenshot(`platform-ai-models-edit-reference-${label}.png`)
      await drawer.getByRole('button', { name: '保存', exact: true }).scrollIntoViewIfNeeded()
      await expect(drawer.getByRole('button', { name: '保存', exact: true })).toBeInViewport()
    })

    test('ai model disable confirmation', async ({ page }) => {
      await open(page, '/ai-models')
      const scroll = page.locator('.el-table__body-wrapper .el-scrollbar__wrap')
      await scroll.evaluate((element) => {
        element.scrollLeft = element.scrollWidth - element.clientWidth
      })
      await page.getByTestId('ai-model-status-deepseek-chat').click({ scroll: 'none' })
      const dialog = page.getByRole('dialog', { name: '禁用模型：DeepSeek Chat', exact: true })
      await expect(dialog).toContainText(
        '禁用后所有租户的后续模型调用都会失效，已经打开的输出流可能继续。',
      )
      await expect(dialog.getByRole('button', { name: '确认禁用', exact: true })).toBeInViewport()
      expect(
        await scroll.evaluate(
          (element) => element.scrollLeft === element.scrollWidth - element.clientWidth,
        ),
      ).toBe(true)
      await page.mouse.move(0, 0)
      await expect(page).toHaveScreenshot(`platform-ai-models-disable-${label}.png`)
    })

    test('ai models empty', async ({ page }) => {
      await open(page, '/ai-models', null, { '/ai-platform/models': ok([]) })
      await expect(page.getByText('还没有模型。新增后可让租户选择并调用。')).toBeVisible()
      await expect(page.getByTestId('ai-model-create')).toBeInViewport()
      await expect(page).toHaveScreenshot(`platform-ai-models-empty-${label}.png`)
    })

    test('ai models error', async ({ page }) => {
      await open(page, '/ai-models', null, {
        '/ai-platform/models': {
          status: 503,
          json: {
            code: 'upstream.unavailable',
            httpStatus: 503,
            userTip: '模型目录暂时不可用，请稍后重试',
            traceId: 'model-visual-trace-0001',
          },
        },
      })
      await expect(page.getByRole('alert')).toContainText('模型目录暂时不可用，请稍后重试')
      await expect(page.getByRole('alert')).toContainText('model-visual-trace-0001')
      await expect(page.getByTestId('ai-model-retry')).toBeInViewport()
      await expect(page.getByText('还没有模型。新增后可让租户选择并调用。')).toHaveCount(0)
      await expect(page).toHaveScreenshot(`platform-ai-models-error-${label}.png`)
    })

    test('plan token quota', async ({ page }) => {
      const errors: string[] = []
      page.on('pageerror', (error) => errors.push(error.message))
      await open(page, '/plans', null, {
        '/platform/plans/permission-tree': ok({ menus: [], others: [] }),
      })
      await expect(page.getByRole('columnheader', { name: '每月 Token 配额' })).toBeAttached()
      await page.getByTestId('plan-edit-pro').click()
      const input = page.getByTestId('plan-token-quota').getByRole('spinbutton')
      await input.scrollIntoViewIfNeeded()
      await expect(input).toHaveValue('5000000000')
      await expect(page).toHaveScreenshot(`platform-plan-token-quota-${label}.png`)
      await input.fill('2000000')
      await input.blur()
      const saved = page.waitForRequest(
        (request) => request.method() === 'PUT' && request.url().endsWith('/platform/plans/pro'),
      )
      await page.getByRole('button', { name: '保存', exact: true }).click()
      expect((await saved).postDataJSON()).toMatchObject({ tokenQuota: 2_000_000 })
      await expect(page.getByRole('dialog')).not.toBeVisible()
      expect(errors).toEqual([])
    })

    test('identity', async ({ page }) => {
      await open(page, '/identities')
      await page.locator('input[name="identifier"]').fill('lina@example.com')
      await page.getByTestId('identity-lookup').getByRole('button').click()
      await expect(page.getByTestId('identity-mfa-reset')).toBeVisible()
      await expect(page).toHaveScreenshot(`platform-identity-${label}.png`)
    })

    test('navigation', async ({ page }) => {
      // 运维页面归入自定义分组，公告管理上移；布局中没有的页面排在末尾
      await open(page, '/dead-events', {
        nodes: [
          { page: 'tenants' },
          { page: 'announcements' },
          {
            group: 'ops',
            name: '运维监控与故障排查',
            children: [{ page: 'task-runs' }, { page: 'dead-events' }],
          },
          { group: 'access', name: '访问控制', children: [{ page: 'roles' }, { page: 'audit' }] },
        ],
      })
      await expect(page.getByText('order-created', { exact: true }).first()).toBeVisible()
      await expect(page.getByTestId('menu-group-ops')).toHaveClass(/is-opened/)
      await expect(page.getByTestId('menu-group-access')).not.toHaveClass(/is-opened/)
      await expectExpandedMenusSettled(page)
      await expect(page).toHaveScreenshot(`platform-navigation-${label}.png`)
    })

    test('navigation default layout', async ({ page }) => {
      // 迁移写入的平台端默认布局（导航布局规格第 9 节），平台没有自己的布局时由 /platform/access 返回
      await open(page, '/tenants', {
        nodes: [
          {
            group: 'tenant-operations',
            name: '租户运营',
            children: [
              { page: 'tenants' },
              { page: 'plans' },
              { page: 'sub-apps' },
              { page: 'announcements' },
            ],
          },
          {
            group: 'access-control',
            name: '访问控制',
            children: [{ page: 'operators' }, { page: 'identities' }, { page: 'roles' }],
          },
          {
            group: 'operations',
            name: '运维',
            children: [{ page: 'audit' }, { page: 'task-runs' }, { page: 'dead-events' }],
          },
          { page: 'menu-layout' },
        ],
      })
      await expect(page.getByText('示例科技有限公司', { exact: true }).first()).toBeVisible()
      await expect(page.getByTestId('menu-group-operations')).toBeVisible()
      await expect(page.getByTestId('menu-group-tenant-operations')).toHaveClass(/is-opened/)
      await expect(page.getByTestId('menu-group-access-control')).not.toHaveClass(/is-opened/)
      await expect(page.getByTestId('menu-group-operations')).not.toHaveClass(/is-opened/)
      await expectExpandedMenusSettled(page)
      await expect(page).toHaveScreenshot(`platform-navigation-default-${label}.png`)
    })

    test('menu layout', async ({ page }) => {
      await open(page, '/menu-layout')
      await expect(page.getByTestId('navigation-node-page:menu-layout')).toBeVisible()
      await expect(page).toHaveScreenshot(`platform-menu-layout-${label}.png`)
    })

    test('account', async ({ page }) => {
      await open(page, '/account/security')
      await expect(page.getByTestId('password-form')).toBeVisible()
      await expect(page).toHaveScreenshot(`platform-account-${label}.png`)
    })
  })
}

test.describe('drawers', () => {
  test.use({ viewport: { width: 1440, height: 900 } })

  test('tenant detail', async ({ page }) => {
    await open(page, '/tenants')
    await page.getByRole('button', { name: '详情', exact: true }).first().click()
    await expect(page.getByRole('button', { name: '更换套餐', exact: true })).toBeVisible()
    await expect(page).toHaveScreenshot('platform-tenant-detail.png')
  })

  test('plan edit', async ({ page }) => {
    await open(page, '/plans')
    await page.getByTestId('plan-edit-pro').click()
    await expect(page.getByTestId('page-demo.overview')).toBeVisible()
    await expect(page).toHaveScreenshot('platform-plan-edit.png')
  })

  test('plan edit without sub-app', async ({ page }) => {
    await open(page, '/plans')
    await page.getByTestId('plan-edit-basic').click()
    await expect(page.getByTestId('perm-order:read')).toBeVisible()
    await expect(page).toHaveScreenshot('platform-plan-edit-no-sub-app.png')
  })

  test('role edit', async ({ page }) => {
    await open(page, '/roles')
    await page.getByTestId('platform-role-edit-east-operations').click()
    await expect(page.getByTestId('platform-permission-platform:tenant:read')).toBeVisible()
    await expect(page).toHaveScreenshot('platform-role-edit.png')
  })

  test('task run history', async ({ page }) => {
    await open(page, '/task-runs')
    await page
      .getByRole('row')
      .filter({ hasText: '租户清理' })
      .getByRole('button', { name: '运行历史' })
      .click()
    await expect(page.getByTestId('task-run-retention')).toBeVisible()
    await expect(page).toHaveScreenshot('platform-task-run-history.png')
  })

  test('menu layout reset', async ({ page }) => {
    await open(page, '/menu-layout')
    await page.getByTestId('navigation-reset').click()
    await expect(page.getByTestId('menu-layout-reset-confirm')).toBeVisible()
    await expect(page).toHaveScreenshot('platform-menu-layout-reset.png')
  })

  test('menu layout read failed', async ({ page }) => {
    await open(page, '/menu-layout', null, {
      '/iam/platform/navigation-layout': {
        status: 500,
        json: {
          code: 'system.error',
          httpStatus: 500,
          userTip: '服务暂时不可用，请稍后重试',
          data: null,
          traceId: 'visual-trace-0001',
        },
      },
    })
    await expect(page.getByTestId('menu-layout-retry')).toBeVisible()
    await expect(page).toHaveScreenshot('platform-menu-layout-error.png')
  })

  test('sub-app edit', async ({ page }) => {
    await open(page, '/sub-apps')
    await page.getByTestId('sub-app-edit-demo').click()
    await expect(page.getByTestId('sub-app-env-0')).toBeVisible()
    await expect(page).toHaveScreenshot('platform-sub-app-edit.png')
  })
})

for (const width of [1440, 1024]) {
  test(`tenant AI usage ${width}`, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 })
    const errors: string[] = []
    page.on('pageerror', (error) => errors.push(error.message))
    await open(page, '/tenants')
    await page.getByRole('button', { name: '详情', exact: true }).first().click()
    await expect(page.locator('.el-drawer')).toHaveCSS('transform', 'none')
    // 查询入口已在视口内，禁止自动滚动把抽屉上半部卷走。
    await page.getByTestId('ai-usage-query').click({ scroll: 'none' })
    await expect(page.getByText('1 个回合的用量不完整', { exact: false })).toBeVisible()
    await expect(page.getByLabel('AI 用量月份')).toHaveValue('2026-11')
    expect(await page.locator('.el-drawer__body').evaluate((element) => element.scrollTop)).toBe(0)
    await expect(page).toHaveScreenshot(`platform-tenant-ai-usage-${width}.png`)
    expect(errors).toEqual([])
  })
}

for (const width of [1440, 1024]) {
  for (const state of ['empty', 'error'] as const) {
    test(`tenant AI usage ${state} ${width}`, async ({ page }) => {
      await page.setViewportSize({ width, height: 900 })
      const response =
        state === 'empty'
          ? ok({
              month: '2026-11',
              businessZone: 'Asia/Shanghai',
              received: false,
              inputTokens: 0,
              outputTokens: 0,
              cachedInputTokens: 0,
              totalTokens: 0,
              estimatedTokens: 0,
              turnCount: 0,
              toolCalls: 0,
              unknownUsageTurns: 0,
              days: [],
            })
          : {
              status: 503,
              json: { code: 'upstream.unavailable', httpStatus: 503, userTip: '暂时不可用' },
            }
      await open(page, '/tenants', null, { '/platform/tenants/t1/ai-usage': response })
      await page.getByRole('button', { name: '详情', exact: true }).first().click()
      await expect(page.locator('.el-drawer')).toHaveCSS('transform', 'none')
      await page.getByTestId('ai-usage-query').click({ scroll: 'none' })
      await expect(
        page.getByText(state === 'empty' ? '尚未收到该月用量' : '用量查询失败，请重试', {
          exact: true,
        }),
      ).toBeVisible()
      expect(await page.locator('.el-drawer__body').evaluate((element) => element.scrollTop)).toBe(
        0,
      )
      await expect(page).toHaveScreenshot(`platform-tenant-ai-usage-${state}-${width}.png`)
    })
  }
}

for (const [label, width, height] of viewports) {
  test.describe(`save-result ${label}`, () => {
    test.use({ viewport: { width, height } })
    for (const [kind, url, base, editId, nameId, data] of [
      ['plan', '/plans', '/platform/plans', 'plan-edit-pro', 'plan-name', plans],
      ['sub-app', '/sub-apps', '/platform/sub-apps', 'sub-app-edit-demo', 'sub-app-name', subApps],
      [
        'operator',
        '/operators',
        '/iam/platform/operators',
        'operator-edit-zhangwei',
        'operator-display-name',
        operators,
      ],
      [
        'role',
        '/roles',
        '/iam/platform/roles',
        'platform-role-edit-east-operations',
        'platform-role-name',
        roles,
      ],
    ] as const) {
      test(`${kind} failure then saved with read-only retry`, async ({ page }) => {
        const errors: string[] = []
        page.on('pageerror', (error) => errors.push(error.message))
        page.on('console', (message) => {
          if (
            ['error', 'warning'].includes(message.type()) &&
            !message.text().includes('503 (Service Unavailable)')
          )
            errors.push(message.text())
        })
        await open(page, url)
        await expect(page).toHaveURL(`http://127.0.0.1:5183${url}`)
        await expect(page).toHaveTitle('SaaS Forge 平台控制台')
        await expect(page.locator('vite-error-overlay')).toHaveCount(0)
        await page.getByTestId(editId).click()
        const dialog = page.getByRole('dialog')
        const field = page.locator(`#${nameId}`)
        await field.fill('已修改的业务名称')
        await field.focus()
        await page.keyboard.press('Tab')
        expect(await field.evaluate((el) => document.activeElement !== el)).toBe(true)
        let writes = 0
        let reads = 0
        let release!: () => void
        const pending = new Promise<void>((resolve) => {
          release = resolve
        })
        await page.route(`**${base}/**`, async (route) => {
          if (route.request().method() !== 'PUT') return route.fallback()
          writes++
          if (writes === 1)
            return route.fulfill({
              status: 503,
              json: {
                code: 'system.error',
                httpStatus: 503,
                userTip: '保存服务暂不可用',
                traceId: 'write-failed',
              },
            })
          await pending
          return route.fulfill(ok(null))
        })
        const save = dialog.getByRole('button', { name: '保存', exact: true })
        await save.click()
        await expect(
          dialog.getByRole('alert').filter({ hasText: '保存服务暂不可用' }),
        ).toBeVisible()
        await expect(field).toHaveValue('已修改的业务名称')
        await page.route(`**${base}`, async (route) => {
          reads++
          return reads === 1
            ? route.fulfill({
                status: 503,
                json: {
                  code: 'system.error',
                  httpStatus: 503,
                  userTip: '列表读取暂不可用，请重试',
                  traceId: 'list-read-failed',
                },
              })
            : route.fulfill(ok(data))
        })
        await save.click()
        await expect(save).toHaveClass(/is-loading/)
        await save.click({ force: true })
        if (kind !== 'operator') await field.press('Enter')
        await dialog.locator('form').dispatchEvent('submit')
        expect(writes).toBe(2)
        release()
        await expect(dialog).not.toBeVisible()
        await expect(page.getByRole('alert')).toContainText('保存已成功，列表刷新失败')
        await expect(page.getByRole('alert')).toContainText('list-read-failed')
        await expect(page.getByRole('heading').first()).toHaveCSS('font-size', '20px')
        await expectTableDensity(page)
        await page.mouse.move(0, 0)
        await expect(page).toHaveScreenshot(`save-result-${kind}-${label}.png`)
        await page.getByTestId('list-refresh-retry').click()
        await expect(page.getByTestId('list-refresh-retry')).toHaveCount(0)
        expect(reads).toBe(2)
        expect(writes).toBe(2)
        expect(errors).toEqual([])
      })
    }
    test('operator partial save retries roles only', async ({ page }) => {
      await open(page, '/operators')
      await page.getByTestId('operator-edit-zhangwei').click()
      const dialog = page.getByRole('dialog')
      await dialog.locator('.el-checkbox').filter({ hasText: '华东区域运营' }).click()
      const writes: string[] = []
      await page.route('**/iam/platform/operators/o1**', (route) => {
        if (route.request().method() !== 'PUT') return route.fallback()
        const path = new URL(route.request().url()).pathname
        writes.push(path)
        return path.endsWith('/roles') && writes.length === 2
          ? route.fulfill({
              status: 503,
              json: {
                code: 'system.error',
                httpStatus: 503,
                userTip: '角色服务暂不可用',
                traceId: 'roles-failed',
              },
            })
          : route.fulfill(ok(null))
      })
      await dialog.getByRole('button', { name: '保存', exact: true }).click()
      await expect(dialog.getByRole('alert')).toContainText('资料已保存，角色分配失败')
      await expect(dialog.getByRole('checkbox', { name: '华东区域运营' })).not.toBeChecked()
      await expect(page.locator('#operator-display-name')).toBeDisabled()
      await page.mouse.move(0, 0)
      await expect(page).toHaveScreenshot(`save-result-operator-partial-${label}.png`)
      await dialog.getByRole('button', { name: '重试分配角色' }).click()
      await expect(dialog).not.toBeVisible()
      expect(writes.filter((path) => path.endsWith('/o1'))).toHaveLength(1)
      expect(writes.filter((path) => path.endsWith('/roles'))).toHaveLength(2)
    })
  })
}
