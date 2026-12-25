<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import RestoreView from '../resource/RestoreView.vue'
import { ErrorAlert, overlaySize, useCrudPanel } from '@crane199709/ui'
import { createShellErrorTip } from '../../error-tip'
import { departmentTree, type Department, type OrganizationApi } from './org-api'

const props = defineProps<{ api: OrganizationApi; departments: Department[] }>()
const emit = defineEmits<{ changed: [] }>()
const { t } = useI18n()
const tree = computed(() => departmentTree(props.departments))
// 在某部门下新建时记录上级；新建根部门为 null。
const createParent = ref<Department | null>(null)

// 空字符串代表移为根部门：el-select 的 clearable 值不便与「未选择」区分。
const {
  submitting: busy,
  loadError,
  submitError,
  open: dialogOpen,
  editing,
  draft,
  openEditor,
  closeEditor,
  submit,
  runAction,
} = useCrudPanel<Department, { name: string; parent: string }>({
  mapError: createShellErrorTip(t),
  onMutated: () => emit('changed'),
  createDraft: () => ({ name: '', parent: '' }),
  toDraft: (target) => ({ name: target.name, parent: target.parentId ?? '' }),
  save: async ({ editing: target, draft: current }) => {
    const value = current.name.trim()
    if (!target) {
      await props.api.createDepartment(value, createParent.value?.id ?? null)
      return
    }
    if (value !== target.name) await props.api.renameDepartment(target.id, value)
    if (current.parent !== (target.parentId ?? ''))
      await props.api.moveDepartment(target.id, current.parent || null)
  },
})

const dialogTitle = computed(() => {
  if (editing.value) return t('org.department.edit')
  return createParent.value
    ? t('org.department.createUnder', { name: createParent.value.name })
    : t('org.department.createRoot')
})

// 不能移到自身或下级之下，候选中直接排除，服务端仍会校验。
const parentOptions = computed(() => {
  const own = editing.value?.path
  return props.departments.filter(
    (item) => !own || (item.path !== own && !item.path.startsWith(`${own}.`)),
  )
})

function openCreate(under: Department | null) {
  createParent.value = under
  void openEditor(null)
}

function openEdit(target: Department) {
  createParent.value = null
  void openEditor(target)
}

function save() {
  if (!draft.value.name.trim()) return
  void submit()
}
</script>

<template>
  <RestoreView
    :load-deleted="() => api.departments(true)"
    :restore="api.restoreDepartment"
    :disabled="busy"
    @restored="emit('changed')"
  >
    <template #actions>
      <el-button type="primary" data-testid="dept-create-root" @click="openCreate(null)">
        {{ t('org.department.createRoot') }}
      </el-button>
    </template>
    <ErrorAlert v-if="loadError && !dialogOpen" class="page-error" :tip="loadError" />
    <el-table :data="tree" row-key="id" default-expand-all :empty-text="t('org.department.empty')">
      <el-table-column :label="t('org.department.name')" min-width="280">
        <template #default="{ row }">
          <span :data-testid="`dept-node-${row.id}`">{{ row.name }}</span>
        </template>
      </el-table-column>
      <el-table-column :label="t('common.actions')" width="200" fixed="right">
        <template #default="{ row }">
          <el-button
            link
            type="primary"
            :data-testid="`dept-create-child-${row.id}`"
            @click="openCreate(row as Department)"
            >{{ t('org.department.createChild') }}</el-button
          >
          <el-button
            link
            type="primary"
            :data-testid="`dept-edit-${row.id}`"
            @click="openEdit(row as Department)"
            >{{ t('org.department.edit') }}</el-button
          >
          <el-button
            link
            type="danger"
            :disabled="busy"
            :data-testid="`dept-delete-${row.id}`"
            @click="runAction(() => api.deleteDepartment(row.id))"
            >{{ t('org.department.delete') }}</el-button
          >
        </template>
      </el-table-column>
    </el-table>
    <el-dialog
      v-model="dialogOpen"
      :width="overlaySize.dialogSm"
      :title="dialogTitle"
      :close-on-click-modal="!busy"
      :close-on-press-escape="!busy"
      :show-close="!busy"
      @close="closeEditor()"
    >
      <ErrorAlert v-if="submitError" class="page-error" :tip="submitError" />
      <el-form label-position="top" @submit.prevent="save">
        <el-form-item :label="t('org.department.name')">
          <el-input v-model="draft.name" maxlength="120" data-testid="dept-name" />
        </el-form-item>
        <el-form-item v-if="editing !== null" :label="t('org.department.parent')">
          <el-select v-model="draft.parent" data-testid="dept-parent">
            <el-option :label="t('org.department.rootOption')" value="" />
            <el-option
              v-for="item in parentOptions"
              :key="item.id"
              :label="item.name"
              :value="item.id"
            />
          </el-select>
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="closeEditor()">{{ t('org.department.cancel') }}</el-button>
        <el-button
          type="primary"
          :disabled="busy || !draft.name.trim()"
          data-testid="dept-save"
          @click="save"
          >{{ t('org.department.save') }}</el-button
        >
      </template>
    </el-dialog>
  </RestoreView>
</template>

<style scoped>
.page-error {
  margin-bottom: var(--forge-space-3);
}
</style>
