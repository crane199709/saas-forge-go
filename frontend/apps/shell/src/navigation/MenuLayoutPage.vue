<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { ElMessage } from 'element-plus'
import { useAccessControl, type MenuNode, type NavigationLayout } from '@crane199709/sdk'
import {
  ErrorAlert,
  NavigationLayoutEditor,
  PageHeader,
  overlaySize,
  useAsyncAction,
  useLatestRequest,
  type NavigationEntry,
} from '@crane199709/ui'
import { createShellErrorTip } from '../error-tip'
import { consolePageCatalog } from '../platform/console-pages'
import { useConsoleAccess, usePlatformClient, useShellRealm, useTenantShellClient } from '../shell'
import { createNavigationApi } from './navigation-api'
import { defaultNavigation, shellPages } from './shell-pages'

const realm = useShellRealm()
const isPlatform = realm === 'platform'

const { t } = useI18n()
const mapError = createShellErrorTip(t)
const api = createNavigationApi(isPlatform ? usePlatformClient() : useTenantShellClient(), realm)
const consoleAccess = isPlatform ? useConsoleAccess() : null
const tenantAccess = isPlatform ? null : useAccessControl()

const layout = ref<NavigationLayout | null>(null)
const menus = ref<MenuNode[]>([])
const loadReq = useLatestRequest<void>({ mapError })
const saveAction = useAsyncAction({ mapError })
const loaded = ref(false)
const loadError = loadReq.error
const busy = saveAction.busy
const confirmReset = ref(false)

const catalogEntries = (nodes: MenuNode[]): NavigationEntry[] =>
  nodes.map((node) =>
    node.children?.length
      ? { menu: node.code, title: node.name, children: catalogEntries(node.children) }
      : { menu: node.code, title: node.name },
  )

// 目录列出全部管理页，不按操作者本人权限裁剪；平台端没有清单菜单。
const catalog = computed<NavigationEntry[]>(() =>
  isPlatform
    ? consolePageCatalog.map((page) => ({
        page: page.path.slice(1),
        title: t(page.title),
        icon: page.icon,
        path: page.path,
      }))
    : defaultNavigation(shellPages(t), catalogEntries(menus.value)),
)

async function load() {
  await loadReq.run(async () => {
    const value = await api.read()
    layout.value = value.layout
    menus.value = value.menus ?? []
    loaded.value = true
  })
}

// 成功后重新读取权限，操作者自己的导航立即按新布局显示；其他用户在下次读取权限时生效。
async function run(action: () => Promise<void>) {
  const result = await saveAction.run(action)
  if (!result.ok) {
    if (!result.skipped && result.error) ElMessage.error(result.error.message)
    return
  }
  if (isPlatform) {
    // 权限读取失败由 Shell 提示，不影响已保存的结果。
    void consoleAccess!.reload()
  } else {
    // 权限读取失败不影响已保存的结果，导航在下次读取权限时更新。
    void tenantAccess!.load().catch(() => undefined)
  }
}

function save(value: NavigationLayout) {
  void run(async () => {
    layout.value = await api.replace(value)
  })
}

function reset() {
  confirmReset.value = false
  void run(async () => {
    await api.reset()
    layout.value = null
  })
}

onMounted(() => void load())
</script>

<template>
  <section class="menu-layout">
    <PageHeader :title="t('menuLayout.title')" />
    <template v-if="loadError">
      <ErrorAlert class="page-error" :tip="loadError" />
      <el-button data-testid="menu-layout-retry" @click="load">{{
        t('menuLayout.retry')
      }}</el-button>
    </template>
    <NavigationLayoutEditor
      v-else-if="loaded"
      :catalog="catalog"
      :layout="layout"
      :busy="busy"
      @save="save"
      @reset="confirmReset = true"
    />
    <el-dialog
      v-model="confirmReset"
      :width="overlaySize.dialogSm"
      :title="t('menuLayout.resetTitle')"
    >
      <p class="reset-impact">{{ t('menuLayout.resetImpact') }}</p>
      <template #footer>
        <el-button @click="confirmReset = false">{{ t('menuLayout.cancel') }}</el-button>
        <el-button type="primary" data-testid="menu-layout-reset-confirm" @click="reset">
          {{ t('menuLayout.resetConfirm') }}
        </el-button>
      </template>
    </el-dialog>
  </section>
</template>

<style scoped>
.menu-layout {
  max-width: 720px;
}
.page-error {
  margin-bottom: var(--forge-space-3);
}
.reset-impact {
  margin: 0;
  color: var(--el-text-color-regular);
}
</style>
