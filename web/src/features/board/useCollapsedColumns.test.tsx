import { renderHook, act } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { makeCard, makeColumn } from '@/test/factories'
import {
  columnCollapseKey,
  defaultCollapsedForColumn,
  useCollapsedColumns,
} from './useCollapsedColumns'

const doneCol = makeColumn({ id: 3, name: '完成', is_done: true })
const todoCol = makeColumn({ id: 1, name: '待办' })
const cols = [todoCol, makeColumn({ id: 2, name: '进行中' }), doneCol]

beforeEach(() => localStorage.clear())
afterEach(() => vi.restoreAllMocks())

describe('defaultCollapsedForColumn', () => {
  it('完成列默认收起', () => {
    expect(defaultCollapsedForColumn(doneCol)).toBe(true)
    expect(defaultCollapsedForColumn(todoCol)).toBe(false)
  })
})

describe('useCollapsedColumns', () => {
  it('无偏好时完成列收起、其他列展开', () => {
    const { result } = renderHook(() => useCollapsedColumns(1, cols))
    expect(result.current.isCollapsed(1)).toBe(false)
    expect(result.current.isCollapsed(3)).toBe(true)
  })

  it('读取本地已存偏好', () => {
    localStorage.setItem(columnCollapseKey(1, 1), '1')
    localStorage.setItem(columnCollapseKey(1, 3), '0')
    const { result } = renderHook(() => useCollapsedColumns(1, cols))
    expect(result.current.isCollapsed(1)).toBe(true)
    expect(result.current.isCollapsed(3)).toBe(false)
  })

  it('切换后写入 localStorage', () => {
    const { result } = renderHook(() => useCollapsedColumns(1, cols))
    act(() => result.current.collapseColumn(1))
    expect(localStorage.getItem(columnCollapseKey(1, 1))).toBe('1')
    act(() => result.current.expandColumn(3))
    expect(localStorage.getItem(columnCollapseKey(1, 3))).toBe('0')
  })

  it('不同看板互不影响', () => {
    const { result: a } = renderHook(() => useCollapsedColumns(1, cols))
    act(() => a.current.collapseColumn(1))
    const { result: b } = renderHook(() => useCollapsedColumns(2, cols))
    expect(b.current.isCollapsed(1)).toBe(false)
    expect(localStorage.getItem(columnCollapseKey(2, 1))).toBeNull()
  })

  it('列清单变化后，新增的列按默认值显示，已有列保持原状态', () => {
    const { result, rerender } = renderHook(({ list }) => useCollapsedColumns(1, list), {
      initialProps: { list: [todoCol] },
    })
    act(() => result.current.collapseColumn(1))
    rerender({ list: [todoCol, doneCol] })
    expect(result.current.isCollapsed(1)).toBe(true)
    expect(result.current.isCollapsed(3)).toBe(true)
    expect(result.current.isCollapsed(99)).toBe(false)
  })

  it('localStorage 读取失败时，同一条警告只打印一次', async () => {
    // 警告去重记在模块里，换一份全新的模块实例，避免受其他用例影响
    vi.resetModules()
    const fresh = await import('./useCollapsedColumns')
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => {
      throw new Error('denied')
    })
    const { result } = renderHook(() => fresh.useCollapsedColumns(7, cols))
    result.current.isCollapsed(1)
    result.current.isCollapsed(2)
    result.current.isCollapsed(3)
    expect(warn).toHaveBeenCalledTimes(1)
  })

  it('localStorage 抛错时退回内存仍能切换', () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => {
      throw new Error('denied')
    })
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
      throw new Error('quota')
    })
    const { result } = renderHook(() => useCollapsedColumns(1, cols))
    expect(result.current.isCollapsed(1)).toBe(false)
    act(() => result.current.collapseColumn(1))
    expect(result.current.isCollapsed(1)).toBe(true)
    expect(warn).toHaveBeenCalled()
  })
})
it('空收件箱只在进入项目时收起，手动展开后不受同项目刷新影响', () => {
  const columns = [makeColumn({id:1,workflow_stage:'inbox'}),doneCol]
  const {result,rerender} = renderHook(({id,full}) => useCollapsedColumns(id,columns,false,{
    cards:full ? [makeCard({id:9,column_id:1})] : [],
  }),{initialProps:{id:1,seq:1,full:false}})
  expect(result.current.isCollapsed(1)).toBe(true)
  act(()=>result.current.expandColumn(1))
  rerender({id:1,seq:2,full:false})
  expect(result.current.isCollapsed(1)).toBe(false)
  rerender({id:2,seq:1,full:true})
  expect(result.current.isCollapsed(1)).toBe(false)
  rerender({id:1,seq:2,full:false})
  expect(result.current.isCollapsed(1)).toBe(true)
})
