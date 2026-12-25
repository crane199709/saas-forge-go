import { describe, expect, it } from 'vitest'
import { ApiError } from './api'
import { createForgeApiClient, parseProblemDetails } from './rest'

describe('createForgeApiClient (OpenAPI 3.1 REST client)', () => {
  it('返回直出资源 JSON 并提取响应头 X-Trace-Id，同时附带 Bearer Token', async () => {
    let capturedRequest: Request | undefined
    const client = createForgeApiClient({
      baseUrl: 'https://forge.test/api',
      getAccessToken: () => 'tok-123',
      fetch: async (request) => {
        capturedRequest = request
        return new Response(
          JSON.stringify({
            id: '0195a000-0000-7000-8000-000000000001',
            code: 'acme',
            name: 'Acme Corp',
            status: 'active',
            created_at: '2026-12-25T00:00:00Z',
          }),
          {
            status: 200,
            headers: {
              'Content-Type': 'application/json',
              'X-Trace-Id': 'trace-get-001',
            },
          },
        )
      },
    })

    const result = await client.GET('/platform/v1/tenants/{tenant_id}', {
      params: { path: { tenant_id: '0195a000-0000-7000-8000-000000000001' } },
    })

    expect(capturedRequest?.url).toBe(
      'https://forge.test/api/platform/v1/tenants/0195a000-0000-7000-8000-000000000001',
    )
    expect(capturedRequest?.headers.get('Authorization')).toBe('Bearer tok-123')
    expect(result.traceId).toBe('trace-get-001')
    expect(result.data).toEqual({
      id: '0195a000-0000-7000-8000-000000000001',
      code: 'acme',
      name: 'Acme Corp',
      status: 'active',
      created_at: '2026-12-25T00:00:00Z',
    })
    expect(result.response.status).toBe(200)
  })

  it('支持直出分页列表 { items, page } 与 snake_case Query 参数，以及 POST 201 创建资源', async () => {
    const urls: string[] = []
    const bodies: string[] = []
    const client = createForgeApiClient({
      baseUrl: 'https://forge.test/api',
      fetch: async (request) => {
        urls.push(request.url)
        if (request.method === 'GET') {
          return new Response(
            JSON.stringify({
              items: [
                {
                  id: '0195a000-0000-7000-8000-000000000001',
                  code: 'acme',
                  name: 'Acme Corp',
                  status: 'active',
                  created_at: '2026-12-25T00:00:00Z',
                },
              ],
              page: { number: 1, size: 20, total: 1, has_more: false },
            }),
            {
              status: 200,
              headers: { 'Content-Type': 'application/json', 'X-Trace-Id': 'trace-list-001' },
            },
          )
        }
        bodies.push(await request.text())
        return new Response(
          JSON.stringify({
            id: '0195a000-0000-7000-8000-000000000002',
            code: 'beta',
            name: 'Beta Inc',
            status: 'pending',
            created_at: '2026-12-25T01:00:00Z',
          }),
          {
            status: 201,
            headers: { 'Content-Type': 'application/json', 'X-Trace-Id': 'trace-post-001' },
          },
        )
      },
    })

    const listed = await client.GET('/platform/v1/tenants', {
      params: { query: { page: 1, size: 20, status: 'active' } },
    })
    expect(urls[0]).toBe('https://forge.test/api/platform/v1/tenants?page=1&size=20&status=active')
    expect(listed.traceId).toBe('trace-list-001')
    expect(listed.data.items).toHaveLength(1)
    expect(listed.data.page).toEqual({ number: 1, size: 20, total: 1, has_more: false })

    const created = await client.POST('/platform/v1/tenants', {
      body: { code: 'beta', name: 'Beta Inc' },
    })
    expect(JSON.parse(bodies[0]!)).toEqual({ code: 'beta', name: 'Beta Inc' })
    expect(created.response.status).toBe(201)
    expect(created.traceId).toBe('trace-post-001')
    expect(created.data.code).toBe('beta')
  })

  it('原生支持 204 No Content 响应并提取响应头 X-Trace-Id', async () => {
    const client = createForgeApiClient({
      baseUrl: 'https://forge.test/api',
      fetch: async () =>
        new Response(null, {
          status: 204,
          headers: { 'X-Trace-Id': 'trace-del-204' },
        }),
    })

    const result = await client.DELETE('/platform/v1/tenants/{tenant_id}', {
      params: { path: { tenant_id: '0195a000-0000-7000-8000-000000000001' } },
    })

    expect(result.response.status).toBe(204)
    expect(result.data).toBeUndefined()
    expect(result.traceId).toBe('trace-del-204')
  })

  it('将扩展 RFC 9457 Problem Details 解包为 ApiError（含 code、user_tip、trace_id、errors 与 Retry-After）', async () => {
    const client = createForgeApiClient({
      baseUrl: 'https://forge.test/api',
      fetch: async () =>
        new Response(
          JSON.stringify({
            type: 'https://forge.example/problems/validation-failed',
            title: 'Unprocessable Entity',
            status: 422,
            detail: 'tenant code format is invalid',
            instance: '/platform/v1/tenants',
            code: 'tenant.invalidCode',
            user_tip: '租户编码格式不正确',
            trace_id: 'trace-problem-422',
            errors: [
              { field: 'code', code: 'field.pattern', user_tip: '仅支持小写字母、数字与连字符' },
            ],
          }),
          {
            status: 422,
            headers: {
              'Content-Type': 'application/problem+json; charset=utf-8',
              'X-Trace-Id': 'trace-header-422',
              'Retry-After': '30',
            },
          },
        ),
    })

    let caught: unknown
    try {
      await client.POST('/platform/v1/tenants', { body: { code: 'BAD!', name: 'Acme' } })
    } catch (error) {
      caught = error
    }

    expect(caught).toBeInstanceOf(ApiError)
    const err = caught as ApiError
    expect(err.code).toBe('tenant.invalidCode')
    expect(err.message).toBe('tenant.invalidCode')
    expect(err.httpStatus).toBe(422)
    expect(err.title).toBe('Unprocessable Entity')
    expect(err.detail).toBe('tenant code format is invalid')
    expect(err.errorMessage).toBe('tenant code format is invalid')
    expect(err.type).toBe('https://forge.example/problems/validation-failed')
    expect(err.instance).toBe('/platform/v1/tenants')
    expect(err.userTip).toBe('租户编码格式不正确')
    expect(err.traceId).toBe('trace-problem-422')
    expect(err.retryAfter).toBe(30)
    expect(err.errors).toEqual([
      { field: 'code', code: 'field.pattern', userTip: '仅支持小写字母、数字与连字符' },
    ])
  })

  it('RFC 9457 响应缺省 trace_id 时回退读取响应头 X-Trace-Id', async () => {
    const client = createForgeApiClient({
      baseUrl: 'https://forge.test/api',
      fetch: async () =>
        new Response(
          JSON.stringify({
            title: 'Not Found',
            status: 404,
            code: 'tenant.notFound',
            user_tip: '租户不存在',
          }),
          {
            status: 404,
            headers: {
              'Content-Type': 'application/problem+json',
              'X-Trace-Id': 'trace-header-only-404',
            },
          },
        ),
    })

    await expect(
      client.GET('/platform/v1/tenants/{tenant_id}', {
        params: { path: { tenant_id: 'missing' } },
      }),
    ).rejects.toMatchObject({
      name: 'ApiError',
      code: 'tenant.notFound',
      httpStatus: 404,
      userTip: '租户不存在',
      traceId: 'trace-header-only-404',
    })
  })

  it('非 JSON 或网关错误响应兜底为 system.error 并保留状态码、X-Trace-Id 与 Retry-After', async () => {
    const client = createForgeApiClient({
      baseUrl: 'https://forge.test/api',
      fetch: async () =>
        new Response('<html>502 Bad Gateway</html>', {
          status: 502,
          headers: {
            'Content-Type': 'text/html',
            'X-Trace-Id': 'trace-gw-502',
            'Retry-After': '15',
          },
        }),
    })

    await expect(client.GET('/platform/v1/tenants')).rejects.toMatchObject({
      name: 'ApiError',
      code: 'system.error',
      httpStatus: 502,
      userTip: undefined,
      traceId: 'trace-gw-502',
      retryAfter: 15,
    })
  })

  it('parseProblemDetails 支持从原始 Response 直接解包 RFC 9457 错误与空体错误', async () => {
    const problemResponse = new Response(
      JSON.stringify({
        status: 429,
        title: 'Too Many Requests',
        code: 'auth.locked',
        user_tip: '尝试次数过多，请稍后再试',
      }),
      {
        status: 429,
        headers: {
          'Content-Type': 'application/problem+json',
          'X-Trace-Id': 'trace-429',
          'Retry-After': '60',
        },
      },
    )
    const err = await parseProblemDetails(problemResponse)
    expect(err).toBeInstanceOf(ApiError)
    expect(err.code).toBe('auth.locked')
    expect(err.httpStatus).toBe(429)
    expect(err.userTip).toBe('尝试次数过多，请稍后再试')
    expect(err.traceId).toBe('trace-429')
    expect(err.retryAfter).toBe(60)

    const emptyResponse = new Response(null, {
      status: 503,
      headers: { 'X-Trace-Id': 'trace-503' },
    })
    const emptyErr = await parseProblemDetails(emptyResponse)
    expect(emptyErr.code).toBe('system.error')
    expect(emptyErr.httpStatus).toBe(503)
    expect(emptyErr.traceId).toBe('trace-503')
  })

  it('空串或纯空白的 user_tip 与 detail 归一化为 undefined，且以 HTTP response.status 为权威状态码', async () => {
    const client = createForgeApiClient({
      baseUrl: 'https://forge.test/api',
      fetch: async () =>
        new Response(
          JSON.stringify({
            title: 'Unauthorized',
            status: 50001,
            detail: '   ',
            code: 'auth.expired',
            user_tip: '   ',
            errors: [
              { field: '  ', code: 'field.invalid', user_tip: 'ignored' },
              { field: 'code', code: 'field.required', user_tip: '  ' },
            ],
          }),
          {
            status: 401,
            headers: {
              'Content-Type': 'application/problem+json',
              'X-Trace-Id': 'trace-401',
            },
          },
        ),
    })

    await expect(client.GET('/platform/v1/tenants')).rejects.toMatchObject({
      code: 'auth.expired',
      httpStatus: 401,
      userTip: undefined,
      detail: undefined,
      errorMessage: 'Unauthorized',
      traceId: 'trace-401',
      errors: [{ field: 'code', code: 'field.required', userTip: '' }],
    })
  })

  it('非 Problem Details 的普通 JSON 对象（如仅含 status: 0）兜底为 system.error 且保留 HTTP 状态码', async () => {
    const response = new Response(JSON.stringify({ status: 0 }), {
      status: 500,
      headers: { 'Content-Type': 'application/json', 'X-Trace-Id': 'trace-500' },
    })

    const err = await parseProblemDetails(response)
    expect(err.code).toBe('system.error')
    expect(err.httpStatus).toBe(500)
    expect(err.traceId).toBe('trace-500')
  })

  it('配置 getAccessToken 时拒绝向非 baseUrl 同源地址发送请求以防凭证泄露', async () => {
    let called = false
    const client = createForgeApiClient({
      baseUrl: 'https://forge.test/api',
      getAccessToken: () => 'secret-token',
      fetch: async () => {
        called = true
        return new Response(null, { status: 200 })
      },
    })

    await expect(
      client.GET('/platform/v1/tenants', { baseUrl: 'https://evil.example/api' }),
    ).rejects.toThrow('auth.invalidPath')
    expect(called).toBe(false)
  })
})
