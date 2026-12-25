<script setup lang="ts">
import { onMounted } from 'vue'
import { useI18n } from 'vue-i18n'
import { createShellErrorTip, shellRefreshError } from '../../error-tip'
import { usePlatformClient } from '../../shell'
import { ErrorAlert, PageHeader, overlaySize, useCrudPanel } from '@crane199709/ui'
import { createSubAppApi, type SubApp, type SubAppApi } from './sub-app-api'

const props = defineProps<{ api?: SubAppApi }>()
const api = props.api ?? createSubAppApi(usePlatformClient())
// 注册表变化时通知 Shell，套餐面板据此提供可选的 Sub-App 编码
const emit = defineEmits<{ loaded: [apps: SubApp[]] }>()
const { t } = useI18n()

interface Pair {
  key: string
  value: string
}

const emptyDraft = () => ({
  code: '',
  name: '',
  version: '',
  entries: [{ key: 'local', value: '' }] as Pair[],
  requirements: [] as Pair[],
})

const pairs = (record: Record<string, string>): Pair[] =>
  Object.entries(record).map(([key, value]) => ({ key, value }))
const record = (rows: Pair[]) =>
  Object.fromEntries(
    rows
      .map((row) => [row.key.trim(), row.value.trim()])
      .filter(([key, value]) => key !== '' || value !== ''),
  )
const describe = (values: Record<string, string>, separator: string) =>
  Object.entries(values)
    .map(([key, value]) => `${key}${separator}${value}`)
    .join('；')

// 新建与编辑共用一个抽屉：editing 为 null 时新建；编码只在新建时填写。键值对以行编辑，提交时转为对象。
const {
  data: apps,
  busy,
  loadError,
  refreshError,
  submitError,
  open: dialogOpen,
  editing,
  draft,
  load,
  openEditor: open,
  submit: save,
  retryRefresh: refreshList,
  runAction,
} = useCrudPanel<SubApp, ReturnType<typeof emptyDraft>>({
  initialData: () => [],
  mapError: createShellErrorTip(t),
  formatRefreshError: shellRefreshError(t),
  load: () => api.list(),
  onLoaded: (list) => emit('loaded', list),
  createDraft: emptyDraft,
  toDraft: (app) => ({
    code: app.code,
    name: app.name,
    version: app.version,
    entries: pairs(app.remoteEntries),
    requirements: pairs(app.sharedRequirements),
  }),
  save: async ({ editing: app, draft: value }) => {
    const content = {
      name: value.name.trim(),
      version: value.version.trim(),
      remoteEntries: record(value.entries),
      sharedRequirements: record(value.requirements),
    }
    if (app) await api.update(app.id, content)
    else await api.create({ code: value.code.trim(), ...content })
  },
})

const remove = (app: SubApp) => runAction(() => api.remove(app.id))

onMounted(() => void load())
</script>

<template>
  <section :aria-label="t('subApp.title')">
    <PageHeader :title="t('subApp.title')">
      <template #actions>
        <el-button
          type="primary"
          :loading="busy"
          data-testid="sub-app-create"
          @click="open(null)"
          >{{ t('subApp.create') }}</el-button
        >
      </template>
    </PageHeader>
    <ErrorAlert v-if="loadError && !dialogOpen" class="page-error" :tip="loadError" />

    <div v-if="refreshError" class="page-error">
      <ErrorAlert :tip="refreshError" />
      <el-button :loading="busy" data-testid="list-refresh-retry" @click="refreshList">{{
        t('result.retryList')
      }}</el-button>
    </div>

    <el-table :data="apps" row-key="code" :empty-text="t('subApp.empty')">
      <el-table-column
        prop="name"
        :label="t('subApp.name')"
        min-width="140"
        show-overflow-tooltip
      />
      <el-table-column
        prop="code"
        :label="t('subApp.code')"
        min-width="120"
        show-overflow-tooltip
      />
      <el-table-column prop="version" :label="t('subApp.version')" width="90" />
      <el-table-column :label="t('subApp.entries')" min-width="240" show-overflow-tooltip>
        <template #default="{ row }">{{ describe(row.remoteEntries, '：') }}</template>
      </el-table-column>
      <el-table-column :label="t('subApp.requirements')" min-width="180" show-overflow-tooltip>
        <template #default="{ row }">{{ describe(row.sharedRequirements, ' ≥ ') }}</template>
      </el-table-column>
      <el-table-column :label="t('subApp.actions')" width="112" fixed="right">
        <template #default="{ row }">
          <el-button
            link
            type="primary"
            :disabled="busy"
            :data-testid="`sub-app-edit-${row.code}`"
            @click="open(row as SubApp)"
            >{{ t('subApp.edit') }}</el-button
          >
          <el-button
            link
            type="danger"
            :disabled="busy"
            :data-testid="`sub-app-delete-${row.code}`"
            @click="remove(row as SubApp)"
            >{{ t('subApp.delete') }}</el-button
          >
        </template>
      </el-table-column>
    </el-table>

    <el-drawer
      v-model="dialogOpen"
      :close-on-click-modal="!busy"
      :close-on-press-escape="!busy"
      :show-close="!busy"
      :size="overlaySize.drawerLg"
      :title="editing ? t('subApp.editTitle', { name: editing.name }) : t('subApp.create')"
    >
      <ErrorAlert v-if="submitError" :tip="submitError" />
      <el-form label-position="top" @submit.prevent="save()">
        <el-form-item :label="t('subApp.code')" for="sub-app-code">
          <el-input
            id="sub-app-code"
            v-model="draft.code"
            :disabled="editing !== null"
            :placeholder="t('subApp.codeHint')"
            maxlength="64"
            required
          />
        </el-form-item>
        <el-form-item :label="t('subApp.name')" for="sub-app-name">
          <el-input id="sub-app-name" v-model="draft.name" maxlength="120" required />
        </el-form-item>
        <el-form-item :label="t('subApp.version')" for="sub-app-version">
          <el-input id="sub-app-version" v-model="draft.version" maxlength="64" required />
        </el-form-item>
        <el-form-item :label="t('subApp.entries')">
          <div class="rows">
            <div v-for="(entry, index) in draft.entries" :key="index" class="pair">
              <el-input
                v-model="entry.key"
                :aria-label="t('subApp.environment')"
                :placeholder="t('subApp.environment')"
                class="key"
                :data-testid="`sub-app-env-${index}`"
              />
              <el-input
                v-model="entry.value"
                :aria-label="t('subApp.remoteEntry')"
                :placeholder="t('subApp.remoteEntry')"
                :data-testid="`sub-app-entry-${index}`"
              />
              <el-button link type="danger" @click="draft.entries.splice(index, 1)">{{
                t('subApp.removeRow')
              }}</el-button>
            </div>
            <el-button link type="primary" @click="draft.entries.push({ key: '', value: '' })">{{
              t('subApp.addEntry')
            }}</el-button>
          </div>
        </el-form-item>
        <el-form-item :label="t('subApp.requirements')">
          <div class="rows">
            <div v-for="(requirement, index) in draft.requirements" :key="index" class="pair">
              <el-input
                v-model="requirement.key"
                :aria-label="t('subApp.dependency')"
                :placeholder="t('subApp.dependency')"
                class="key"
                :data-testid="`sub-app-dep-${index}`"
              />
              <el-input
                v-model="requirement.value"
                :aria-label="t('subApp.minVersion')"
                placeholder="3.5.0"
                :data-testid="`sub-app-min-${index}`"
              />
              <el-button link type="danger" @click="draft.requirements.splice(index, 1)">{{
                t('subApp.removeRow')
              }}</el-button>
            </div>
            <el-button
              link
              type="primary"
              @click="draft.requirements.push({ key: '', value: '' })"
              >{{ t('subApp.addRequirement') }}</el-button
            >
          </div>
        </el-form-item>
        <el-button native-type="submit" type="primary" :loading="busy">{{
          t('subApp.save')
        }}</el-button>
      </el-form>
    </el-drawer>
  </section>
</template>

<style scoped>
.page-error {
  margin-bottom: var(--forge-space-3);
}
.hint {
  margin: var(--forge-space-1) 0 0;
  color: var(--el-text-color-secondary);
}
.rows {
  display: flex;
  flex-direction: column;
  gap: var(--forge-space-2);
  width: 100%;
}
.pair {
  display: flex;
  gap: var(--forge-space-2);
}
.pair .key {
  flex: 0 0 160px;
}
</style>
