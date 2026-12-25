<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { ErrorAlert, PageToolbar, overlaySize, useCrudPanel } from '@crane199709/ui'
import { createShellErrorTip } from '../../error-tip'
import type { AttributeType, ExtendedAttribute, OrganizationApi } from './org-api'

const props = defineProps<{ api: OrganizationApi; attributes: ExtendedAttribute[] }>()
const emit = defineEmits<{ changed: [] }>()
const { t } = useI18n()
const types: AttributeType[] = ['string', 'number', 'boolean']

// 新建与编辑共用一个对话框：编码和类型创建后不可修改。
const {
  submitting: busy,
  loadError,
  submitError,
  open: dialogOpen,
  editing,
  draft: form,
  openEditor: open,
  submit,
  runAction,
} = useCrudPanel<
  ExtendedAttribute,
  { code: string; name: string; type: AttributeType; required: boolean }
>({
  mapError: createShellErrorTip(t),
  onMutated: () => emit('changed'),
  createDraft: () => ({ code: '', name: '', type: 'string', required: false }),
  toDraft: (attribute) => ({
    code: attribute.code,
    name: attribute.name,
    type: attribute.type,
    required: attribute.required,
  }),
  save: ({ editing: target, draft: current }) => {
    const name = current.name.trim()
    return target
      ? props.api.updateAttribute(target.id, name, current.required)
      : props.api.createAttribute({ ...current, name })
  },
})

function save() {
  if (!form.value.code || !form.value.name.trim()) return
  void submit()
}
</script>

<template>
  <div>
    <PageToolbar>
      <template #actions>
        <el-button type="primary" data-testid="attribute-create" @click="open(null)">
          {{ t('org.attribute.create') }}
        </el-button>
      </template>
    </PageToolbar>
    <ErrorAlert v-if="loadError && !dialogOpen" class="page-error" :tip="loadError" />
    <el-table :data="attributes" row-key="id" :empty-text="t('org.attribute.empty')">
      <el-table-column :label="t('org.attribute.code')" min-width="200">
        <template #default="{ row }">
          <code :data-testid="`attribute-${row.code}`">{{ row.code }}</code>
        </template>
      </el-table-column>
      <el-table-column prop="name" :label="t('org.attribute.name')" min-width="200" />
      <el-table-column :label="t('org.attribute.type')" width="120">
        <template #default="{ row }">{{ t(`org.attribute.types.${row.type}`) }}</template>
      </el-table-column>
      <el-table-column :label="t('org.attribute.required')" width="88">
        <template #default="{ row }">
          <el-tag v-if="row.required" size="small" type="warning">
            {{ t('org.attribute.required') }}
          </el-tag>
          <template v-else>—</template>
        </template>
      </el-table-column>
      <el-table-column :label="t('common.actions')" width="112" fixed="right">
        <template #default="{ row }">
          <el-button
            link
            type="primary"
            :data-testid="`attribute-edit-${row.code}`"
            @click="open(row as ExtendedAttribute)"
            >{{ t('org.attribute.edit') }}</el-button
          >
          <el-button
            link
            type="danger"
            :disabled="busy"
            :data-testid="`attribute-delete-${row.code}`"
            @click="runAction(() => api.deleteAttribute(row.id))"
            >{{ t('org.attribute.delete') }}</el-button
          >
        </template>
      </el-table-column>
    </el-table>
    <el-dialog
      v-model="dialogOpen"
      :width="overlaySize.dialogSm"
      :title="editing ? t('org.attribute.edit') : t('org.attribute.create')"
    >
      <ErrorAlert v-if="submitError" class="page-error" :tip="submitError" />
      <el-form label-position="top" @submit.prevent="save">
        <el-form-item :label="t('org.attribute.code')">
          <el-input
            v-model="form.code"
            :disabled="editing !== null"
            :placeholder="t('org.attribute.codePlaceholder')"
            maxlength="64"
            data-testid="attribute-code"
          />
        </el-form-item>
        <el-form-item :label="t('org.attribute.name')">
          <el-input v-model="form.name" maxlength="120" data-testid="attribute-name" />
        </el-form-item>
        <el-form-item :label="t('org.attribute.type')">
          <el-select v-model="form.type" :disabled="editing !== null">
            <el-option
              v-for="type in types"
              :key="type"
              :label="t(`org.attribute.types.${type}`)"
              :value="type"
            />
          </el-select>
        </el-form-item>
        <el-form-item>
          <el-checkbox v-model="form.required" :label="t('org.attribute.required')" />
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="dialogOpen = false">{{ t('org.attribute.cancel') }}</el-button>
        <el-button
          type="primary"
          :disabled="busy || !form.code || !form.name.trim()"
          data-testid="attribute-save"
          @click="save"
          >{{ t('org.attribute.save') }}</el-button
        >
      </template>
    </el-dialog>
  </div>
</template>

<style scoped>
.page-error {
  margin-bottom: var(--forge-space-3);
}
</style>
