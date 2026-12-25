import { computed, ref, type ComputedRef, type Ref } from 'vue'
import type { ErrorTip } from './ErrorAlert'
import {
  resolveErrorMapper,
  useAsyncAction,
  useLatestRequest,
  wrapErrorTip,
  type AsyncStateOptions,
} from './async'
import { useUiI18n } from './i18n'

/** `useCrudPanel` 保存回调的上下文。 */
export interface CrudSubmitContext<TRow, TDraft> {
  /** 当前正在编辑的记录；新建时为 `null`。 */
  editing: TRow | null
  /** 当前表单草稿快照。 */
  draft: TDraft
}

/** `useCrudPanel` 的配置项，覆盖列表加载、抽屉/弹窗编辑、提交防重与写后刷新失败隔离。 */
export interface CrudPanelOptions<
  TRow,
  TDraft,
  TList = TRow[],
  TQuery = void,
> extends AsyncStateOptions {
  /** 列表数据的初始值工厂（数组列表如 `() => []`，分页列表如 `() => null`）。 */
  initialData?: () => TList
  /** 列表加载函数；由父组件托管列表的面板可省略。 */
  load?: (query?: TQuery) => Promise<TList>
  /** 新建时生成空白表单草稿。 */
  createDraft: () => TDraft
  /** 编辑时由列表行构造表单草稿。 */
  toDraft: (row: TRow) => TDraft
  /** 打开抽屉/弹窗前需要拉取前置数据（如权限目录）时传入；失败时不打开弹窗。 */
  beforeOpen?: (row: TRow | null) => Promise<void>
  /** 默认保存处理器；也可在调用 `submit(handler)` 时按次传入。 */
  save?: (context: CrudSubmitContext<TRow, TDraft>) => Promise<unknown>
  /** 列表成功加载后回调（如向父级同步选项列表）。 */
  onLoaded?: (data: TList) => void
  /** 写操作（保存或行操作）成功后回调（如触发父组件刷新）。 */
  onMutated?: () => void
  /** 写后刷新失败时的提示格式化；缺省时使用内置「保存已成功，但刷新列表失败」文案并保留 traceId。 */
  formatRefreshError?: (tip: ErrorTip) => ErrorTip
}

/** 行级辅助操作的选项。 */
export interface CrudActionOptions {
  /** 成功后是否刷新列表（默认 `true`，仅在提供 `load` 时生效）。 */
  refresh?: boolean
  /** 刷新失败时是否隔离至 `refreshError`（默认 `false`，失败计入 `loadError`）。 */
  isolateRefreshError?: boolean
}

function resolveRefreshFormatter(
  custom?: (tip: ErrorTip) => ErrorTip,
): (tip: ErrorTip) => ErrorTip {
  if (custom) return custom
  try {
    const { t } = useUiI18n()
    return (tip) => wrapErrorTip(tip, (reason) => t('result.savedRefreshFailed', { reason }))
  } catch {
    return (tip) => tip
  }
}

/**
 * 标准 CRUD 列表 + 抽屉/弹窗组合式原语：
 * - 列表加载与打开前置读取内置竞态丢弃（仅采纳最新请求）；
 * - 保存与行操作共用单飞锁防止重复提交；
 * - 写入失败保留抽屉与草稿并在表单内展示含 `traceId` 的错误；
 * - 写入成功立即关闭抽屉，随后刷新列表若失败则隔离到 `refreshError`，`retryRefresh()` 只重读列表不重放写入。
 */
export function useCrudPanel<TRow, TDraft, TList = TRow[], TQuery = void>(
  options: CrudPanelOptions<TRow, TDraft, TList, TQuery>,
) {
  const mapError = resolveErrorMapper(options)
  const formatRefresh = resolveRefreshFormatter(options.formatRefreshError)

  const listReq = useLatestRequest<TList>({ mapError })
  const openReq = useLatestRequest<void>({ mapError })
  const mutation = useAsyncAction({ mapError })

  const data = ref(options.initialData ? options.initialData() : (null as TList)) as Ref<TList>
  const loadError: Ref<ErrorTip | null> = ref(null)
  const refreshError: Ref<ErrorTip | null> = ref(null)
  const open: Ref<boolean> = ref(false)
  const editing = ref<TRow | null>(null) as Ref<TRow | null>
  const draft = ref(options.createDraft()) as Ref<TDraft>
  const submitError: Ref<ErrorTip | null> = ref(null)

  const loading: ComputedRef<boolean> = computed(
    () => listReq.loading.value || openReq.loading.value,
  )
  const submitting: ComputedRef<boolean> = computed(() => mutation.busy.value)
  const busy: ComputedRef<boolean> = computed(() => loading.value || submitting.value)

  let lastQuery: TQuery | undefined

  async function runList(query: TQuery | undefined, isolateError: boolean): Promise<boolean> {
    if (!options.load) return false
    const loader = options.load
    refreshError.value = null
    if (!isolateError) loadError.value = null
    const result = await listReq.run(() => loader(query))
    if (!result.ok) {
      if (!result.stale && result.error) {
        if (isolateError) refreshError.value = formatRefresh(result.error)
        else loadError.value = result.error
      }
      return false
    }
    data.value = result.value
    loadError.value = null
    refreshError.value = null
    options.onLoaded?.(result.value)
    return true
  }

  /** 加载列表；并发调用自动丢弃过期响应。 */
  function load(query?: TQuery): Promise<boolean> {
    lastQuery = query
    return runList(query, false)
  }

  /** 打开新建（`row = null`）或编辑抽屉/弹窗；若配置 `beforeOpen`，先完成前置加载再打开。 */
  async function openEditor(row: TRow | null = null): Promise<boolean> {
    if (mutation.busy.value) return false
    submitError.value = null
    loadError.value = null
    if (options.beforeOpen) {
      const pre = await openReq.run(() => options.beforeOpen!(row))
      if (!pre.ok) {
        if (!pre.stale && pre.error) loadError.value = pre.error
        return false
      }
    }
    editing.value = row
    draft.value = row ? options.toDraft(row) : options.createDraft()
    open.value = true
    return true
  }

  /** 关闭抽屉/弹窗；提交进行中默认阻止关闭，除非显式传 `force = true`。 */
  function closeEditor(force = false): void {
    if (!force && mutation.busy.value) return
    openReq.cancel()
    open.value = false
    submitError.value = null
  }

  /** 提交表单（新建或编辑）：防重提交，成功后关闭抽屉并隔离写后刷新失败。 */
  async function submit(
    handler?: (context: CrudSubmitContext<TRow, TDraft>) => Promise<unknown>,
  ): Promise<boolean> {
    const save = handler ?? options.save
    if (!save || mutation.busy.value) return false
    submitError.value = null
    const result = await mutation.run(() => save({ editing: editing.value, draft: draft.value }))
    if (!result.ok) {
      if (!result.skipped) submitError.value = result.error
      return false
    }
    open.value = false
    submitError.value = null
    options.onMutated?.()
    if (options.load) await runList(lastQuery, true)
    return true
  }

  /** 仅重试写后列表刷新，绝不重新触发写入。 */
  async function retryRefresh(): Promise<boolean> {
    if (loading.value || submitting.value || !options.load) return false
    return runList(lastQuery, true)
  }

  /** 执行行级写操作（如删除、启停用），与保存共用单飞防重锁。 */
  async function runAction(
    action: () => Promise<unknown>,
    actionOptions?: CrudActionOptions,
  ): Promise<boolean> {
    if (mutation.busy.value) return false
    if (open.value) submitError.value = null
    else loadError.value = null
    const result = await mutation.run(action)
    if (!result.ok) {
      if (!result.skipped) {
        if (open.value) submitError.value = result.error
        else loadError.value = result.error
      }
      return false
    }
    options.onMutated?.()
    if (actionOptions?.refresh !== false && options.load) {
      await runList(lastQuery, actionOptions?.isolateRefreshError ?? false)
    }
    return true
  }

  return {
    data,
    loading,
    submitting,
    busy,
    loadError,
    refreshError,
    submitError,
    open,
    editing,
    draft,
    load,
    openEditor,
    closeEditor,
    submit,
    retryRefresh,
    runAction,
  }
}
