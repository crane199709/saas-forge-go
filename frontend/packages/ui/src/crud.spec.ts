import { ApiError } from '@crane199709/sdk'
import { describe, expect, it, vi } from 'vitest'
import { useCrudPanel } from './crud'

interface Item {
  id: string
  name: string
}

interface Draft {
  name: string
}

function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (reason: unknown) => void
  const promise = new Promise<T>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

describe('useCrudPanel', () => {
  it('并发加载列表时丢弃过期响应，只保留最后一次查询结果', async () => {
    const first = deferred<Item[]>()
    const second = deferred<Item[]>()
    const load = vi
      .fn<(page?: number) => Promise<Item[]>>()
      .mockReturnValueOnce(first.promise)
      .mockReturnValueOnce(second.promise)
    const onLoaded = vi.fn()

    const crud = useCrudPanel<Item, Draft, Item[], number>({
      initialData: () => [],
      load,
      createDraft: () => ({ name: '' }),
      toDraft: (row) => ({ name: row.name }),
      onLoaded,
      fallback: '加载失败',
    })

    const req1 = crud.load(1)
    const req2 = crud.load(2)
    second.resolve([{ id: '2', name: '第二页' }])
    expect(await req2).toBe(true)
    expect(crud.data.value).toEqual([{ id: '2', name: '第二页' }])
    expect(crud.loading.value).toBe(false)

    first.resolve([{ id: '1', name: '过期的第一页' }])
    expect(await req1).toBe(false)
    expect(crud.data.value).toEqual([{ id: '2', name: '第二页' }])
    expect(onLoaded).toHaveBeenCalledTimes(1)
  })

  it('提交防重并在写入成功后立即关闭抽屉；写后刷新失败隔离至 refreshError 且重试只重读列表', async () => {
    const pendingWrite = deferred<void>()
    const save = vi.fn().mockReturnValueOnce(pendingWrite.promise)
    const load = vi
      .fn<() => Promise<Item[]>>()
      .mockResolvedValueOnce([{ id: '1', name: '旧记录' }])
      .mockRejectedValueOnce(
        new ApiError({
          code: 'system.error',
          httpStatus: 503,
          userTip: '读取服务暂不可用',
          traceId: 'read-trace',
        }),
      )
      .mockResolvedValueOnce([
        { id: '1', name: '旧记录' },
        { id: '2', name: '新记录' },
      ])

    const crud = useCrudPanel<Item, Draft>({
      initialData: () => [],
      load,
      createDraft: () => ({ name: '' }),
      toDraft: (row) => ({ name: row.name }),
      save,
      fallback: '请求失败',
      formatRefreshError: (tip) => ({ ...tip, message: `保存已成功，刷新失败：${tip.message}` }),
    })

    await crud.load()
    await crud.openEditor(null)
    crud.draft.value.name = '新记录'

    const firstSubmit = crud.submit()
    // 提交中再次触发不发起第二次写请求，且不能关闭抽屉
    expect(await crud.submit()).toBe(false)
    crud.closeEditor()
    expect(crud.open.value).toBe(true)
    expect(save).toHaveBeenCalledTimes(1)

    pendingWrite.resolve()
    expect(await firstSubmit).toBe(true)
    expect(crud.open.value).toBe(false)
    expect(crud.submitError.value).toBeNull()
    expect(crud.loadError.value).toBeNull()
    expect(crud.refreshError.value).toEqual({
      message: '保存已成功，刷新失败：读取服务暂不可用',
      traceId: 'read-trace',
    })

    expect(await crud.retryRefresh()).toBe(true)
    expect(save).toHaveBeenCalledTimes(1)
    expect(load).toHaveBeenCalledTimes(3)
    expect(crud.refreshError.value).toBeNull()
    expect(crud.data.value).toHaveLength(2)
  })

  it('写入失败时保持抽屉打开、保留用户输入并展示含 traceId 的表单错误', async () => {
    const save = vi.fn().mockRejectedValueOnce(
      new ApiError({
        code: 'item.duplicate',
        httpStatus: 409,
        userTip: '名称已存在',
        traceId: 't-dup',
      }),
    )
    const crud = useCrudPanel<Item, Draft>({
      initialData: () => [],
      createDraft: () => ({ name: '' }),
      toDraft: (row) => ({ name: row.name }),
      save,
      fallback: '请求失败',
    })

    await crud.openEditor({ id: '1', name: '原名' })
    crud.draft.value.name = '重名草稿'
    expect(await crud.submit()).toBe(false)
    expect(crud.open.value).toBe(true)
    expect(crud.draft.value.name).toBe('重名草稿')
    expect(crud.submitError.value).toEqual({ message: '名称已存在', traceId: 't-dup' })
  })

  it('beforeOpen 失败时不打开抽屉并记录错误；快速切换打开只采纳最后一次', async () => {
    const firstOpen = deferred<void>()
    const secondOpen = deferred<void>()
    const beforeOpen = vi
      .fn<(row: Item | null) => Promise<void>>()
      .mockReturnValueOnce(firstOpen.promise)
      .mockReturnValueOnce(secondOpen.promise)
      .mockRejectedValueOnce(
        new ApiError({
          code: 'system.error',
          httpStatus: 500,
          userTip: '目录读取失败',
          traceId: 't-cat',
        }),
      )

    const crud = useCrudPanel<Item, Draft>({
      initialData: () => [],
      createDraft: () => ({ name: '' }),
      toDraft: (row) => ({ name: row.name }),
      beforeOpen,
      fallback: '请求失败',
    })

    const p1 = crud.openEditor({ id: '1', name: 'A' })
    const p2 = crud.openEditor({ id: '2', name: 'B' })
    secondOpen.resolve()
    expect(await p2).toBe(true)
    expect(crud.editing.value?.id).toBe('2')
    expect(crud.draft.value.name).toBe('B')

    firstOpen.resolve()
    expect(await p1).toBe(false)
    expect(crud.editing.value?.id).toBe('2')

    crud.closeEditor()
    expect(await crud.openEditor({ id: '3', name: 'C' })).toBe(false)
    expect(crud.open.value).toBe(false)
    expect(crud.loadError.value).toEqual({ message: '目录读取失败', traceId: 't-cat' })
  })

  it('runAction 防重执行并在成功后按上次查询参数刷新列表或触发 onMutated', async () => {
    const load = vi.fn<(page?: number) => Promise<Item[]>>().mockResolvedValue([])
    const onMutated = vi.fn()
    const pendingDelete = deferred<void>()
    const del = vi.fn().mockReturnValueOnce(pendingDelete.promise)

    const crud = useCrudPanel<Item, Draft, Item[], number>({
      initialData: () => [],
      load,
      createDraft: () => ({ name: '' }),
      toDraft: (row) => ({ name: row.name }),
      onMutated,
      fallback: '请求失败',
    })

    await crud.load(3)
    const first = crud.runAction(del)
    expect(await crud.runAction(del)).toBe(false)
    expect(del).toHaveBeenCalledTimes(1)

    pendingDelete.resolve()
    expect(await first).toBe(true)
    expect(onMutated).toHaveBeenCalledTimes(1)
    expect(load).toHaveBeenLastCalledWith(3)
  })

  it('防重跳过时不清空已有错误提示，且 retryRefresh 成功后清除残留的 loadError', async () => {
    const pending = deferred<void>()
    const load = vi
      .fn<() => Promise<Item[]>>()
      .mockRejectedValueOnce(
        new ApiError({ code: 'system.error', httpStatus: 503, userTip: '首屏失败' }),
      )
      .mockRejectedValueOnce(
        new ApiError({ code: 'system.error', httpStatus: 503, userTip: '写后刷新失败' }),
      )
      .mockResolvedValueOnce([{ id: '1', name: '恢复成功' }])
    const save = vi.fn().mockReturnValueOnce(pending.promise)

    const crud = useCrudPanel<Item, Draft>({
      initialData: () => [],
      load,
      createDraft: () => ({ name: '' }),
      toDraft: (row) => ({ name: row.name }),
      save,
      fallback: '失败',
    })

    await crud.load()
    expect(crud.loadError.value?.message).toBe('首屏失败')

    // 模拟在错误仍展示时防重跳过不清空 loadError
    const pendingAct = deferred<void>()
    const act = crud.runAction(() => pendingAct.promise, { refresh: false })
    crud.loadError.value = { message: '保留错误' }
    expect(await crud.runAction(() => Promise.resolve())).toBe(false)
    expect(crud.loadError.value).toEqual({ message: '保留错误' })
    pendingAct.resolve()
    await act

    // 写后刷新失败后，retryRefresh 成功应同时清除 loadError 与 refreshError
    await crud.openEditor(null)
    crud.loadError.value = { message: '旧加载错误' }
    const saving = crud.submit()
    pending.resolve()
    await saving
    expect(crud.refreshError.value?.message).toBe('写后刷新失败')

    expect(await crud.retryRefresh()).toBe(true)
    expect(crud.refreshError.value).toBeNull()
    expect(crud.loadError.value).toBeNull()
    expect(crud.data.value).toEqual([{ id: '1', name: '恢复成功' }])
  })
})
