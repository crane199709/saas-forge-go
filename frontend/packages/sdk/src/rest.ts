import createClient, {
  type Client,
  type ClientOptions,
  type ClientPathsWithMethod,
  type FetchResponse,
  type MaybeOptionalInit,
  type Middleware,
} from 'openapi-fetch'
import { ApiError, type FieldError, type ProblemDetails, type ProblemFieldError } from './api'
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
  readonly raw: Client<Paths>
  GET: ApiClientMethod<Paths, 'get'>
  POST: ApiClientMethod<Paths, 'post'>
  PUT: ApiClientMethod<Paths, 'put'>
  PATCH: ApiClientMethod<Paths, 'patch'>
  DELETE: ApiClientMethod<Paths, 'delete'>
  HEAD: ApiClientMethod<Paths, 'head'>
  OPTIONS: ApiClientMethod<Paths, 'options'>
  use: (...middleware: Middleware[]) => void
  eject: (...middleware: Middleware[]) => void
}

/** 创建 OpenAPI 3.1 客户端的配置项。 */
export interface ApiClientOptions extends ClientOptions {
  /** 提供当前有效的 Bearer Access Token；未设置请求头 `Authorization` 时自动注入。 */
  getAccessToken?: () => string | undefined
}

/** 从响应头读取 `X-Trace-Id`，空值或纯空白返回 `undefined`。 */
export function readTraceId(response: Response): string | undefined {
  const value = response.headers.get('X-Trace-Id')?.trim()
  return value ? value : undefined
}

/** 从响应头读取秒数形式的 `Retry-After`；非纯数字或缺失时返回 `undefined`。 */
function readRetryAfter(response: Response): number | undefined {
  const value = response.headers.get('Retry-After')?.trim()
  return value && /^\d+$/.test(value) ? Number(value) : undefined
}

function isProblemObject(value: unknown): value is ProblemDetails {
  if (typeof value !== 'object' || value === null || Array.isArray(value)) return false
  const candidate = value as Record<string, unknown>
  return (
    typeof candidate.code === 'string' ||
    typeof candidate.title === 'string' ||
    typeof candidate.detail === 'string' ||
    typeof candidate.status === 'number'
  )
}

function normalizeFieldErrors(raw: unknown): FieldError[] | undefined {
  if (!Array.isArray(raw)) return undefined
  const items: FieldError[] = []
  for (const entry of raw) {
    if (typeof entry !== 'object' || entry === null) continue
    const item = entry as Partial<ProblemFieldError> & { userTip?: unknown }
    if (typeof item.field !== 'string' || typeof item.code !== 'string') continue
    const tip =
      typeof item.user_tip === 'string'
        ? item.user_tip
        : typeof item.userTip === 'string'
          ? item.userTip
          : typeof item.message === 'string'
            ? item.message
            : ''
    items.push({ field: item.field, code: item.code, userTip: tip })
  }
  return items.length > 0 ? items : undefined
}

/** 将已解析的错误体与响应头转换为统一的 `ApiError`（支持扩展 RFC 9457 Problem Details 与非 JSON 兜底）。 */
export function toProblemApiError(body: unknown, response: Response): ApiError {
  const headerTraceId = readTraceId(response)
  const retryAfter = readRetryAfter(response)

  if (isProblemObject(body)) {
    const code =
      typeof body.code === 'string' && body.code.trim() ? body.code.trim() : 'system.error'
    const httpStatus = typeof body.status === 'number' ? body.status : response.status
    const traceId =
      typeof body.trace_id === 'string' && body.trace_id.trim()
        ? body.trace_id.trim()
        : headerTraceId
    const userTip = typeof body.user_tip === 'string' ? body.user_tip : undefined
    const detail = typeof body.detail === 'string' ? body.detail : undefined
    const title = typeof body.title === 'string' ? body.title : undefined
    const type = typeof body.type === 'string' ? body.type : undefined
    const instance = typeof body.instance === 'string' ? body.instance : undefined

    return new ApiError(
      {
        code,
        httpStatus,
        errorMessage: detail ?? title,
        userTip,
        traceId,
        errors: normalizeFieldErrors(body.errors),
        type,
        title,
        detail,
        instance,
      },
      retryAfter,
    )
  }

  return new ApiError(
    {
      code: 'system.error',
      httpStatus: response.status,
      errorMessage:
        typeof body === 'string' && body.trim() ? body.trim() : response.statusText || undefined,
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
  const raw = createClient<Paths>({ baseUrl, ...clientOptions })

  if (getAccessToken) {
    raw.use({
      onRequest({ request }) {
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
    use: (...middleware) => raw.use(...middleware),
    eject: (...middleware) => raw.eject(...middleware),
  }
}

/** 创建绑定平台 OpenAPI 3.1 契约的强类型 REST 客户端。 */
export function createForgeApiClient(options: ApiClientOptions = {}): ApiClient<ForgeApiPaths> {
  return createApiClient<ForgeApiPaths>(options)
}
