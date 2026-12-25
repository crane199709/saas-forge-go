import { ApiError } from '@crane199709/sdk'
import { getCurrentScope, onScopeDispose, ref, shallowRef, type Ref, type ShallowRef } from 'vue'
import type { ErrorTip } from './ErrorAlert'
import { useUiI18n } from './i18n'

/** 将未知异常映射为界面可展示的错误提示（含可选 traceId）。 */
export type ErrorTipMapper = (cause: unknown) => ErrorTip

/** 错误文案翻译函数签名（兼容 vue-i18n 的 `t`）。 */
export type ErrorTranslate = (key: string, named?: Record<string, unknown>) => string

/** `toErrorTip` / `createErrorTip` 的配置。 */
export interface ErrorTipOptions {
  /** 无服务端 `userTip` 且未命中翻译表时的兜底文案。 */
  fallback?: string | (() => string)
  /** 本地化翻译函数；传入后可按 `codeKeys`、`localKeys` 与 `auth.locked` 规则翻译。 */
  t?: ErrorTranslate
  /** 服务端未返回 `userTip` 时按 `errorCode.<code>` 翻译的错误码白名单。 */
  codeKeys?: readonly string[]
  /** SDK 本地错误（`Error.message`）按原键翻译的白名单，如 `['auth.failed']`。 */
  localKeys?: readonly string[]
  /** 是否对 `auth.locked` 按 `Retry-After` 换算分钟并翻译 `errorCode.auth.lockedFor` / `errorCode.auth.locked`。 */
  formatLocked?: boolean
}

/** 异步状态原语的共享配置。 */
export interface AsyncStateOptions {
  /** 自定义错误映射；缺省时使用 `toErrorTip`。 */
  mapError?: ErrorTipMapper
  /** 未提供 `mapError` 时的兜底文案。 */
  fallback?: string | (() => string)
}

/** `useAsyncAction` 执行结果：区分成功、防重跳过与失败。 */
export type AsyncActionResult<T> =
  { ok: true; value: T } | { ok: false; skipped: boolean; error: ErrorTip | null }

/** `useLatestRequest` 执行结果：区分成功、过期丢弃与失败。 */
export type LatestRequestResult<T> =
  { ok: true; value: T } | { ok: false; stale: boolean; error: ErrorTip | null }

const DEFAULT_FALLBACK = '请求失败，请稍后重试'

/**
 * 统一映射服务端与本地错误：优先使用 `ApiError.userTip` 并保留 `traceId`，
 * 可选支持 `auth.locked` 的剩余分钟换算、错误码白名单与本地错误键翻译。
 */
export function toErrorTip(cause: unknown, options?: ErrorTipOptions | string): ErrorTip {
  const config: ErrorTipOptions =
    typeof options === 'string' ? { fallback: options } : (options ?? {})
  const traceId = cause instanceof ApiError ? cause.traceId : undefined
  const t = config.t
  if (cause instanceof ApiError) {
    if (config.formatLocked && t && cause.code === 'auth.locked') {
      if (cause.retryAfter !== undefined) {
        const minutes = Math.max(1, Math.ceil(cause.retryAfter / 60))
        return { message: t('errorCode.auth.lockedFor', { minutes }), traceId }
      }
      return { message: cause.userTip ?? t('errorCode.auth.locked'), traceId }
    }
    if (cause.userTip) return { message: cause.userTip, traceId }
    if (t && config.codeKeys?.includes(cause.code)) {
      return { message: t(`errorCode.${cause.code}`), traceId }
    }
  }
  if (t && cause instanceof Error && config.localKeys?.includes(cause.message)) {
    return { message: t(cause.message), traceId }
  }
  const fallback = config.fallback
  const message = typeof fallback === 'function' ? fallback() : (fallback ?? DEFAULT_FALLBACK)
  return { message, traceId }
}

/** 按固定配置创建错误映射函数，便于在多个面板或组合式函数间复用。 */
export function createErrorTip(options?: ErrorTipOptions | string): ErrorTipMapper {
  return (cause) => toErrorTip(cause, options)
}

/** 改写错误文案（如附加场景前缀）同时保留原始 `traceId`。 */
export function wrapErrorTip(tip: ErrorTip, format: (reason: string) => string): ErrorTip {
  return { ...tip, message: format(tip.message) }
}

/** 在当前组件或独立测试环境中解析默认的错误映射函数。 */
export function resolveErrorMapper(options?: AsyncStateOptions): ErrorTipMapper {
  if (options?.mapError) return options.mapError
  if (options?.fallback !== undefined) return createErrorTip({ fallback: options.fallback })
  try {
    const { t } = useUiI18n()
    return createErrorTip({ fallback: () => t('error.unknown') })
  } catch {
    return createErrorTip({ fallback: DEFAULT_FALLBACK })
  }
}

function trackScopeActive(): () => boolean {
  let active = true
  if (getCurrentScope()) {
    onScopeDispose(() => {
      active = false
    })
  }
  return () => active
}

/**
 * 写操作 / 表单提交异步状态：提供单飞防重提交（`busy` 为 true 时直接跳过）、
 * 错误提示映射（含 `traceId`）以及作用域销毁后的晚到结果忽略。
 */
export function useAsyncAction(options?: AsyncStateOptions) {
  const busy: Ref<boolean> = ref(false)
  const error: Ref<ErrorTip | null> = ref(null)
  const mapError = resolveErrorMapper(options)
  const isActive = trackScopeActive()

  async function run<T = void>(action: () => Promise<T>): Promise<AsyncActionResult<T>> {
    if (busy.value || !isActive()) return { ok: false, skipped: true, error: null }
    busy.value = true
    error.value = null
    try {
      const value = await action()
      if (!isActive()) return { ok: false, skipped: true, error: null }
      return { ok: true, value }
    } catch (cause) {
      if (!isActive()) return { ok: false, skipped: true, error: null }
      const tip = mapError(cause)
      error.value = tip
      return { ok: false, skipped: false, error: tip }
    } finally {
      if (isActive()) busy.value = false
    }
  }

  function clearError() {
    error.value = null
  }

  return { busy, error, run, clearError }
}

/**
 * 读操作 / 查询异步状态：提供加载态与竞态丢弃（仅采纳最新一次发出的请求，
 * 过期响应与错误一律丢弃且不提前关闭 `loading`），支持主动 `cancel()` 与作用域卸载自动作废。
 */
export function useLatestRequest<T>(options?: AsyncStateOptions & { initialData?: T }) {
  const data: ShallowRef<T | null> = shallowRef((options?.initialData ?? null) as T | null)
  const loading: Ref<boolean> = ref(false)
  const error: Ref<ErrorTip | null> = ref(null)
  const mapError = resolveErrorMapper(options)
  let generation = 0
  let disposed = false

  if (getCurrentScope()) {
    onScopeDispose(() => {
      disposed = true
      generation += 1
    })
  }

  async function run<R extends T = T>(loader: () => Promise<R>): Promise<LatestRequestResult<R>> {
    if (disposed) return { ok: false, stale: true, error: null }
    const ticket = ++generation
    loading.value = true
    error.value = null
    try {
      const value = await loader()
      if (disposed || ticket !== generation) return { ok: false, stale: true, error: null }
      data.value = value
      return { ok: true, value }
    } catch (cause) {
      if (disposed || ticket !== generation) return { ok: false, stale: true, error: null }
      const tip = mapError(cause)
      error.value = tip
      return { ok: false, stale: false, error: tip }
    } finally {
      if (!disposed && ticket === generation) loading.value = false
    }
  }

  function cancel() {
    generation += 1
    loading.value = false
  }

  function clearError() {
    error.value = null
  }

  return { data, loading, error, run, cancel, clearError }
}
