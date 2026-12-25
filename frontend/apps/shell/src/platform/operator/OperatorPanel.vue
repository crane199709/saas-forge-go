<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  ErrorAlert,
  PageHeader,
  overlaySize,
  useAsyncAction,
  useCrudPanel,
  useLatestRequest,
  wrapErrorTip,
} from '@crane199709/ui'
import { createShellErrorTip, shellRefreshError } from '../../error-tip'
import { useConsoleAccess, usePlatformClient } from '../../shell'
import {
  createPlatformRoleApi,
  type PlatformRole,
  type PlatformRoleApi,
} from '../role/platform-role-api'
import { createOperatorApi, type Operator, type OperatorApi } from './operator-api'

// roleApi 只用于读取可分配的平台角色；角色本身在平台角色面板中维护
// canResetMfa：「重置 MFA」只对超级管理员开放，接口仍由服务端校验
const props = withDefaults(
  defineProps<{
    api?: OperatorApi
    roleApi?: PlatformRoleApi
    canResetMfa?: boolean
  }>(),
  { canResetMfa: undefined },
)
const client = props.api && props.roleApi ? null : usePlatformClient()
const api = props.api ?? createOperatorApi(client!)
const roleApi = props.roleApi ?? createPlatformRoleApi(client!)
const consoleAccess = props.canResetMfa === undefined ? useConsoleAccess() : null
const canResetMfa = computed(() => props.canResetMfa ?? consoleAccess!.isSuperAdmin())
const { t } = useI18n()
const mapError = createShellErrorTip(t)

const profileSaved = ref(false)
const emptyDraft = () => ({
  account: '',
  displayName: '',
  password: '',
  region: '',
  roleIds: [] as string[],
})

const sameRoles = (a: string[], b: string[]) =>
  a.length === b.length && a.every((id) => b.includes(id))

// 新建与编辑共用一个对话框：editing 为 null 时新建；账号与初始密码只在新建时填写。
const {
  data: operators,
  busy: crudBusy,
  loadError: crudLoadError,
  refreshError,
  submitError,
  open: dialogOpen,
  editing,
  draft,
  load,
  openEditor,
  submit,
  retryRefresh: refreshList,
  runAction,
} = useCrudPanel<Operator, ReturnType<typeof emptyDraft>>({
  initialData: () => [],
  mapError,
  formatRefreshError: shellRefreshError(t),
  load: () => api.list(),
  createDraft: emptyDraft,
  toDraft: (operator) => ({
    account: operator.account,
    displayName: operator.displayName,
    password: '',
    region: operator.region ?? '',
    roleIds: [...operator.roleIds],
  }),
  save: async ({ editing: operator, draft: value }) => {
    const content = {
      displayName: value.displayName.trim(),
      region: value.region.trim() || undefined,
    }
    if (operator) {
      if (!profileSaved.value) {
        await api.update(operator.id, content)
        profileSaved.value = true
      }
      // 角色变化即时生效：该运营人员的旧 Token 失效，刷新后按新权限处理
      if (profileSaved.value && !sameRoles(operator.roleIds, value.roleIds))
        await api.assignRoles(operator.id, value.roleIds)
    } else {
      await api.create({
        account: value.account.trim(),
        password: value.password,
        roleIds: value.roleIds,
        ...content,
      })
    }
  },
})

const rolesReq = useLatestRequest<PlatformRole[]>({ initialData: [], mapError })
const roles = computed(() => rolesReq.data.value ?? [])
const passwordAction = useAsyncAction({ mapError })

const busy = computed(() => crudBusy.value || rolesReq.loading.value || passwordAction.busy.value)
const loadError = computed(() => crudLoadError.value ?? rolesReq.error.value)

const passwordTarget = ref<Operator | null>(null)
const newPassword = ref('')
const mfaTarget = ref<Operator | null>(null)
const mfaResetName = ref<string | null>(null)

const roleNames = (ids: string[]) =>
  ids
    .map((id) => roles.value.find((role) => role.id === id)?.name)
    .filter((name) => name !== undefined)
    .join('、')

function open(operator: Operator | null) {
  profileSaved.value = false
  void openEditor(operator)
}

async function save() {
  const done = await submit()
  if (!done && profileSaved.value && submitError.value) {
    submitError.value = wrapErrorTip(submitError.value, (reason) =>
      t('operator.rolesFailed', { reason }),
    )
  }
}

const toggle = (operator: Operator) =>
  runAction(() =>
    operator.status === 'active' ? api.disable(operator.id) : api.enable(operator.id),
  )

function openPassword(operator: Operator) {
  passwordAction.clearError()
  passwordTarget.value = operator
  newPassword.value = ''
}

async function resetPassword() {
  const operator = passwordTarget.value
  if (!operator) return
  const result = await passwordAction.run(() => api.resetPassword(operator.id, newPassword.value))
  if (result.ok) passwordTarget.value = null
}

function openMfaReset(operator: Operator) {
  crudLoadError.value = null
  mfaResetName.value = null
  mfaTarget.value = operator
}

async function resetMfa() {
  const operator = mfaTarget.value
  if (!operator) return
  const done = await runAction(() => api.resetMfa(operator.id), { refresh: false })
  if (done) mfaResetName.value = operator.displayName
  mfaTarget.value = null
}

onMounted(() => void Promise.all([load(), rolesReq.run(() => roleApi.list())]))
</script>

<template>
  <section :aria-label="t('operator.title')">
    <PageHeader :title="t('operator.title')">
      <template #actions>
        <el-button
          type="primary"
          :loading="busy"
          data-testid="operator-create"
          @click="open(null)"
          >{{ t('operator.create') }}</el-button
        >
      </template>
    </PageHeader>
    <ErrorAlert
      v-if="loadError && !dialogOpen && !passwordTarget"
      class="page-error"
      :tip="loadError"
    />
    <el-alert
      v-if="mfaResetName"
      class="page-error"
      type="success"
      :closable="false"
      :title="t('operator.resetMfaDone', { name: mfaResetName })"
    />

    <div v-if="refreshError" class="page-error">
      <ErrorAlert :tip="refreshError" />
      <el-button :loading="busy" data-testid="list-refresh-retry" @click="refreshList">{{
        t('result.retryList')
      }}</el-button>
    </div>

    <el-table :data="operators" row-key="id" :empty-text="t('operator.empty')">
      <el-table-column
        prop="account"
        :label="t('operator.account')"
        min-width="140"
        show-overflow-tooltip
      />
      <el-table-column
        prop="displayName"
        :label="t('operator.displayName')"
        min-width="120"
        show-overflow-tooltip
      />
      <el-table-column :label="t('operator.region')" width="96">
        <template #default="{ row }">{{ row.region ?? t('operator.noRegion') }}</template>
      </el-table-column>
      <el-table-column :label="t('operator.roles')" min-width="160" show-overflow-tooltip>
        <template #default="{ row }">{{ roleNames(row.roleIds) || '—' }}</template>
      </el-table-column>
      <el-table-column :label="t('operator.status')" width="88">
        <template #default="{ row }">
          <el-tag size="small" :type="row.status === 'active' ? 'success' : 'info'">{{
            t(`operator.statuses.${row.status}`)
          }}</el-tag>
        </template>
      </el-table-column>
      <el-table-column
        :label="t('operator.actions')"
        :width="canResetMfa ? 320 : 240"
        fixed="right"
      >
        <template #default="{ row }">
          <el-button
            link
            type="primary"
            :disabled="busy"
            :data-testid="`operator-edit-${row.account}`"
            @click="open(row as Operator)"
            >{{ t('operator.edit') }}</el-button
          >
          <el-button
            link
            :type="row.status === 'active' ? 'danger' : 'primary'"
            :disabled="busy"
            :data-testid="`operator-toggle-${row.account}`"
            @click="toggle(row as Operator)"
            >{{ row.status === 'active' ? t('operator.disable') : t('operator.enable') }}</el-button
          >
          <el-button
            link
            type="primary"
            :disabled="busy"
            :data-testid="`operator-password-${row.account}`"
            @click="openPassword(row as Operator)"
            >{{ t('operator.resetPassword') }}</el-button
          >
          <el-button
            v-if="canResetMfa"
            link
            type="danger"
            :disabled="busy"
            :data-testid="`operator-mfa-reset-${row.account}`"
            @click="openMfaReset(row as Operator)"
            >{{ t('operator.resetMfa') }}</el-button
          >
        </template>
      </el-table-column>
    </el-table>

    <el-dialog
      v-model="dialogOpen"
      :close-on-click-modal="!busy"
      :close-on-press-escape="!busy"
      :show-close="!busy"
      :width="overlaySize.dialogMd"
      :title="
        editing ? t('operator.editTitle', { name: editing.displayName }) : t('operator.create')
      "
    >
      <ErrorAlert v-if="submitError" :tip="submitError" />
      <el-form label-position="top" @submit.prevent="save">
        <el-form-item :label="t('operator.account')" for="operator-account">
          <el-input
            id="operator-account"
            v-model="draft.account"
            :disabled="editing !== null"
            maxlength="120"
            required
          />
        </el-form-item>
        <el-form-item :label="t('operator.displayName')" for="operator-display-name">
          <el-input
            id="operator-display-name"
            :disabled="profileSaved || busy"
            v-model="draft.displayName"
            maxlength="120"
            required
          />
        </el-form-item>
        <el-form-item v-if="!editing" :label="t('operator.password')" for="operator-password">
          <el-input
            id="operator-password"
            v-model="draft.password"
            type="password"
            minlength="8"
            maxlength="72"
            required
          />
        </el-form-item>
        <el-form-item :label="t('operator.region')" for="operator-region">
          <el-input
            id="operator-region"
            :disabled="profileSaved || busy"
            v-model="draft.region"
            :placeholder="t('operator.regionHint')"
            maxlength="64"
          />
        </el-form-item>
        <el-form-item :label="t('operator.roles')">
          <el-checkbox-group v-model="draft.roleIds" data-testid="operator-roles">
            <el-checkbox v-for="role in roles" :key="role.id" :value="role.id">{{
              role.name
            }}</el-checkbox>
          </el-checkbox-group>
        </el-form-item>
        <el-button native-type="submit" type="primary" :loading="busy">{{
          profileSaved ? t('operator.retryRoles') : t('operator.save')
        }}</el-button>
      </el-form>
    </el-dialog>

    <el-dialog
      :model-value="passwordTarget !== null"
      :width="overlaySize.dialogSm"
      :title="t('operator.resetPasswordTitle', { name: passwordTarget?.displayName ?? '' })"
      @close="passwordTarget = null"
    >
      <ErrorAlert v-if="passwordAction.error.value" :tip="passwordAction.error.value" />
      <p class="hint">{{ t('operator.resetPasswordHint') }}</p>
      <el-form label-position="top" @submit.prevent="resetPassword">
        <el-form-item :label="t('operator.newPassword')" for="operator-new-password">
          <el-input
            id="operator-new-password"
            v-model="newPassword"
            type="password"
            minlength="8"
            maxlength="72"
            required
          />
        </el-form-item>
        <el-button native-type="submit" type="primary" :loading="busy">{{
          t('operator.resetPassword')
        }}</el-button>
      </el-form>
    </el-dialog>

    <el-dialog
      :model-value="mfaTarget !== null"
      :width="overlaySize.dialogSm"
      :title="t('operator.resetMfaTitle', { name: mfaTarget?.displayName ?? '' })"
      @close="mfaTarget = null"
    >
      <p>{{ t('operator.resetMfaHint') }}</p>
      <template #footer>
        <el-button
          type="danger"
          :loading="busy"
          data-testid="operator-mfa-reset-confirm"
          @click="resetMfa"
          >{{ t('operator.resetMfa') }}</el-button
        >
      </template>
    </el-dialog>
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
</style>
