<script setup lang="ts">
import { computed, inject } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRoute } from 'vue-router'
// Element Plus 内置文案默认是英文，与第一期只支持简体中文保持一致；按需引入时语言包经 ConfigProvider 下发。
import zhCn from 'element-plus/es/locale/lang/zh-cn'
import { AppLayout, ErrorAlert, applyTheme } from '@crane199709/ui'
import { shellAppKey } from './shell'
import UserMenu from './UserMenu.vue'

const config = inject(shellAppKey)
if (!config) throw new Error('Shell must provide shellAppKey')

config.setup?.()
const { t } = useI18n()
const route = useRoute()
const menu = config.createMenu(t)
const layoutClass = computed(() => config.layoutClass?.(route) ?? {})

applyTheme()
</script>

<template>
  <el-config-provider :locale="zhCn">
    <router-view v-if="route.meta.standalone" />
    <AppLayout
      v-else
      :class="layoutClass"
      :title="t('app.product')"
      :menu="menu"
      :active-path="route.path"
    >
      <template #actions>
        <component :is="Action" v-for="(Action, index) in config.actions ?? []" :key="index" />
        <UserMenu />
      </template>
      <ErrorAlert
        v-if="config.accessFailed?.value"
        :tip="{ message: t('access.failed') }"
        class="access-failed"
      />
      <router-view />
    </AppLayout>
  </el-config-provider>
</template>

<style scoped>
.access-failed {
  margin-bottom: var(--forge-space-3);
}

/* 铃铛加入顶栏后，窄屏仍须完整显示切换租户和个人菜单。 */
@media (max-width: 640px) {
  .security-layout :deep(.shell-aside),
  .workbench-layout :deep(.shell-aside) {
    width: 120px !important;
  }
  .security-layout :deep(.el-menu-item),
  .workbench-layout :deep(.el-menu-item) {
    padding: 0 var(--forge-space-3);
  }
  /* AppLayout 用内联样式设置内容区内边距 */
  .security-layout :deep(.shell-main),
  .workbench-layout :deep(.shell-main) {
    padding: var(--forge-space-3) !important;
  }

  :deep(.shell-header) {
    height: auto;
    min-height: 56px;
    flex-wrap: wrap;
    gap: var(--forge-space-3);
    padding: var(--forge-space-3) var(--forge-space-4);
  }
  :deep(.brand) {
    white-space: nowrap;
  }
  :deep(.shell-actions) {
    flex-wrap: wrap;
    gap: var(--forge-space-2) !important;
    max-width: 100%;
  }
}
</style>

<style>
/*
 * 表格密度由 Shell 统一设置，页面与 Sub-App 不再逐表调整：40px 行高 = 单元格上下内边距
 * --forge-space-2（8px × 2）+ 正文行高 23px + 1px 分隔线；正文字号保持 14px。
 * 展开行（el-table__expanded-cell）自带大内边距，不参与密度覆盖。
 */
.el-table {
  --forge-table-row-height: 40px;
  font-size: var(--forge-font-size-sm);
}
.el-table .el-table__cell:not(.el-table__expanded-cell) {
  height: var(--forge-table-row-height);
  padding: var(--forge-space-2) 0;
}
</style>
