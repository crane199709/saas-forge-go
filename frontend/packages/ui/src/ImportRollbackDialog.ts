import { ApiError } from '@crane199709/sdk'
import { computed, defineComponent, h, ref, watch, type PropType } from 'vue'
import { ElAlert, ElButton, ElCheckbox, ElTable, ElTableColumn, ElTag } from 'element-plus'
import { toErrorTip, useAsyncAction, useLatestRequest } from './async'
import { formatDateTime } from './format'
import { useUiI18n } from './i18n'
import {
  renderIoDialog,
  type ImportRollbackApi,
  type ImportRollbackPreview,
  type ImportRollbackResult,
} from './io-tasks'
import { overlaySize } from './theme'

/** 先读取冲突报告，管理员明确确认后仅恢复被覆盖的字段。 */
export const ImportRollbackDialog = defineComponent({
  name: 'ImportRollbackDialog',
  props: {
    /** 对话框开关。 */
    modelValue: { type: Boolean, required: true },
    /** 本次预览与执行的本人导入任务。 */
    taskId: { type: String, required: true },
    /** 已绑定业务服务与独立回滚权限的HTTP边界。 */
    api: { type: Object as PropType<ImportRollbackApi>, required: true },
  },
  emits: {
    'update:modelValue': (_value: boolean) => true,
    completed: (_result: ImportRollbackResult) => true,
  },
  setup(props, { emit }) {
    const { t, te } = useUiI18n()
    const fallback = () => t('io.failed')
    const previewReq = useLatestRequest<ImportRollbackPreview>({ fallback })
    const execAction = useAsyncAction({
      mapError: (cause) =>
        cause instanceof ApiError &&
        (cause.code === 'io.rollbackConflicts' || cause.code === 'io.rollbackUnavailable')
          ? { message: t('rollback.changed'), traceId: cause.traceId }
          : toErrorTip(cause, { fallback }),
    })
    const result = ref<ImportRollbackResult>()
    const skip = ref(false)
    const busy = computed(() => previewReq.loading.value || execAction.busy.value)
    const error = computed(
      () => execAction.error.value?.message || previewReq.error.value?.message || '',
    )

    const reason = (code?: string | null) =>
      t(
        code && te(`rollback.reason.${code}`)
          ? `rollback.reason.${code}`
          : 'rollback.reason.SNAPSHOT_UNAVAILABLE',
      )

    async function load() {
      skip.value = false
      previewReq.data.value = null
      execAction.clearError()
      await previewReq.run(() => props.api.preview(props.taskId))
    }

    watch(
      () => [props.modelValue, props.taskId] as const,
      ([open]) => {
        previewReq.cancel()
        execAction.clearError()
        result.value = undefined
        if (open) void load()
      },
      { immediate: true },
    )

    async function execute() {
      const current = previewReq.data.value
      const targetTaskId = props.taskId
      if (busy.value || !current?.available || (current.blocked && !skip.value)) return
      const outcome = await execAction.run(async () => {
        const res = await props.api.execute(targetTaskId, skip.value)
        result.value = res
        emit('completed', res)
        if (res.failedCount > 0 || res.skippedCount > 0) await load()
      })
      if (!outcome.ok && !outcome.skipped && props.modelValue && props.taskId === targetTaskId) {
        // 执行会重新检查；409 后重取报告，避免沿用过时的预览继续恢复，同时保留本次冲突提示。
        await load()
        if (props.modelValue && props.taskId === targetTaskId) {
          execAction.error.value = outcome.error
        }
      }
    }

    return () => {
      const preview = previewReq.data.value
      return renderIoDialog({
        modelValue: props.modelValue,
        title: t('rollback.title'),
        width: overlaySize.dialogLg,
        locked: busy.value,
        error: error.value,
        onUpdate: (value) => emit('update:modelValue', value),
        beforeError: () =>
          h(ElAlert, { title: t('rollback.impact'), type: 'warning', closable: false }),
        body: () => [
          busy.value && !preview ? h('p', { role: 'status' }, t('rollback.loading')) : null,
          result.value
            ? h('p', { role: 'status', 'data-testid': 'rollback-result' }, [
                h(
                  ElTag,
                  { type: result.value.status === 'SUCCEEDED' ? 'success' : 'warning' },
                  () => t(`rollback.${result.value!.status}`),
                ),
                ' ' + t('rollback.counts', { ...result.value }),
              ])
            : null,
          preview && result.value?.status !== 'SUCCEEDED'
            ? h('div', [
                h(
                  'p',
                  { style: { overflowWrap: 'anywhere' } },
                  `${t('rollback.task')}: ${props.taskId}`,
                ),
                h('p', `${t('rollback.deadline')}: ${formatDateTime(preview.snapshotExpiresAt)}`),
                !preview.available
                  ? h(ElAlert, {
                      type: 'info',
                      closable: false,
                      title: `${t('rollback.unavailable')}：${reason(preview.unavailableReason)}`,
                    })
                  : [
                      h(
                        'p',
                        { 'data-testid': 'rollback-summary' },
                        t('rollback.preview', { ...preview }),
                      ),
                      preview.conflictCount > 0
                        ? h(
                            ElTable,
                            {
                              data: preview.conflicts,
                              maxHeight: 280,
                              style: { width: '100%' },
                            },
                            () => [
                              h(ElTableColumn, {
                                prop: 'recordId',
                                label: t('rollback.record'),
                                minWidth: 240,
                                showOverflowTooltip: true,
                              }),
                              h(
                                ElTableColumn,
                                { label: t('rollback.conflictReason'), minWidth: 260 },
                                {
                                  default: ({ row }: { row: { reason: string } }) =>
                                    reason(row.reason),
                                },
                              ),
                            ],
                          )
                        : null,
                      preview.blocked
                        ? h(
                            ElCheckbox,
                            {
                              modelValue: skip.value,
                              disabled: busy.value,
                              style: {
                                marginTop: 'var(--forge-space-4)',
                                whiteSpace: 'normal',
                                height: 'auto',
                              },
                              'onUpdate:modelValue': (value: string | number | boolean) => {
                                skip.value = value === true
                              },
                            },
                            () => t('rollback.skip'),
                          )
                        : null,
                    ],
              ])
            : null,
        ],
        footer: () => [
          h(
            ElButton,
            { disabled: busy.value, onClick: () => emit('update:modelValue', false) },
            () => t('rollback.close'),
          ),
          !preview && !busy.value
            ? h(ElButton, { onClick: load }, () => t('rollback.reload'))
            : null,
          preview?.available && result.value?.status !== 'SUCCEEDED'
            ? h(
                ElButton,
                {
                  type: 'primary',
                  loading: busy.value,
                  disabled: busy.value || (preview.blocked && !skip.value),
                  onClick: execute,
                },
                () => t(result.value ? 'rollback.retry' : 'rollback.confirm'),
              )
            : null,
        ],
      })
    }
  },
})
