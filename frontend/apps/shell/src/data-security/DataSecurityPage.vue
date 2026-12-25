<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useAccessControl } from '@crane199709/sdk'
import {
  ErrorAlert,
  PageHeader,
  PageToolbar,
  overlaySize,
  useAsyncAction,
  useCrudPanel,
  useLatestRequest,
} from '@crane199709/ui'
import { createShellErrorTip } from '../error-tip'
import { permissions } from '../platform/access'
import { useConsoleAccess, usePlatformClient, useShellRealm, useTenantShellClient } from '../shell'
import {
  createDataSecurityApi,
  type DataGrade,
  type MaskingPreview,
  type MaskingRule,
  type SensitiveField,
  type Strategy,
} from './data-security-api'

const realm = useShellRealm()
const isPlatform = realm === 'platform'

const { t } = useI18n()
const mapError = createShellErrorTip(t)
const api = createDataSecurityApi(isPlatform ? usePlatformClient() : useTenantShellClient(), realm)
const consoleAccess = isPlatform ? useConsoleAccess() : null
const tenantAccess = isPlatform ? null : useAccessControl()
const canManage = computed(() =>
  isPlatform
    ? consoleAccess!.has(permissions.dataSecurityManage)
    : tenantAccess!.has('iam:data-security:manage'),
)

const rules = ref<MaskingRule[]>([])
const grades = ref<DataGrade[]>([])
const fields = ref<SensitiveField[]>([])
const loaded = ref(false)

const loadReq = useLatestRequest<void>({ mapError })
const gradeAction = useAsyncAction({ mapError })
const deleteAction = useAsyncAction({ mapError })
const fieldAction = useAsyncAction({ mapError })
const resetAction = useAsyncAction({ mapError })
const previewReq = useLatestRequest<MaskingPreview>({ mapError })

const emptyRuleDraft = (): MaskingRule => ({
  code: '',
  name: '',
  rule: { strategy: 'phone', keepFirst: null, replacement: null },
})

const ruleCrud = useCrudPanel<MaskingRule, MaskingRule>({
  mapError,
  createDraft: emptyRuleDraft,
  toDraft: (rule) => ({ ...rule, rule: { ...rule.rule } }),
  save: async ({ editing: existing, draft: current }) => {
    const value = { ...current, code: current.code.trim(), name: current.name.trim() }
    const saved = await (existing ? api.update(value) : api.create(value))
    const index = rules.value.findIndex((rule) => rule.code === saved.code)
    if (index < 0) rules.value.push(saved)
    else rules.value[index] = saved
  },
})

const loading = loadReq.loading
const saving = computed(
  () =>
    ruleCrud.submitting.value ||
    gradeAction.busy.value ||
    deleteAction.busy.value ||
    fieldAction.busy.value ||
    resetAction.busy.value,
)
const error = computed(() => loadReq.error.value ?? resetAction.error.value)

// 共用脱敏预览弹窗状态
const previewTarget = ref<{ code: string; label: string } | null>(null)
const sample = ref('')
const previewResult = previewReq.data
const previewError = previewReq.error
const previewBusy = previewReq.loading

// Platform Realm 规则与分级编辑状态
const tab = ref('rules')
const editingRule = ruleCrud.open
const existingCode = computed(() => ruleCrud.editing.value?.code ?? null)
const draft = ruleCrud.draft
const editError = computed(() =>
  isPlatform ? ruleCrud.submitError.value : fieldAction.error.value,
)
const deleting = ref<MaskingRule | null>(null)
const deleteError = deleteAction.error
const editingGrade = ref<DataGrade | null>(null)
const gradeRule = ref('')
const gradeError = gradeAction.error

// Tenant Realm 字段覆盖编辑状态
const editingField = ref<SensitiveField | null>(null)
const selectedRule = ref('')

const strategies: Strategy[] = [
  'mask_middle',
  'mask_tail4',
  'keepFirst',
  'replace',
  'email',
  'phone',
  'idcard',
  'bankcard',
  'name',
]

const validRule = computed(
  () =>
    !!draft.value.code.trim() &&
    !!draft.value.name.trim() &&
    (draft.value.rule.strategy !== 'keepFirst' ||
      (Number.isInteger(draft.value.rule.keepFirst) && draft.value.rule.keepFirst! >= 0)) &&
    (draft.value.rule.strategy !== 'replace' || !!draft.value.rule.replacement?.trim()),
)

const ruleName = (code: string | null) =>
  code ? (rules.value.find((rule) => rule.code === code)?.name ?? code) : '—'

async function load() {
  if (loading.value) return
  resetAction.clearError()
  await loadReq.run(async () => {
    if (isPlatform) {
      ;[rules.value, grades.value] = await Promise.all([api.rules(), api.grades()])
    } else {
      ;[fields.value, rules.value] = await Promise.all([api.fields(), api.rules()])
    }
    loaded.value = true
  })
}

function editRule(rule?: MaskingRule) {
  void ruleCrud.openEditor(rule ?? null)
}

function setStrategy(strategy: Strategy) {
  draft.value.rule = {
    strategy,
    keepFirst: strategy === 'keepFirst' ? 0 : null,
    replacement: strategy === 'replace' ? '' : null,
  }
}

async function saveRule() {
  if (saving.value || !canManage.value || !validRule.value) return
  await ruleCrud.submit()
}

function editGrade(grade: DataGrade) {
  editingGrade.value = grade
  gradeRule.value = grade.defaultRule
  gradeAction.clearError()
}

async function saveGrade() {
  if (saving.value || !canManage.value || !editingGrade.value || !gradeRule.value) return
  const target = editingGrade.value
  const rule = gradeRule.value
  const result = await gradeAction.run(() => api.setGrade(target.grade, rule))
  if (!result.ok) return
  grades.value = grades.value.map((grade) =>
    grade.grade === result.value.grade ? result.value : grade,
  )
  editingGrade.value = null
}

function askDelete(rule: MaskingRule) {
  deleting.value = rule
  deleteAction.clearError()
}

async function removeRule() {
  if (saving.value || !canManage.value || !deleting.value) return
  const code = deleting.value.code
  const result = await deleteAction.run(() => api.remove(code))
  if (!result.ok) return
  rules.value = rules.value.filter((rule) => rule.code !== code)
  deleting.value = null
}

function editField(field: SensitiveField) {
  editingField.value = field
  selectedRule.value = field.overrideRule ?? field.effectiveRule ?? ''
  fieldAction.clearError()
}

async function saveField() {
  if (saving.value || !editingField.value || !selectedRule.value || !canManage.value) return
  const target = editingField.value
  const rule = selectedRule.value
  const result = await fieldAction.run(() => api.setRule(target, rule))
  if (!result.ok) return
  fields.value = fields.value.map((field) =>
    field.service === result.value.service && field.path === result.value.path
      ? result.value
      : field,
  )
  editingField.value = null
}

async function resetField(field: SensitiveField) {
  if (saving.value || !canManage.value) return
  loadReq.clearError()
  const result = await resetAction.run(() => api.resetRule(field))
  if (result.ok) await load()
}

function clearPreview() {
  previewReq.cancel()
  previewResult.value = null
  previewReq.clearError()
}

function openPreview(code: string, label: string) {
  previewTarget.value = { code, label }
  sample.value = ''
  clearPreview()
}

async function runPreview() {
  if (previewBusy.value || !previewTarget.value || !sample.value) return
  const { code } = previewTarget.value
  const text = sample.value
  previewResult.value = null
  const result = await previewReq.run(() => api.preview(code, text))
  if (!result.ok) return
  if (!result.value.success) {
    previewResult.value = null
    const errorKey =
      result.value.errorCode === 'field-masking.invalidRule'
        ? 'invalidRule'
        : result.value.errorCode === 'field-masking.unknownStrategy'
          ? 'unknownStrategy'
          : result.value.errorCode === 'field-masking.unchanged'
            ? 'unchanged'
            : 'unknown'
    previewError.value = { message: t(`dataSecurity.previewErrors.${errorKey}`) }
  }
}

onMounted(() => void load())
</script>

<template>
  <section>
    <PageHeader :title="t('dataSecurity.title')" />
    <ErrorAlert v-if="error" :tip="error" />

    <template v-if="isPlatform">
      <el-tabs v-model="tab">
        <el-tab-pane :label="t('dataSecurity.rules')" name="rules">
          <PageToolbar
            ><template #actions
              ><el-button
                :disabled="saving"
                :loading="loading"
                data-testid="data-security-reload"
                @click="load"
                >{{ t(error ? 'dataSecurity.retry' : 'dataSecurity.refresh') }}</el-button
              ><el-button
                v-if="canManage"
                type="primary"
                data-testid="rule-create"
                :disabled="saving || !loaded"
                @click="editRule()"
                >{{ t('dataSecurity.createRule') }}</el-button
              ></template
            ></PageToolbar
          >
          <el-table v-if="loaded" :data="rules" :empty-text="t('dataSecurity.noRules')">
            <el-table-column
              prop="name"
              :label="t('dataSecurity.rule')"
              min-width="200"
              show-overflow-tooltip
            />
            <el-table-column
              prop="code"
              :label="t('dataSecurity.ruleCode')"
              min-width="180"
              show-overflow-tooltip
            />
            <el-table-column :label="t('dataSecurity.strategy')" min-width="160"
              ><template #default="{ row }">{{
                t(`dataSecurity.strategies.${row.rule.strategy}`)
              }}</template></el-table-column
            >
            <el-table-column
              :label="t('dataSecurity.actions')"
              :width="canManage ? 220 : 90"
              fixed="right"
              ><template #default="{ row }"
                ><el-button
                  v-if="canManage"
                  link
                  type="primary"
                  data-testid="rule-edit"
                  :disabled="saving"
                  @click="editRule(row as MaskingRule)"
                  >{{ t('dataSecurity.edit') }}</el-button
                ><el-button
                  v-if="canManage"
                  link
                  type="danger"
                  data-testid="rule-delete"
                  :disabled="saving"
                  @click="askDelete(row as MaskingRule)"
                  >{{ t('dataSecurity.delete') }}</el-button
                ><el-button
                  link
                  data-testid="rule-preview"
                  @click="openPreview((row as MaskingRule).code, (row as MaskingRule).name)"
                  >{{ t('dataSecurity.preview') }}</el-button
                ></template
              ></el-table-column
            >
          </el-table>
        </el-tab-pane>
        <el-tab-pane :label="t('dataSecurity.gradesTitle')" name="grades">
          <PageToolbar
            ><template #actions
              ><el-button :loading="loading" @click="load">{{
                t(error ? 'dataSecurity.retry' : 'dataSecurity.refresh')
              }}</el-button></template
            ></PageToolbar
          >
          <el-table v-if="loaded" :data="grades" :empty-text="t('dataSecurity.noGrades')">
            <el-table-column :label="t('dataSecurity.grade')" min-width="160"
              ><template #default="{ row }">{{
                t(`dataSecurity.grades.${row.grade}`)
              }}</template></el-table-column
            >
            <el-table-column
              :label="t('dataSecurity.defaultRule')"
              min-width="220"
              show-overflow-tooltip
              ><template #default="{ row }">{{
                ruleName(row.defaultRule)
              }}</template></el-table-column
            >
            <el-table-column :label="t('dataSecurity.export')" min-width="120"
              ><template #default="{ row }">{{
                t(row.exportAllowed ? 'dataSecurity.allowed' : 'dataSecurity.blocked')
              }}</template></el-table-column
            >
            <el-table-column
              v-if="canManage"
              :label="t('dataSecurity.actions')"
              width="150"
              fixed="right"
              ><template #default="{ row }"
                ><el-button
                  link
                  type="primary"
                  data-testid="grade-edit"
                  :disabled="saving"
                  @click="editGrade(row as DataGrade)"
                  >{{ t('dataSecurity.editDefaultRule') }}</el-button
                ></template
              ></el-table-column
            >
          </el-table>
        </el-tab-pane>
      </el-tabs>

      <el-dialog
        v-model="editingRule"
        :title="t(existingCode ? 'dataSecurity.editRule' : 'dataSecurity.createRule')"
        :width="overlaySize.dialogSm"
        :close-on-click-modal="false"
        :close-on-press-escape="!saving"
        :show-close="!saving"
        :before-close="
          (done: () => void) => {
            if (!saving) done()
          }
        "
      >
        <ErrorAlert v-if="editError" :tip="editError" class="dialog-error" />
        <el-form label-position="top" :disabled="saving" @submit.prevent="saveRule">
          <el-form-item :label="t('dataSecurity.ruleCode')" required
            ><el-input
              v-model="draft.code"
              :disabled="!!existingCode"
              data-testid="rule-code"
              :aria-label="t('dataSecurity.ruleCode')"
          /></el-form-item>
          <el-form-item :label="t('dataSecurity.ruleName')" required
            ><el-input
              v-model="draft.name"
              data-testid="rule-name"
              :aria-label="t('dataSecurity.ruleName')"
          /></el-form-item>
          <el-form-item :label="t('dataSecurity.strategy')" required
            ><el-select
              :model-value="draft.rule.strategy"
              data-testid="rule-strategy"
              :aria-label="t('dataSecurity.strategy')"
              @update:model-value="setStrategy"
              ><el-option
                v-for="strategy in strategies"
                :key="strategy"
                :value="strategy"
                :label="t(`dataSecurity.strategies.${strategy}`)" /></el-select
          ></el-form-item>
          <el-form-item
            v-if="draft.rule.strategy === 'keepFirst'"
            :label="t('dataSecurity.keepFirst')"
            required
            ><el-input-number
              v-model="draft.rule.keepFirst"
              :min="0"
              :max="2147483647"
              :precision="0"
              data-testid="rule-keep-first"
              :aria-label="t('dataSecurity.keepFirst')"
          /></el-form-item>
          <el-form-item
            v-if="draft.rule.strategy === 'replace'"
            :label="t('dataSecurity.replacement')"
            required
            ><el-input
              v-model="draft.rule.replacement"
              data-testid="rule-replacement"
              :aria-label="t('dataSecurity.replacement')"
          /></el-form-item>
        </el-form>
        <template #footer
          ><el-button :disabled="saving" @click="editingRule = false">{{
            t('dataSecurity.cancel')
          }}</el-button
          ><el-button
            type="primary"
            :disabled="!validRule"
            :loading="saving"
            data-testid="rule-save"
            @click="saveRule"
            >{{ t('dataSecurity.save') }}</el-button
          ></template
        >
      </el-dialog>

      <el-dialog
        :model-value="!!editingGrade"
        :title="t('dataSecurity.editDefaultRule')"
        :width="overlaySize.dialogSm"
        :close-on-click-modal="false"
        :close-on-press-escape="!saving"
        :show-close="!saving"
        :before-close="
          (done: () => void) => {
            if (!saving) done()
          }
        "
        @close="editingGrade = null"
      >
        <ErrorAlert v-if="gradeError" :tip="gradeError" class="dialog-error" />
        <el-form label-position="top" :disabled="saving" @submit.prevent="saveGrade">
          <el-form-item :label="t('dataSecurity.grade')">{{
            editingGrade ? t(`dataSecurity.grades.${editingGrade.grade}`) : '—'
          }}</el-form-item>
          <el-form-item :label="t('dataSecurity.defaultRule')" required
            ><el-select
              v-model="gradeRule"
              data-testid="grade-rule"
              :aria-label="t('dataSecurity.defaultRule')"
              filterable
              ><el-option
                v-for="rule in rules"
                :key="rule.code"
                :value="rule.code"
                :label="`${rule.name}（${rule.code}）`" /></el-select
          ></el-form-item>
        </el-form>
        <template #footer
          ><el-button :disabled="saving" @click="editingGrade = null">{{
            t('dataSecurity.cancel')
          }}</el-button
          ><el-button
            type="primary"
            :loading="saving"
            :disabled="!gradeRule"
            data-testid="grade-save"
            @click="saveGrade"
            >{{ t('dataSecurity.save') }}</el-button
          ></template
        >
      </el-dialog>

      <el-dialog
        :model-value="!!deleting"
        :title="t('dataSecurity.deleteRule')"
        :width="overlaySize.dialogSm"
        :close-on-click-modal="false"
        :close-on-press-escape="!saving"
        :show-close="!saving"
        :before-close="
          (done: () => void) => {
            if (!saving) done()
          }
        "
        @close="deleting = null"
      >
        <ErrorAlert v-if="deleteError" :tip="deleteError" class="dialog-error" />
        <el-alert
          :title="t('dataSecurity.deleteImpact', { name: deleting?.name })"
          type="warning"
          :closable="false"
        />
        <template #footer
          ><el-button :disabled="saving" @click="deleting = null">{{
            t('dataSecurity.cancel')
          }}</el-button
          ><el-button
            type="primary"
            :loading="saving"
            data-testid="rule-delete-confirm"
            @click="removeRule"
            >{{ t('dataSecurity.confirmDelete') }}</el-button
          ></template
        >
      </el-dialog>
    </template>

    <template v-else>
      <PageToolbar
        ><template #actions
          ><el-button
            :loading="loading"
            :disabled="saving"
            data-testid="data-security-reload"
            @click="load"
            >{{ t(error ? 'dataSecurity.retry' : 'dataSecurity.refresh') }}</el-button
          ></template
        ></PageToolbar
      >
      <el-table
        v-if="loaded"
        v-loading="loading"
        :data="fields"
        :empty-text="t('dataSecurity.empty')"
      >
        <el-table-column
          prop="service"
          :label="t('dataSecurity.service')"
          min-width="140"
          show-overflow-tooltip
        />
        <el-table-column
          prop="path"
          :label="t('dataSecurity.path')"
          min-width="220"
          show-overflow-tooltip
        />
        <el-table-column :label="t('dataSecurity.grade')" min-width="105"
          ><template #default="{ row }">{{
            t(`dataSecurity.grades.${row.grade}`)
          }}</template></el-table-column
        >
        <el-table-column
          :label="t('dataSecurity.effectiveRule')"
          min-width="130"
          show-overflow-tooltip
          ><template #default="{ row }"
            >{{ ruleName(row.effectiveRule)
            }}<el-tag v-if="row.overrideRule" size="small" type="info">{{
              t('dataSecurity.overridden')
            }}</el-tag></template
          ></el-table-column
        >
        <el-table-column :label="t('dataSecurity.status')" min-width="100"
          ><template #default="{ row }"
            ><el-tag size="small" :type="row.status === 'active' ? 'success' : 'danger'">{{
              t(`dataSecurity.statuses.${row.status}`)
            }}</el-tag></template
          ></el-table-column
        >
        <el-table-column :label="t('dataSecurity.export')" min-width="100"
          ><template #default="{ row }">{{
            t(row.exportAllowed ? 'dataSecurity.allowed' : 'dataSecurity.blocked')
          }}</template></el-table-column
        >
        <el-table-column :label="t('common.actions')" :width="canManage ? 235 : 80" fixed="right"
          ><template #default="{ row }"
            ><el-button
              v-if="canManage"
              link
              type="primary"
              data-testid="field-edit"
              :disabled="saving"
              @click="editField(row as SensitiveField)"
              >{{ t('dataSecurity.setRule') }}</el-button
            ><el-button
              v-if="canManage && row.overrideRule"
              link
              data-testid="field-reset"
              :disabled="saving"
              @click="resetField(row as SensitiveField)"
              >{{ t('dataSecurity.reset') }}</el-button
            ><el-button
              link
              data-testid="field-preview"
              :disabled="!row.effectiveRule"
              @click="
                row.effectiveRule && openPreview(row.effectiveRule, ruleName(row.effectiveRule))
              "
              >{{ t('dataSecurity.preview') }}</el-button
            ></template
          ></el-table-column
        >
      </el-table>

      <el-dialog
        :model-value="!!editingField"
        :title="t('dataSecurity.setRule')"
        :width="overlaySize.dialogSm"
        :close-on-click-modal="false"
        :close-on-press-escape="!saving"
        :show-close="!saving"
        :before-close="
          (done: () => void) => {
            if (!saving) done()
          }
        "
        @close="editingField = null"
      >
        <ErrorAlert v-if="editError" :tip="editError" class="dialog-error" />
        <el-form label-position="top" :disabled="saving" @submit.prevent="saveField">
          <el-form-item :label="t('dataSecurity.path')"
            ><span class="field-path">{{ editingField?.path }}</span></el-form-item
          >
          <el-form-item :label="t('dataSecurity.rule')"
            ><el-select
              v-model="selectedRule"
              data-testid="field-rule"
              :aria-label="t('dataSecurity.rule')"
              filterable
              ><el-option
                v-for="rule in rules"
                :key="rule.code"
                :value="rule.code"
                :label="`${rule.name}（${rule.code}）`" /></el-select
          ></el-form-item>
        </el-form>
        <template #footer
          ><el-button :disabled="saving" @click="editingField = null">{{
            t('dataSecurity.cancel')
          }}</el-button
          ><el-button
            type="primary"
            :loading="saving"
            :disabled="!selectedRule"
            data-testid="field-save"
            @click="saveField"
            >{{ t('dataSecurity.save') }}</el-button
          ></template
        >
      </el-dialog>
    </template>

    <el-dialog
      :model-value="!!previewTarget"
      :title="t('dataSecurity.previewTitle')"
      :width="overlaySize.dialogSm"
      :close-on-click-modal="false"
      :close-on-press-escape="!previewBusy"
      :show-close="!previewBusy"
      :before-close="
        (done: () => void) => {
          if (!previewBusy) done()
        }
      "
      @close="previewTarget = null"
    >
      <el-form label-position="top" @submit.prevent="runPreview">
        <el-form-item :label="t('dataSecurity.rule')">{{ previewTarget?.label }}</el-form-item>
        <el-form-item :label="t('dataSecurity.sample')"
          ><el-input
            v-model="sample"
            :disabled="previewBusy"
            data-testid="preview-value"
            :aria-label="t('dataSecurity.sample')"
            :maxlength="1000"
            @input="clearPreview"
        /></el-form-item>
      </el-form>
      <ErrorAlert v-if="previewError" :tip="previewError" data-testid="preview-error" />
      <el-alert
        v-if="previewResult"
        :title="t('dataSecurity.result')"
        type="success"
        :closable="false"
        ><output data-testid="preview-result" class="preview-result">{{
          previewResult.value ?? '—'
        }}</output></el-alert
      >
      <template #footer
        ><el-button :disabled="previewBusy" @click="previewTarget = null">{{
          t('dataSecurity.close')
        }}</el-button
        ><el-button
          type="primary"
          :loading="previewBusy"
          :disabled="!sample"
          data-testid="preview-run"
          @click="runPreview"
          >{{ t('dataSecurity.preview') }}</el-button
        ></template
      >
    </el-dialog>
  </section>
</template>

<style scoped>
.dialog-error {
  margin-bottom: var(--forge-space-3);
}
.preview-result,
.field-path {
  overflow-wrap: anywhere;
}
.el-tag {
  margin-left: var(--forge-space-2);
}
</style>
