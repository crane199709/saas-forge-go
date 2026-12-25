import { defineComponent, h, type PropType } from 'vue'
import type { PageMeta } from '@crane199709/sdk'
import {
  canConfirmTask,
  isConfirmationExpired,
  renderActionLink,
  renderIoPagination,
  type IoTask,
} from './io-tasks'
import { useUiI18n } from './i18n'

export const IoTaskList = defineComponent({
  name: 'IoTaskList',
  props: {
    /** 当前服务的最近任务。 */
    tasks: { type: Array as PropType<IoTask[]>, required: true },
    /** 服务端分页元数据，保留全部方向的任务页。 */
    page: Object as PropType<PageMeta>,
    /** 当前页正在加载。 */
    loading: Boolean,
    /** 当前会话的 Membership，用于隐藏他人任务的确认入口。 */
    membershipId: String,
    /** 调用方提供确认接口时才允许确认。 */
    allowConfirm: Boolean,
    /** 正在执行其他提交或确认。 */
    busy: Boolean,
  },
  emits: {
    download: (_id: string) => true,
    confirm: (_id: string) => true,
    'page-change': (_number: number) => true,
  },
  setup(props, { emit }) {
    const { t } = useUiI18n()
    return () =>
      h('section', { 'aria-label': t('io.recent') }, [
        h('h4', t('io.recent')),
        props.tasks.length
          ? h(
              'ul',
              {
                style: {
                  listStyle: 'none',
                  margin: '0',
                  padding: '0',
                  display: 'grid',
                  gap: 'var(--forge-space-4)',
                },
              },
              props.tasks.map((task) => {
                const expired = isConfirmationExpired(task)
                const rowsKey =
                  task.status === 'AWAITING_CONFIRM' && !expired ? 'io.prospectiveRows' : 'io.rows'
                return h('li', { key: task.id }, [
                  h(
                    'div',
                    {
                      style: {
                        display: 'flex',
                        flexWrap: 'wrap',
                        alignItems: 'center',
                        gap: 'var(--forge-space-3)',
                      },
                    },
                    [
                      h(
                        'span',
                        `${t('io.' + task.type)} · ${t(expired ? 'io.expired' : 'io.' + task.status)} · ${t(rowsKey, { count: task.rowCount })}`,
                      ),
                      props.allowConfirm && canConfirmTask(task, props.membershipId)
                        ? renderActionLink(t('io.confirm'), () => emit('confirm', task.id), {
                            type: 'primary',
                            disabled: props.busy,
                          })
                        : null,
                      task.finishedAt && task.resultAvailable !== false
                        ? renderActionLink(
                            t(task.type === 'IMPORT' ? 'io.errorReport' : 'io.download'),
                            () => emit('download', task.id),
                          )
                        : null,
                    ],
                  ),
                  !expired && task.failureReason
                    ? h(
                        'p',
                        {
                          role: 'status',
                          style: { margin: 'var(--forge-space-2) 0 0', overflowWrap: 'anywhere' },
                        },
                        task.failureReason,
                      )
                    : null,
                ])
              }),
            )
          : h('p', t('io.empty')),
        renderIoPagination(props.page, props.loading, (number) => emit('page-change', number)),
      ])
  },
})
