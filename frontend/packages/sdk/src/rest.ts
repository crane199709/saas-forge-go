import createClient, {
  type Client,
  type ClientOptions,
  type ClientPathsWithMethod,
  type FetchResponse,
  type MaybeOptionalInit,
} from 'openapi-fetch'
import {
  ApiError,
  readRetryAfter,
  readTraceId,
  type FieldError,
  type ProblemDetails,
  type ProblemFieldError,
} from './api'
import type { paths as ForgeApiPaths } from './generated/openapi'

type HttpMethod = 'get' | 'put' | 'post' | 'delete' | 'options' | 'head' | 'patch' | 'trace'
type MediaType = `${string}/${string}`

type RequiredKeysOf<T> = {
  [K in keyof T]-?: {} extends Pick<T, K> ? never : K
}[keyof T]

type InitParam<Init> =
  RequiredKeysOf<Init> extends never
    ? [(Init & { [key: string]: unknown })?]
    : [Init & { [key: string]: unknown }]

type ResponseData<T extends Record<string | number, any>, Options> = NonNullable<
  Extract<FetchResponse<T, Options, MediaType>, { data: unknown }>
>['data']

/** 统一 REST 请求的成功结果：直接返回解包后的资源数据、原始响应与响应头 `X-Trace-Id`。 */
export interface ApiCallResult<T> {
  data: T
  response: Response
  traceId?: string
}

type ApiClientMethod<Paths extends Record<string, any>, Method extends HttpMethod> = <
  Path extends ClientPathsWithMethod<Client<Paths>, Method>,
  Init extends MaybeOptionalInit<Paths[Path], Method>,
>(
  url: Path,
  ...init: InitParam<Init>
) => Promise<ApiCallResult<ResponseData<Paths[Path][Method], Init>>>

/** OpenAPI 3.1 驱动的强类型 REST 客户端。 */
export interface ApiClient<Paths extends Record<string, any>> {
  /** 底层 `openapi-fetch` 实例，用于注册自定义中间件或流式读取。 */
  readonly raw: Client<Paths>
  GET: ApiClientMethod<Paths, 'get'>
  POST: ApiClientMethod<Paths, 'post'>
  PUT: ApiClientMethod<Paths, 'put'>
  PATCH: ApiClientMethod<Paths, 'patch'>
  DELETE: ApiClientMethod<Paths, 'delete'>
  HEAD: ApiClientMethod<Paths, 'head'>
  OPTIONS: ApiClientMethod<Paths, 'options'>
}

/** 创建 OpenAPI 3.1 客户端的配置项。 */
export interface ApiClientOptions extends ClientOptions {
  /** 提供当前有效的 Bearer Access Token；仅向与 `baseUrl`（或当前页面）同源的请求自动注入。 */
  getAccessToken?: () => string | undefined
}

function nonEmpty(value: unknown): string | undefined {
  if (typeof value !== 'string') return undefined
  const trimmed = value.trim()
  return trimmed ? trimmed : undefined
}

function isProblemObject(value: unknown): value is ProblemDetails {
  if (typeof value !== 'object' || value === null || Array.isArray(value)) return false
  const candidate = value as Record<string, unknown>
  return (
    nonEmpty(candidate.code) !== undefined ||
    nonEmpty(candidate.title) !== undefined ||
    nonEmpty(candidate.detail) !== undefined
  )
}

function isValidHttpStatus(value: unknown): value is number {
  return typeof value === 'number' && Number.isInteger(value) && value >= 100 && value <= 599
}

function normalizeFieldErrors(raw: unknown): FieldError[] | undefined {
  if (!Array.isArray(raw)) return undefined
  const items: FieldError[] = []
  for (const entry of raw) {
    if (typeof entry !== 'object' || entry === null) continue
    const item = entry as Partial<ProblemFieldError>
    const field = nonEmpty(item.field)
    const code = nonEmpty(item.code)
    if (!field || !code) continue
    items.push({ field, code, userTip: nonEmpty(item.user_tip) ?? '' })
  }
  return items.length > 0 ? items : undefined
}

/** 将已解析的错误体与响应头转换为统一的 `ApiError`（支持扩展 RFC 9457 Problem Details 与非 JSON 兜底）。 */
export function toProblemApiError(body: unknown, response: Response): ApiError {
  const headerTraceId = readTraceId(response)
  const retryAfter = readRetryAfter(response)

  if (isProblemObject(body)) {
    const code = nonEmpty(body.code) ?? 'system.error'
    // RFC 9457 §3.1.2：HTTP 响应行状态码为权威值，仅在其缺失（如 0）时参考响应体中的有效状态码。
    const httpStatus = isValidHttpStatus(response.status)
      ? response.status
      : isValidHttpStatus(body.status)
        ? body.status
        : response.status

    return new ApiError(
      {
        code,
        httpStatus,
        userTip: nonEmpty(body.user_tip),
        traceId: nonEmpty(body.trace_id) ?? headerTraceId,
        errors: normalizeFieldErrors(body.errors),
        type: nonEmpty(body.type),
        title: nonEmpty(body.title),
        detail: nonEmpty(body.detail),
        instance: nonEmpty(body.instance),
      },
      retryAfter,
    )
  }

  return new ApiError(
    {
      code: 'system.error',
      httpStatus: response.status,
      errorMessage: nonEmpty(body) ?? nonEmpty(response.statusText),
      traceId: headerTraceId,
    },
    retryAfter,
  )
}

/** 从原始非 2xx `Response` 中读取并解包扩展 RFC 9457 Problem Details 为 `ApiError`。 */
export async function parseProblemDetails(response: Response): Promise<ApiError> {
  let body: unknown
  try {
    const raw = await response.text()
    if (raw) {
      try {
        body = JSON.parse(raw)
      } catch {
        body = raw
      }
    }
  } catch {
    body = undefined
  }
  return toProblemApiError(body, response)
}

function resolveAllowedOrigin(baseUrl: string): string | undefined {
  const pageOrigin =
    typeof globalThis.location === 'object' ? globalThis.location.origin : undefined
  try {
    return new URL(baseUrl, pageOrigin).origin
  } catch {
    return pageOrigin
  }
}

function assertAllowedTokenOrigin(requestUrl: string, allowedOrigin: string | undefined): void {
  if (!allowedOrigin) return
  let targetOrigin: string
  try {
    targetOrigin = new URL(requestUrl, allowedOrigin).origin
  } catch {
    throw new Error('auth.invalidPath')
  }
  if (targetOrigin !== allowedOrigin) {
    throw new Error('auth.invalidPath')
  }
}

/**
 * 基于 OpenAPI 3.1 生成的 `paths` 类型创建统一 REST 客户端：
 * - 直出资源 JSON 与 `204 No Content` 响应
 * - 统一提取响应头 `X-Trace-Id`
 * - 非 2xx 响应自动解包扩展 RFC 9457 Problem Details 并抛出 `ApiError`
 */
export function createApiClient<Paths extends Record<string, any>>(
  options: ApiClientOptions = {},
): ApiClient<Paths> {
  const { getAccessToken, baseUrl = '/api', ...clientOptions } = options
  const allowedOrigin = resolveAllowedOrigin(baseUrl)
  const raw = createClient<Paths>({
    baseUrl,
    credentials: 'omit',
    redirect: 'error',
    ...clientOptions,
  })

  if (getAccessToken) {
    raw.use({
      onRequest({ request }) {
        assertAllowedTokenOrigin(request.url, allowedOrigin)
        if (!request.headers.has('Authorization')) {
          const token = getAccessToken()
          if (token) request.headers.set('Authorization', `Bearer ${token}`)
        }
        return request
      },
    })
  }

  function wrap<Method extends HttpMethod>(method: Method): ApiClientMethod<Paths, Method> {
    return (async (url: string, init?: unknown) => {
      const outcome = await (raw.request as Function)(method, url, init)
      const response = outcome.response as Response
      if (!response.ok) {
        throw toProblemApiError(outcome.error, response)
      }
      return {
        data: outcome.data,
        response,
        traceId: readTraceId(response),
      }
    }) as ApiClientMethod<Paths, Method>
  }

  return {
    raw,
    GET: wrap('get'),
    POST: wrap('post'),
    PUT: wrap('put'),
    PATCH: wrap('patch'),
    DELETE: wrap('delete'),
    HEAD: wrap('head'),
    OPTIONS: wrap('options'),
  }
}

/** 创建绑定平台 OpenAPI 3.1 契约的强类型 REST 客户端。 */
export function createForgeApiClient(options: ApiClientOptions = {}): ApiClient<ForgeApiPaths> {
  return createApiClient<ForgeApiPaths>(options)
}
