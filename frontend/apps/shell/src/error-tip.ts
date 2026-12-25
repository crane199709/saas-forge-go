import {
  createErrorTip,
  toErrorTip,
  wrapErrorTip,
  type ErrorTip,
  type ErrorTipMapper,
  type ErrorTranslate,
} from '@crane199709/ui'

export type { ErrorTip }

// SDK 在本地判定、没有服务端 userTip 的错误码，例如授权回调 state 不匹配时的 auth.failed。
const localKeys = ['auth.failed']

// 账号安全与任务运行错误码的前端文案（locales 的 errorCode 下），服务端没有给出 userTip 时使用（如经网关拦截的响应）。
const codeKeys = [
  'task.alreadyRunning',
  'task.tenantNotEligible',
  'auth.mfaExpired',
  'auth.mfaRequired',
  'mfa.notBound',
  'mfa.codeInvalid',
  'mfa.recoveryCodeInvalid',
  'mfa.bindingExpired',
  'password.tooShort',
  'password.tooLong',
  'password.tooCommon',
  'password.sameAsIdentifier',
  'password.currentInvalid',
  'password.resetExpired',
  'password.mfaRequired',
]

function shellErrorOptions(t: ErrorTranslate, extraCodeKeys?: readonly string[]) {
  return {
    t,
    codeKeys: extraCodeKeys ? [...codeKeys, ...extraCodeKeys] : codeKeys,
    localKeys,
    formatLocked: true,
    fallback: () => t('error.unknown'),
  }
}

/**
 * 优先展示服务端按语言翻译好的 userTip；SDK 本地错误、账号安全与任务运行错误码按 i18n key 翻译，
 * 网络故障、非信封响应等其余情况显示通用提示。
 */
export function errorTip(cause: unknown, t: ErrorTranslate): ErrorTip {
  return toErrorTip(cause, shellErrorOptions(t))
}

/** 生成面向共享异步/CRUD 原语的 Shell 错误映射函数，可按模块追加 errorCode 白名单。 */
export function createShellErrorTip(
  t: ErrorTranslate,
  extraCodeKeys?: readonly string[],
): ErrorTipMapper {
  return createErrorTip(shellErrorOptions(t, extraCodeKeys))
}

/** 格式化写后列表刷新失败提示，保留原始 traceId。 */
export function shellRefreshError(t: ErrorTranslate): (tip: ErrorTip) => ErrorTip {
  return (tip) => wrapErrorTip(tip, (reason) => t('result.savedRefreshFailed', { reason }))
}
