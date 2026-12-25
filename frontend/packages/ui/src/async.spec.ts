import { ApiError } from '@crane199709/sdk'
import { defineComponent, h } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'
import { createErrorTip, toErrorTip, useAsyncAction, useLatestRequest, wrapErrorTip } from './async'

function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (reason: unknown) => void
  const promise = new Promise<T>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

describe('toErrorTip / createErrorTip', () => {
  it('优先展示服务端 userTip 并保留 traceId', () => {
    const error = new ApiError({
      code: 'role.duplicate',
      httpStatus: 409,
      userTip: '角色编码已存在',
      traceId: 'trace-409',
    })
    expect(toErrorTip(error, '请求失败')).toEqual({
      message: '角色编码已存在',
      traceId: 'trace-409',
    })
  })

  it('无 userTip 时按 codeKeys / localKeys 翻译，其余回退通用文案并保留 traceId', () => {
    const messages: Record<string, string> = {
      'errorCode.auth.mfaExpired': '验证已超时，请重新登录',
      'auth.failed': '登录失败',
      'error.unknown': '未知错误',
    }
    const t = (key: string) => messages[key] ?? key
    const mapError = createErrorTip({
      t,
      fallback: () => t('error.unknown'),
      codeKeys: ['auth.mfaExpired'],
      localKeys: ['auth.failed'],
    })

    expect(
      mapError(new ApiError({ code: 'auth.mfaExpired', httpStatus: 401, traceId: 't-1' })),
    ).toEqual({
      message: '验证已超时，请重新登录',
      traceId: 't-1',
    })
    expect(mapError(new Error('auth.failed'))).toEqual({
      message: '登录失败',
      traceId: undefined,
    })
    expect(
      mapError(new ApiError({ code: 'system.error', httpStatus: 502, traceId: 't-502' })),
    ).toEqual({
      message: '未知错误',
      traceId: 't-502',
    })
  })

  it('开启 formatLocked 时按 Retry-After 向上取整换算分钟', () => {
    const t = (key: string, named?: Record<string, unknown>) =>
      key === 'errorCode.auth.lockedFor' ? `${named?.minutes} 分钟后再试` : '账号已锁定'
    const mapError = createErrorTip({ t, fallback: '失败', formatLocked: true })

    expect(
      mapError(new ApiError({ code: 'auth.locked', httpStatus: 429, traceId: 't-lock' }, 125)),
    ).toEqual({
      message: '3 分钟后再试',
      traceId: 't-lock',
    })
    expect(
      mapError(
        new ApiError({
          code: 'auth.locked',
          httpStatus: 429,
          userTip: '服务端锁定提示',
          traceId: 't-lock-2',
        }),
      ),
    ).toEqual({
      message: '服务端锁定提示',
      traceId: 't-lock-2',
    })
  })

  it('wrapErrorTip 改写文案同时保留原 traceId', () => {
    expect(
      wrapErrorTip({ message: '读取不可用', traceId: 't-read' }, (reason) => `已保存：${reason}`),
    ).toEqual({
      message: '已保存：读取不可用',
      traceId: 't-read',
    })
  })
})

describe('useAsyncAction', () => {
  it('执行期间阻止重复提交，完成后允许再次提交', async () => {
    const pending = deferred<string>()
    const action = vi.fn().mockReturnValueOnce(pending.promise).mockResolvedValueOnce('second')
    const state = useAsyncAction({ fallback: '提交失败' })

    const first = state.run(action)
    expect(state.busy.value).toBe(true)

    const duplicate = await state.run(action)
    expect(duplicate).toEqual({ ok: false, skipped: true, error: null })
    expect(action).toHaveBeenCalledTimes(1)

    pending.resolve('first')
    expect(await first).toEqual({ ok: true, value: 'first' })
    expect(state.busy.value).toBe(false)

    expect(await state.run(action)).toEqual({ ok: true, value: 'second' })
    expect(action).toHaveBeenCalledTimes(2)
  })

  it('失败时记录包含 traceId 的错误并在下次执行时清除', async () => {
    const state = useAsyncAction({ fallback: '提交失败' })
    const failed = await state.run(async () => {
      throw new ApiError({
        code: 'plan.inUse',
        httpStatus: 409,
        userTip: '套餐仍有租户使用',
        traceId: 't-409',
      })
    })
    expect(failed).toEqual({
      ok: false,
      skipped: false,
      error: { message: '套餐仍有租户使用', traceId: 't-409' },
    })
    expect(state.error.value).toEqual({ message: '套餐仍有租户使用', traceId: 't-409' })
    expect(state.busy.value).toBe(false)

    const ok = await state.run(async () => 42)
    expect(ok).toEqual({ ok: true, value: 42 })
    expect(state.error.value).toBeNull()
  })

  it('组件卸载后忽略晚到错误，不更新已卸载状态', async () => {
    const pending = deferred<void>()
    let state!: ReturnType<typeof useAsyncAction>
    const Host = defineComponent({
      setup() {
        state = useAsyncAction({ fallback: '提交失败' })
        return () => h('div')
      },
    })
    const wrapper = mount(Host)
    const run = state.run(() => pending.promise)
    wrapper.unmount()
    pending.reject(new ApiError({ code: 'system.error', httpStatus: 500, userTip: '晚到失败' }))
    expect(await run).toEqual({ ok: false, skipped: true, error: null })
    expect(state.error.value).toBeNull()
  })
})

describe('useLatestRequest', () => {
  it('并发请求只采纳最后一次结果，丢弃先发后到的过期响应与错误', async () => {
    const first = deferred<string>()
    const second = deferred<string>()
    const state = useLatestRequest<string>({ fallback: '加载失败' })

    const req1 = state.run(() => first.promise)
    expect(state.loading.value).toBe(true)

    const req2 = state.run(() => second.promise)
    second.resolve('page-2')
    expect(await req2).toEqual({ ok: true, value: 'page-2' })
    expect(state.data.value).toBe('page-2')
    expect(state.loading.value).toBe(false)

    first.reject(new ApiError({ code: 'system.error', httpStatus: 500, userTip: '过期失败' }))
    expect(await req1).toEqual({ ok: false, stale: true, error: null })
    expect(state.data.value).toBe('page-2')
    expect(state.error.value).toBeNull()
    expect(state.loading.value).toBe(false)
  })

  it('先发请求晚于新请求启动前结束时，不会提前把 loading 置为 false', async () => {
    const first = deferred<string>()
    const second = deferred<string>()
    const state = useLatestRequest<string>({ fallback: '加载失败' })

    const req1 = state.run(() => first.promise)
    const req2 = state.run(() => second.promise)

    first.resolve('stale-1')
    expect(await req1).toEqual({ ok: false, stale: true, error: null })
    expect(state.loading.value).toBe(true)
    expect(state.data.value).toBeNull()

    second.resolve('fresh-2')
    expect(await req2).toEqual({ ok: true, value: 'fresh-2' })
    expect(state.loading.value).toBe(false)
    expect(state.data.value).toBe('fresh-2')
  })

  it('cancel 与组件卸载都会丢弃在途响应', async () => {
    const pending = deferred<string>()
    let state!: ReturnType<typeof useLatestRequest<string>>
    const Host = defineComponent({
      setup() {
        state = useLatestRequest<string>({ fallback: '加载失败' })
        return () => h('div')
      },
    })
    const wrapper = mount(Host)
    const req = state.run(() => pending.promise)
    state.cancel()
    expect(state.loading.value).toBe(false)
    pending.resolve('ignored')
    expect(await req).toEqual({ ok: false, stale: true, error: null })
    expect(state.data.value).toBeNull()

    const pending2 = deferred<string>()
    const req2 = state.run(() => pending2.promise)
    wrapper.unmount()
    pending2.resolve('after-unmount')
    await flushPromises()
    expect(await req2).toEqual({ ok: false, stale: true, error: null })
    expect(state.data.value).toBeNull()
  })
})
