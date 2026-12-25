import { defineComponent, h, ref, type PropType } from 'vue'
import { ElTable, ElTableColumn, ElTag } from 'element-plus'
import { ImportRollbackDialog } from './ImportRollbackDialog'
import {
  canConfirmTask,
  renderActionLink,
  renderIoDialog,
  renderIoPagination,
  useIoTasks,
  type ImportRollbackApi,
  type IoTask,
  type IoTaskApi,
} from './io-tasks'
import { useUiI18n } from './i18n'
import { overlaySize } from './theme'
import { formatDateTime } from './format'

/** 本人导入历史；执行入口由业务方独立权限控制，快照不可用原因保持可见。 */
export const ImportHistoryDialog = defineComponent({
  name: 'ImportHistoryDialog',
  props: {
    /** 对话框开关。 */
    modelValue: { type: Boolean, required: true },
    /** 当前服务的本人导入任务分页入口。 */
    tasks: { type: Object as PropType<IoTaskApi>, required: true },
    /** 当前会话成员，用于确认和回滚入口归属校验。 */
    membershipId: { type: String, required: true },
    /** 可选的导入确认入口，调用方按持久化模型选择地址。 */
    confirm: Function as PropType<(taskId: string) => Promise<IoTask>>,
    /** 具备独立回滚权限时才提供两阶段接口。 */
    rollback: Object as PropType<ImportRollbackApi>,
    /** 调用方按业务模型提供用户文案，未知模型不显示内部类名。 */
    modelLabel: { type: Function as PropType<(model?: string) => string>, required: true },
  },
  emits: { 'update:modelValue': (_value: boolean) => true, completed: () => true },
  setup(props, { emit }) {
    const { t } = useUiI18n()
    const selected = ref('')
    const state = useIoTasks({
      api: () => props.tasks,
      type: 'IMPORT',
      fallback: () => t('io.failed'),
      open: () => props.modelValue,
      onDone: () => emit('completed'),
    })

    const isSnapshotExpired = (task: IoTask) =>
      !!task.snapshotExpiresAt && Date.parse(task.snapshotExpiresAt) <= Date.now()
    const unavailable = (reasonKey: string) =>
      `${t('rollback.unavailable')}：${t(`rollback.reason.${reasonKey}`)}`
    const rollbackState = (task: IoTask) => {
      if (task.rollbackStatus && task.rollbackStatus !== 'NONE') {
        return t(`rollback.${task.rollbackStatus}`)
      }
      if (task.status !== 'SUCCEEDED') return unavailable('TASK_NOT_SUCCEEDED')
      if (!task.snapshotCount) return unavailable('NO_SNAPSHOTS')
      if (isSnapshotExpired(task)) return unavailable('SNAPSHOT_EXPIRED')
      return t(
        task.snapshotAvailable ? 'rollback.available' : 'rollback.reason.SNAPSHOT_UNAVAILABLE',
      )
    }
    const note = (text: string) => h('p', { style: { margin: 'var(--forge-space-2) 0 0' } }, text)
    const statusType = (status: IoTask['status']) =>
      status === 'SUCCEEDED' ? 'success' : status === 'FAILED' ? 'danger' : 'info'
    const col = (colProps: Record<string, unknown>, render?: (row: IoTask) => unknown) =>
      h(
        ElTableColumn,
        colProps,
        render ? { default: ({ row }: { row: IoTask }) => render(row) } : undefined,
      )

    return () => [
      renderIoDialog({
        modelValue: props.modelValue,
        title: t('rollback.history'),
        width: overlaySize.dialogLg,
        error: state.error.value,
        onUpdate: (value) => emit('update:modelValue', value),
        body: () => [
          h(
            ElTable,
            { data: state.recent.value, emptyText: t('io.empty'), style: { width: '100%' } },
            () => [
              col(
                { label: t('rollback.task'), minWidth: 160, showOverflowTooltip: true },
                (r) => r.id,
              ),
              col({ label: t('rollback.mode'), minWidth: 100 }, (r) =>
                props.modelLabel(r.importModel),
              ),
              col({ label: t('rollback.status'), minWidth: 100 }, (r) =>
                h(ElTag, { type: statusType(r.status) }, () => t(`io.${r.status}`)),
              ),
              col({ label: t('rollback.rows'), minWidth: 65, align: 'right', prop: 'rowCount' }),
              col({ label: t('rollback.rollbackStatus'), minWidth: 200 }, (r) =>
                h('div', [
                  h('span', rollbackState(r)),
                  r.rollbackStatus &&
                  r.rollbackStatus !== 'NONE' &&
                  r.rollbackStatus !== 'SUCCEEDED' &&
                  isSnapshotExpired(r)
                    ? note(unavailable('SNAPSHOT_EXPIRED'))
                    : null,
                  r.rollbackAttempts
                    ? note(
                        t('rollback.counts', {
                          restoredCount: r.restoredCount ?? 0,
                          skippedCount: r.skippedCount ?? 0,
                          failedCount: r.failedCount ?? 0,
                        }),
                      )
                    : null,
                  !props.rollback && r.snapshotAvailable ? note(t('rollback.noPermission')) : null,
                ]),
              ),
              col({ label: t('rollback.deadline'), minWidth: 175 }, (r) =>
                formatDateTime(r.snapshotExpiresAt),
              ),
              col({ label: t('rollback.actions'), width: 110, fixed: 'right' }, (r) => [
                props.confirm && canConfirmTask(r, props.membershipId)
                  ? renderActionLink(
                      t('io.confirm'),
                      () => state.runTask(() => props.confirm!(r.id), true),
                      { type: 'primary', disabled: state.busy.value },
                    )
                  : null,
                props.rollback &&
                r.status === 'SUCCEEDED' &&
                r.membershipId === props.membershipId &&
                r.snapshotAvailable
                  ? renderActionLink(
                      t('rollback.title'),
                      () => {
                        selected.value = r.id
                      },
                      { type: 'primary' },
                    )
                  : null,
              ]),
            ],
          ),
          renderIoPagination(state.page.value, state.loading.value, state.refresh),
        ],
      }),
      props.rollback
        ? h(ImportRollbackDialog, {
            modelValue: !!selected.value,
            taskId: selected.value,
            api: props.rollback,
            'onUpdate:modelValue': (open: boolean) => {
              if (!open) selected.value = ''
            },
            onCompleted: () => {
              void state.refresh()
              emit('completed')
            },
          })
        : null,
    ]
  },
})
