<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { Page } from '@crane199709/sdk'
import {
  ErrorAlert,
  PageHeader,
  formatDateTime,
  overlaySize,
  useAsyncAction,
  useLatestRequest,
} from '@crane199709/ui'
import { createShellErrorTip } from '../../error-tip'
import { useConsoleAccess, usePlatformClient } from '../../shell'
import { permissions } from '../access'
import { createPlanApi, type Plan } from '../plan/plan-api'
import PlanImpactDialog from './PlanImpactDialog.vue'
import TenantAiUsage from './TenantAiUsage.vue'
import {
  createTenantApi,
  type CreateTenant,
  type InitializationStatus,
  type PlanImpactPreview,
  type Tenant,
  type TenantApi,
  type TenantDetail,
  type TenantStatus,
} from './tenant-api'

// plans 由 Shell 取得，用于创建时选择、列表与详情中展示及更换套餐；
// canManage 为 false 时只读（缺少 platform:tenant:manage），隐藏创建、更换套餐、变更状态与重试
const props = withDefaults(
  defineProps<{ api?: TenantApi; plans?: Plan[]; canManage?: boolean }>(),
  {
    canManage: undefined,
  },
)
const client = props.api ? null : usePlatformClient()
const api = props.api ?? createTenantApi(client!)
const consoleAccess = props.canManage === undefined && !props.api ? useConsoleAccess() : null
const canManage = computed(() =>
  props.canManage !== undefined
    ? props.canManage
    : consoleAccess
      ? consoleAccess.has(permissions.tenantManage)
      : true,
)
const loadedPlans = ref<Plan[]>([])
const plans = computed(() => props.plans ?? loadedPlans.value)
const { t } = useI18n()
const mapError = createShellErrorTip(t)
const size = 20

const listReq = useLatestRequest<Page<Tenant>>({ mapError })
const detailReq = useLatestRequest<TenantDetail>({ mapError })
const createAction = useAsyncAction({ mapError })
const detailAction = useAsyncAction({ mapError })
const clearAction = useAsyncAction({ mapError })

const tenants = computed(() => listReq.data.value?.items ?? [])
const page = computed(() => listReq.data.value?.page.number ?? 1)
const total = computed(() => listReq.data.value?.page.totalElements ?? 0)
const detail = detailReq.data
const busy = computed(
  () =>
    listReq.loading.value ||
    detailReq.loading.value ||
    createAction.busy.value ||
    detailAction.busy.value,
)
const error = computed(() => listReq.error.value ?? detailReq.error.value)
const createError = createAction.error
const detailError = detailAction.error
const clearError = clearAction.error
const clearBusy = clearAction.busy

const creating = ref(false)
const emptyDraft = () => ({
  name: '',
  adminContact: '',
  region: '',
  status: 'active' as CreateTenant['status'],
  expiresAt: '',
  planId: '',
})
const draft = ref(emptyDraft())
const emptyTransition = () => ({ status: '' as TenantStatus | '', reason: '', expiresAt: '' })
const transitionDraft = ref(emptyTransition())
const planDraft = ref('')
const pendingPlan = ref<{ tenantId: string; planId: string; preview: PlanImpactPreview } | null>(
  null,
)
const clearing = ref<{ tenantId: string; tenantName: string } | null>(null)
const clearReason = ref('')
const cleared = ref(false)
watch(
  () => detail.value?.tenant.id,
  () => {
    clearing.value = null
    cleared.value = false
  },
)
function startClear() {
  if (!canManage.value || !detail.value) return
  clearing.value = { tenantId: detail.value.tenant.id, tenantName: detail.value.tenant.name }
  clearReason.value = ''
  clearAction.clearError()
}
async function confirmClear() {
  const target = clearing.value
  if (!canManage.value || !target || !clearReason.value.trim()) return
  if (target.tenantId !== detail.value?.tenant.id) return
  const result = await clearAction.run(() =>
    api.clearIpAllowlist(target.tenantId, clearReason.value.trim()),
  )
  if (target !== clearing.value) {
    clearAction.clearError()
    return
  }
  if (result.ok) {
    cleared.value = true
    clearing.value = null
  }
}

function startCreate() {
  createAction.clearError()
  creating.value = true
}

function closeDetail() {
  detailReq.cancel()
  detail.value = null
}

const statusType: Record<InitializationStatus, 'info' | 'success' | 'danger'> = {
  pending: 'info',
  succeeded: 'success',
  failed: 'danger',
}

// 到期时间只随迁移到试用或正常设置
const expiryApplies = (status: string) => status === 'trial' || status === 'active'
// 冷静期内唯一可选的迁移是回到删除前的状态，即撤回删除
const withdrawing = computed(() => detail.value?.tenant.status === 'deleted')

// datetime-local 输入是本地时间，提交时转为带时区的 ISO 时间
const toInstant = (local: string) => (local ? new Date(local).toISOString() : undefined)
const planName = (id: string | null) =>
  id === null
    ? t('tenant.noPlan')
    : (plans.value.find((plan) => plan.id === id)?.name ?? t('tenant.unknownPlan'))

const load = (number = page.value) => {
  detailReq.clearError()
  return listReq.run(() => api.list(number, size))
}

async function open(id: string) {
  listReq.clearError()
  detailAction.clearError()
  const result = await detailReq.run(() => api.get(id))
  if (result.ok) {
    transitionDraft.value = emptyTransition()
    planDraft.value = ''
  }
}

// 新租户排在第一页最前，创建后回到第一页并打开详情查看各服务初始化状态。
async function create() {
  const { name, adminContact, region, status, expiresAt, planId } = draft.value
  const result = await createAction.run(() =>
    api.create({
      name,
      adminContact,
      region: region.trim() || undefined,
      status,
      expiresAt: toInstant(expiresAt),
      planId,
    }),
  )
  if (!result.ok) return
  detail.value = result.value
  detailAction.clearError()
  creating.value = false
  draft.value = emptyDraft()
  await load(1)
}

async function fetchPage(number: number) {
  listReq.cancel()
  listReq.data.value = await api.list(number, size)
}

async function transition() {
  if (!detail.value || !transitionDraft.value.status) return
  const tenantId = detail.value.tenant.id
  const { status, reason, expiresAt } = transitionDraft.value
  await detailAction.run(async () => {
    detail.value = await api.transition(tenantId, {
      status,
      reason: reason || undefined,
      expiresAt: expiryApplies(status) ? toInstant(expiresAt) : undefined,
    })
    transitionDraft.value = emptyTransition()
    await fetchPage(page.value)
  })
}

async function applyPlan(tenantId: string, planId: string) {
  detail.value = await api.changePlan(tenantId, planId)
  planDraft.value = ''
  await fetchPage(page.value)
}

async function previewPlan(tenantId: string, planId: string): Promise<PlanImpactPreview> {
  try {
    return { ok: true, value: await api.planImpact(tenantId, planId) }
  } catch (cause) {
    return { ok: false, tip: mapError(cause) }
  }
}

// 配额降低但未超出时成员不受影响，不算需要确认。
const needsConfirmation = (preview: PlanImpactPreview) =>
  !preview.ok ||
  preview.value.lostPermissions.length > 0 ||
  preview.value.lostSubApps.length > 0 ||
  preview.value.membersOverQuota > 0 ||
  preview.value.affectedMemberships > 0

const changePlan = () =>
  detailAction.run(async () => {
    if (!detail.value || !planDraft.value) return
    const tenantId = detail.value.tenant.id
    const planId = planDraft.value
    const preview = await previewPlan(tenantId, planId)
    // 预览期间抽屉可能已关闭或换成其他租户，这次更换已作废
    if (detail.value?.tenant.id !== tenantId) return
    if (needsConfirmation(preview)) pendingPlan.value = { tenantId, planId, preview }
    else await applyPlan(tenantId, planId)
  })

function confirmPlan() {
  const { tenantId, planId } = pendingPlan.value!
  pendingPlan.value = null
  return detailAction.run(() => applyPlan(tenantId, planId))
}

// 重试后状态回到 pending，服务回报前需手动刷新查看结果。
const retry = (service: string) =>
  detailAction.run(async () => {
    if (!detail.value) return
    const updated = await api.retry(detail.value.tenant.id, service)
    detail.value = {
      ...detail.value,
      initializations: detail.value.initializations.map((item) =>
        item.service === service ? updated : item,
      ),
    }
  })

onMounted(() => {
  void load(1)
  // 租户据此选择与展示套餐。套餐列表只要求已认证，没有套餐管理权限的 Operator 也可读取。
  if (props.plans === undefined && client) {
    void createPlanApi(client)
      .list()
      .then((list) => {
        loadedPlans.value = list
      })
      .catch((cause) => {
        // 读取失败时租户列表照常可用，只是套餐名称无从展示。
        console.error(cause)
      })
  }
})
</script>

<template>
  <section class="tenant-panel" :aria-label="t('tenant.title')">
    <PageHeader :title="t('tenant.title')">
      <template #actions>
        <el-button v-if="canManage" type="primary" @click="startCreate">{{
          t('tenant.create')
        }}</el-button>
      </template>
    </PageHeader>
    <ErrorAlert v-if="error" class="page-error" :tip="error" />

    <el-table :data="tenants" row-key="id" :empty-text="t('tenant.empty')">
      <el-table-column
        prop="name"
        :label="t('tenant.name')"
        min-width="160"
        show-overflow-tooltip
      />
      <el-table-column
        prop="adminContact"
        :label="t('tenant.adminContact')"
        min-width="180"
        show-overflow-tooltip
      />
      <el-table-column :label="t('tenant.region')" width="100">
        <template #default="{ row }">{{ row.region ?? t('tenant.noRegion') }}</template>
      </el-table-column>
      <el-table-column :label="t('tenant.plan')" min-width="120" show-overflow-tooltip>
        <template #default="{ row }">{{ planName(row.planId) }}</template>
      </el-table-column>
      <el-table-column :label="t('tenant.status')" width="96">
        <template #default="{ row }">
          <el-tag size="small" :type="row.status === 'active' ? 'success' : 'info'">
            {{ t(`tenant.statuses.${row.status}`) }}
          </el-tag>
        </template>
      </el-table-column>
      <el-table-column :label="t('tenant.actions')" width="80" fixed="right">
        <template #default="{ row }">
          <el-button link type="primary" @click="open(row.id)">{{ t('tenant.detail') }}</el-button>
        </template>
      </el-table-column>
    </el-table>
    <el-pagination
      class="pagination"
      layout="total, prev, pager, next"
      :current-page="page"
      :page-size="size"
      :total="total"
      @current-change="load"
    />

    <el-dialog v-model="creating" :width="overlaySize.dialogMd" :title="t('tenant.create')">
      <ErrorAlert v-if="createError" class="page-error" :tip="createError" />
      <el-form label-position="top" @submit.prevent="create">
        <el-form-item :label="t('tenant.name')" for="tenant-name">
          <el-input id="tenant-name" v-model="draft.name" name="name" maxlength="120" required />
        </el-form-item>
        <el-form-item :label="t('tenant.adminContact')" for="tenant-admin-contact">
          <el-input
            id="tenant-admin-contact"
            v-model="draft.adminContact"
            name="adminContact"
            :placeholder="t('tenant.adminContactHint')"
            maxlength="254"
            required
          />
        </el-form-item>
        <el-form-item :label="t('tenant.region')" for="tenant-region">
          <el-input
            id="tenant-region"
            v-model="draft.region"
            name="region"
            :placeholder="t('tenant.regionHint')"
            maxlength="64"
          />
        </el-form-item>
        <el-form-item :label="t('tenant.plan')">
          <el-select
            v-model="draft.planId"
            :placeholder="t('tenant.choosePlan')"
            data-testid="tenant-plan"
          >
            <el-option v-for="plan in plans" :key="plan.id" :label="plan.name" :value="plan.id" />
          </el-select>
        </el-form-item>
        <el-form-item :label="t('tenant.initialStatus')">
          <el-radio-group v-model="draft.status">
            <el-radio-button value="active">{{ t('tenant.statuses.active') }}</el-radio-button>
            <el-radio-button value="trial">{{ t('tenant.statuses.trial') }}</el-radio-button>
          </el-radio-group>
        </el-form-item>
        <el-form-item :label="t('tenant.expiresAt')" for="tenant-expires-at">
          <input
            id="tenant-expires-at"
            v-model="draft.expiresAt"
            class="native-input"
            name="expiresAt"
            type="datetime-local"
          />
        </el-form-item>
        <el-button native-type="submit" type="primary" :disabled="!draft.planId" :loading="busy">{{
          t('tenant.submit')
        }}</el-button>
      </el-form>
    </el-dialog>

    <el-drawer
      :model-value="detail !== null"
      :size="overlaySize.drawerLg"
      :title="detail?.tenant.name"
      @close="closeDetail"
    >
      <template v-if="detail">
        <ErrorAlert v-if="detailError" class="page-error" :tip="detailError" />
        <el-descriptions :column="1" border>
          <el-descriptions-item :label="t('tenant.status')">{{
            t(`tenant.statuses.${detail.tenant.status}`)
          }}</el-descriptions-item>
          <el-descriptions-item :label="t('tenant.region')">{{
            detail.tenant.region ?? t('tenant.noRegion')
          }}</el-descriptions-item>
          <el-descriptions-item :label="t('tenant.plan')">{{
            planName(detail.tenant.planId)
          }}</el-descriptions-item>
          <el-descriptions-item v-if="detail.tenant.expiresAt" :label="t('tenant.expiresAt')">{{
            formatDateTime(detail.tenant.expiresAt)
          }}</el-descriptions-item>
          <el-descriptions-item v-if="detail.tenant.purgedAt" :label="t('tenant.purgedAt')">{{
            formatDateTime(detail.tenant.purgedAt)
          }}</el-descriptions-item>
          <el-descriptions-item v-else-if="detail.tenant.purgeAt" :label="t('tenant.purgeAt')">{{
            formatDateTime(detail.tenant.purgeAt)
          }}</el-descriptions-item>
        </el-descriptions>

        <TenantAiUsage :tenant-id="detail.tenant.id" :api="api" />

        <template v-if="canManage">
          <h3>租户 IP 允许列表</h3>
          <p class="hint">
            成员因来源 IP 被拒时，可紧急清除限制。清除后所有来源 IP 均可访问该租户。
          </p>
          <el-button type="danger" plain data-testid="ip-clear-open" @click="startClear"
            >紧急清除 IP 允许列表</el-button
          >
          <p v-if="cleared" role="status">租户 IP 允许列表已清除。</p>
          <h3>{{ t('tenant.changePlan') }}</h3>
          <el-form class="change-plan" inline @submit.prevent="changePlan">
            <el-select
              v-model="planDraft"
              :placeholder="t('tenant.choosePlan')"
              data-testid="tenant-change-plan"
            >
              <el-option
                v-for="plan in plans.filter((item) => item.id !== detail?.tenant.planId)"
                :key="plan.id"
                :label="plan.name"
                :value="plan.id"
              />
            </el-select>
            <el-button native-type="submit" type="primary" :disabled="!planDraft" :loading="busy">{{
              t('tenant.changePlan')
            }}</el-button>
          </el-form>

          <h3>{{ t('tenant.lifecycle') }}</h3>
          <p v-if="detail.allowedTransitions.length === 0">{{ t('tenant.noTransitions') }}</p>
          <el-form v-else class="transition" label-position="top" @submit.prevent="transition">
            <el-form-item :label="withdrawing ? t('tenant.withdrawTo') : t('tenant.targetStatus')">
              <el-radio-group v-model="transitionDraft.status">
                <el-radio-button
                  v-for="target in detail.allowedTransitions"
                  :key="target"
                  :value="target"
                  >{{ t(`tenant.statuses.${target}`) }}</el-radio-button
                >
              </el-radio-group>
            </el-form-item>
            <p v-if="transitionDraft.status === 'deleted'" class="warning">
              {{ t('tenant.deletionHint') }}
            </p>
            <el-form-item
              v-if="expiryApplies(transitionDraft.status)"
              :label="t('tenant.expiresAt')"
              for="transition-expires-at"
            >
              <input
                id="transition-expires-at"
                v-model="transitionDraft.expiresAt"
                class="native-input"
                name="expiresAt"
                type="datetime-local"
              />
            </el-form-item>
            <el-form-item :label="t('tenant.reason')" for="transition-reason">
              <el-input
                id="transition-reason"
                v-model="transitionDraft.reason"
                name="reason"
                maxlength="500"
              />
            </el-form-item>
            <el-button
              native-type="submit"
              type="primary"
              :disabled="!transitionDraft.status"
              :loading="busy"
              >{{ withdrawing ? t('tenant.withdraw') : t('tenant.transition') }}</el-button
            >
          </el-form>
        </template>

        <h3>{{ t('tenant.history') }}</h3>
        <el-table class="history" :data="detail.statusChanges" :empty-text="t('tenant.noHistory')">
          <el-table-column :label="t('tenant.change')">
            <template #default="{ row }">
              {{ row.fromStatus ? t(`tenant.statuses.${row.fromStatus}`) : t('tenant.created') }}
              → {{ t(`tenant.statuses.${row.toStatus}`) }}
            </template>
          </el-table-column>
          <el-table-column prop="reason" :label="t('tenant.reason')" />
          <el-table-column :label="t('tenant.changedAt')">
            <template #default="{ row }">{{ formatDateTime(row.changedAt) }}</template>
          </el-table-column>
        </el-table>

        <h3>{{ t('tenant.initialization') }}</h3>
        <el-button class="init-refresh" :loading="busy" @click="open(detail.tenant.id)">{{
          t('tenant.refresh')
        }}</el-button>
        <el-table :data="detail.initializations" :empty-text="t('tenant.noInitializations')">
          <el-table-column prop="service" :label="t('tenant.service')" />
          <el-table-column :label="t('tenant.initialization')">
            <template #default="{ row }">
              <el-tag size="small" :type="statusType[row.status as InitializationStatus]">{{
                t(`tenant.initializationStatuses.${row.status}`)
              }}</el-tag>
              <p v-if="row.error" class="failure">{{ row.error }}</p>
            </template>
          </el-table-column>
          <el-table-column :label="t('tenant.actions')">
            <template #default="{ row }">
              <el-button
                v-if="canManage && row.status === 'failed'"
                link
                type="primary"
                :loading="busy"
                @click="retry(row.service)"
                >{{ t('tenant.retry') }}</el-button
              >
            </template>
          </el-table-column>
        </el-table>
      </template>
    </el-drawer>
    <el-dialog
      :model-value="clearing !== null"
      title="确认紧急清除 IP 允许列表"
      :width="overlaySize.dialogSm"
      :close-on-click-modal="false"
      :show-close="!clearBusy"
      :close-on-press-escape="!clearBusy"
      @close="clearing = null"
    >
      <p>
        即将清除「{{ clearing?.tenantName }}」的 IP 允许列表，所有来源 IP
        将立即恢复访问。请确认目标并填写原因。
      </p>
      <ErrorAlert v-if="clearError" class="page-error" :tip="clearError" />
      <el-form label-position="top" @submit.prevent="confirmClear">
        <el-form-item label="清除原因（必填）" for="ip-clear-reason">
          <el-input
            id="ip-clear-reason"
            v-model="clearReason"
            type="textarea"
            :rows="3"
            maxlength="500"
            show-word-limit
            :disabled="clearBusy"
          />
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button :disabled="clearBusy" @click="clearing = null">取消</el-button>
        <el-button
          type="danger"
          data-testid="ip-clear-confirm"
          :loading="clearBusy"
          :disabled="!clearReason.trim() || clearBusy"
          @click="confirmClear"
          >确认清除</el-button
        >
      </template>
    </el-dialog>
    <PlanImpactDialog
      v-if="pendingPlan"
      :plan-name="planName(pendingPlan.planId)"
      :preview="pendingPlan.preview"
      @confirm="confirmPlan"
      @cancel="pendingPlan = null"
    />
  </section>
</template>

<style scoped>
.page-error {
  margin-bottom: var(--forge-space-3);
}
.pagination {
  justify-content: flex-end;
  margin-top: var(--forge-space-4);
}
h3 {
  margin: var(--forge-space-5) 0 var(--forge-space-2);
  font-size: var(--forge-font-size-md);
  font-weight: 600;
}
.hint {
  margin: 0 0 var(--forge-space-3);
  color: var(--el-text-color-secondary);
}
.change-plan {
  display: flex;
  gap: var(--forge-space-2);
}
.change-plan .el-select {
  width: 240px;
}
.init-refresh {
  margin-bottom: var(--forge-space-2);
}
.warning {
  color: var(--el-color-warning);
}
.native-input {
  width: 100%;
  padding: var(--forge-space-1) var(--forge-space-2);
  border: 1px solid var(--el-border-color);
  border-radius: var(--el-border-radius-base);
  font: inherit;
}
.failure {
  margin: var(--forge-space-1) 0 0;
  color: var(--el-color-danger);
  overflow-wrap: anywhere;
}
</style>
