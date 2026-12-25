<script setup lang="ts">
import { computed, onMounted } from 'vue'
import { useI18n } from 'vue-i18n'
import type { Page } from '@crane199709/sdk'
import { ErrorAlert, overlaySize, useCrudPanel } from '@crane199709/ui'
import { createShellErrorTip } from '../../error-tip'
import type { MemberRoles, Role, RoleApi } from './role-api'

const props = defineProps<{ api: RoleApi; roles: Role[] }>()
const emit = defineEmits<{ changed: [] }>()
const { t } = useI18n()
const size = 20

const roleNames = computed(() => new Map(props.roles.map((role) => [role.id, role.name])))
const ownerIds = computed(() => new Set(props.roles.filter((r) => r.owner).map((r) => r.id)))
// Owner 只能经转让变更，不出现在可选项中，保存时也不提交。
const assignable = computed(() => props.roles.filter((role) => !role.owner))

const {
  data: pageData,
  submitting: busy,
  loadError,
  refreshError,
  submitError: editError,
  open: dialogOpen,
  editing,
  draft,
  load,
  openEditor: edit,
  closeEditor,
  submit: save,
} = useCrudPanel<MemberRoles, string[], Page<MemberRoles> | null, number>({
  initialData: () => null,
  mapError: createShellErrorTip(t),
  formatRefreshError: (tip) => tip,
  load: (number = 1) => props.api.members(number, size),
  createDraft: () => [],
  toDraft: (member) => member.roleIds.filter((id) => !ownerIds.value.has(id)),
  save: async ({ editing: member, draft: roleIds }) => {
    if (!member) return
    await props.api.assign(member.membershipId, roleIds)
  },
  // 角色的持有人数随之变化。
  onMutated: () => emit('changed'),
})

const members = computed(() => pageData.value?.items ?? [])
const page = computed(() => pageData.value?.page.number ?? 1)
const total = computed(() => pageData.value?.page.totalElements ?? 0)
const error = computed(() => loadError.value ?? refreshError.value)

onMounted(() => void load(1))
</script>

<template>
  <div>
    <ErrorAlert v-if="error" class="list-error" :tip="error" />
    <el-table :data="members" row-key="membershipId">
      <el-table-column prop="displayName" :label="t('role.member.name')" min-width="160" />
      <el-table-column
        prop="account"
        :label="t('role.member.account')"
        min-width="200"
        show-overflow-tooltip
      />
      <el-table-column :label="t('role.member.status')" width="96">
        <template #default="{ row }">
          <el-tag size="small" :type="row.status === 'active' ? 'success' : 'info'">
            {{ t(`member.status.${row.status}`) }}
          </el-tag>
        </template>
      </el-table-column>
      <el-table-column :label="t('role.member.roles')" min-width="240" show-overflow-tooltip>
        <template #default="{ row }">
          <span :data-testid="`role-member-roles-${row.membershipId}`">{{
            row.roleIds.map((id: string) => roleNames.get(id) ?? id).join('、') || '—'
          }}</span>
        </template>
      </el-table-column>
      <el-table-column :label="t('common.actions')" width="96" fixed="right">
        <template #default="{ row }">
          <el-button
            link
            type="primary"
            :data-testid="`role-member-edit-${row.membershipId}`"
            @click="edit(row as MemberRoles)"
          >
            {{ t('role.member.edit') }}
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
    <el-dialog
      v-model="dialogOpen"
      :width="overlaySize.dialogSm"
      :title="t('role.member.dialog', { name: editing?.displayName ?? '' })"
      :close-on-click-modal="!busy"
      :close-on-press-escape="!busy"
      :show-close="!busy"
      @close="closeEditor()"
    >
      <ErrorAlert v-if="editError" class="list-error" :tip="editError" />
      <el-checkbox-group v-model="draft">
        <el-checkbox
          v-for="role in assignable"
          :key="role.id"
          :value="role.id"
          :data-testid="`role-option-${role.code}`"
        >
          {{ role.name }}
        </el-checkbox>
      </el-checkbox-group>
      <template #footer>
        <el-button @click="closeEditor()">{{ t('role.member.cancel') }}</el-button>
        <el-button type="primary" :disabled="busy" data-testid="role-member-save" @click="save()">
          {{ t('role.member.save') }}
        </el-button>
      </template>
    </el-dialog>
  </div>
</template>

<style scoped>
.list-error {
  margin-bottom: var(--forge-space-3);
}
.pagination {
  justify-content: flex-end;
  margin-top: var(--forge-space-4);
}
</style>
