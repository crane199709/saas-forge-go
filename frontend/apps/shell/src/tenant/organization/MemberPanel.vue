<script setup lang="ts">
import { computed, onMounted } from 'vue'
import { useI18n } from 'vue-i18n'
import type { Page } from '@crane199709/sdk'
import { ErrorAlert, overlaySize, useCrudPanel } from '@crane199709/ui'
import { createShellErrorTip } from '../../error-tip'
import type {
  Assignment,
  AttributeValue,
  Department,
  ExtendedAttribute,
  MemberAssignment,
  OrganizationApi,
  Position,
} from './org-api'

const props = defineProps<{
  api: OrganizationApi
  departments: Department[]
  positions: Position[]
  attributes: ExtendedAttribute[]
}>()
const { t } = useI18n()
const size = 20

const {
  data: pageData,
  submitting: busy,
  loadError,
  refreshError,
  submitError: editError,
  open: drawerOpen,
  editing,
  draft,
  load,
  openEditor: edit,
  closeEditor,
  submit: save,
} = useCrudPanel<MemberAssignment, Assignment, Page<MemberAssignment> | null, number>({
  initialData: () => null,
  mapError: createShellErrorTip(t),
  formatRefreshError: (tip) => tip,
  load: (number = 1) => props.api.members(number, size),
  createDraft: () => ({
    primaryDepartmentId: null,
    departmentIds: [],
    positionIds: [],
    attributes: {},
  }),
  toDraft: (member) => ({
    primaryDepartmentId: member.primaryDepartmentId,
    departmentIds: [...member.departmentIds],
    positionIds: [...member.positionIds],
    attributes: { ...member.attributes },
  }),
  save: async ({ editing: member, draft: current }) => {
    if (!member) return
    const primary = current.primaryDepartmentId || null
    await props.api.assign(member.membershipId, {
      ...current,
      primaryDepartmentId: primary,
      departmentIds: current.departmentIds.filter((id) => id !== primary),
    })
  },
})

const members = computed(() => pageData.value?.items ?? [])
const page = computed(() => pageData.value?.page.number ?? 1)
const total = computed(() => pageData.value?.page.totalElements ?? 0)
const error = computed(() => loadError.value ?? refreshError.value)

const departmentNames = computed(
  () => new Map(props.departments.map((item) => [item.id, item.name])),
)
const positionNames = computed(() => new Map(props.positions.map((item) => [item.id, item.name])))
const names = (ids: string[], source: Map<string, string>) =>
  ids.map((id) => source.get(id) ?? id).join('、')

function setAttribute(code: string, value: AttributeValue | null | undefined) {
  const next = { ...draft.value.attributes }
  // 清空的输入不提交，服务端按未填写处理（必填项会被拒绝）。
  if (value === null || value === undefined || value === '') delete next[code]
  else next[code] = value
  draft.value.attributes = next
}

onMounted(() => void load(1))
</script>

<template>
  <div>
    <ErrorAlert v-if="error" class="page-error" :tip="error" />
    <el-table :data="members" row-key="membershipId">
      <el-table-column :label="t('org.member.name')" min-width="140">
        <template #default="{ row }">
          <span :data-testid="`member-${row.membershipId}`">{{ row.displayName }}</span>
        </template>
      </el-table-column>
      <el-table-column
        prop="account"
        :label="t('org.member.account')"
        min-width="180"
        show-overflow-tooltip
      />
      <el-table-column :label="t('org.member.status')" width="96">
        <template #default="{ row }">
          <el-tag size="small" :type="row.status === 'active' ? 'success' : 'info'">
            {{ t(`member.status.${row.status}`) }}
          </el-tag>
        </template>
      </el-table-column>
      <el-table-column :label="t('org.member.primary')" min-width="140" show-overflow-tooltip>
        <template #default="{ row }">
          {{ row.primaryDepartmentId ? names([row.primaryDepartmentId], departmentNames) : '—' }}
        </template>
      </el-table-column>
      <el-table-column :label="t('org.member.concurrent')" min-width="140" show-overflow-tooltip>
        <template #default="{ row }">
          {{ names(row.departmentIds, departmentNames) || '—' }}
        </template>
      </el-table-column>
      <el-table-column :label="t('org.member.positions')" min-width="140" show-overflow-tooltip>
        <template #default="{ row }">{{ names(row.positionIds, positionNames) || '—' }}</template>
      </el-table-column>
      <el-table-column :label="t('common.actions')" width="88" fixed="right">
        <template #default="{ row }">
          <el-button
            link
            type="primary"
            :data-testid="`member-edit-${row.membershipId}`"
            @click="edit(row as MemberAssignment)"
          >
            {{ t('org.member.edit') }}
          </el-button>
        </template>
      </el-table-column>
    </el-table>
    <el-pagination
      v-if="total > size"
      class="pagination"
      layout="total, prev, pager, next"
      :current-page="page"
      :page-size="size"
      :total="total"
      @current-change="load"
    />
    <el-drawer
      v-model="drawerOpen"
      :size="overlaySize.drawerMd"
      :title="t('org.member.dialog', { name: editing?.displayName ?? '' })"
      :close-on-click-modal="!busy"
      :close-on-press-escape="!busy"
      :show-close="!busy"
      @close="closeEditor()"
    >
      <ErrorAlert v-if="editError" class="page-error" :tip="editError" />
      <el-form label-position="top">
        <el-form-item :label="t('org.member.primary')">
          <el-select v-model="draft.primaryDepartmentId" clearable data-testid="assignment-primary">
            <el-option
              v-for="item in departments"
              :key="item.id"
              :label="item.name"
              :value="item.id"
            />
          </el-select>
        </el-form-item>
        <el-form-item :label="t('org.member.concurrent')">
          <el-select v-model="draft.departmentIds" multiple data-testid="assignment-departments">
            <el-option
              v-for="item in departments.filter((d) => d.id !== draft.primaryDepartmentId)"
              :key="item.id"
              :label="item.name"
              :value="item.id"
            />
          </el-select>
        </el-form-item>
        <el-form-item :label="t('org.member.positions')">
          <el-select v-model="draft.positionIds" multiple data-testid="assignment-positions">
            <el-option
              v-for="item in positions"
              :key="item.id"
              :label="item.name"
              :value="item.id"
            />
          </el-select>
        </el-form-item>
        <el-form-item
          v-for="attribute in attributes"
          :key="attribute.id"
          :label="attribute.name"
          :required="attribute.required"
        >
          <el-switch
            v-if="attribute.type === 'boolean'"
            :model-value="draft.attributes[attribute.code] === true"
            @update:model-value="
              (value: string | number | boolean) => setAttribute(attribute.code, value)
            "
          />
          <el-input-number
            v-else-if="attribute.type === 'number'"
            :model-value="draft.attributes[attribute.code] as number | undefined"
            @update:model-value="
              (value: number | undefined | null) => setAttribute(attribute.code, value)
            "
          />
          <el-input
            v-else
            :model-value="(draft.attributes[attribute.code] as string | undefined) ?? ''"
            maxlength="500"
            @update:model-value="(value: string) => setAttribute(attribute.code, value)"
          />
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="closeEditor()">{{ t('org.member.cancel') }}</el-button>
        <el-button type="primary" :disabled="busy" data-testid="assignment-save" @click="save()">
          {{ t('org.member.save') }}
        </el-button>
      </template>
    </el-drawer>
  </div>
</template>

<style scoped>
.page-error {
  margin-bottom: var(--forge-space-3);
}
.pagination {
  justify-content: flex-end;
  margin-top: var(--forge-space-4);
}
</style>
