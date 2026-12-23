import { act, fireEvent, screen } from '@testing-library/react'
import type { DndContextProps, DragEndEvent } from '@dnd-kit/core'
import { beforeEach, expect, it, vi } from 'vitest'
import { makeCard, makeColumn } from '@/test/factories'
import { renderApp } from '@/test/renderApp'
import { BoardCanvas } from './BoardCanvas'
import { columnCollapseKey, useCollapsedColumns } from './useCollapsedColumns'

let drag: DndContextProps
vi.mock('@dnd-kit/core', async importOriginal => {
  const real = await importOriginal<typeof import('@dnd-kit/core')>()
  return { ...real, DndContext: (props: DndContextProps) => {
    drag = props
    return <real.DndContext {...props} />
  }}
})

const columns = [makeColumn({ id: 1, name: 'Todo' }), makeColumn({ id: 2, name: 'ArchiveTarget', is_done: true })]
const card = makeCard({ id: 7, column_id: 1 })
const onMove = vi.fn()
function Canvas() {
  const collapse = useCollapsedColumns(1, columns)
  return <BoardCanvas collapse={collapse} columns={columns} cardsById={new Map([[7, card]])}
    visibleIds={null} dragDisabled={false} onMove={onMove} addColumnId={null}
    onAddOpen={()=>{}} onAddClose={()=>{}} onAddCard={async()=>card} />
}
function event(id?: number): DragEndEvent {
  return {
    active: { id: 7, data: { current: {} }, rect: { current: { initial: null, translated: null } } },
    activatorEvent: new KeyboardEvent('keydown'),
    delta: { x: 0, y: 0 },
    collisions: null,
    over: id ? {
      id: 'column-' + id, disabled: false, rect: new DOMRect(),
      data: { current: { type: 'column', columnId: id } },
    } : null,
  }
}
const start = () => act(() => drag.onDragStart!(event()))
const hover = (id: number) => act(() => drag.onDragOver!(event(id)))
const expanded = () => screen.queryByRole('heading',{name:'ArchiveTarget'}) !== null
beforeEach(()=>{
  localStorage.clear()
  onMove.mockReset()
  renderApp(<Canvas/>)
})
it('临时展开，离开、取消时恢复，无持久化',()=>{
  expect(expanded()).toBe(false)
  start()
  hover(2)
  expect(expanded()).toBe(true)
  hover(1)
  expect(expanded()).toBe(false)
  hover(2)
  act(()=>drag.onDragCancel!(event()))
  expect(expanded()).toBe(false)
  expect(localStorage.getItem(columnCollapseKey(1,2))).toBeNull()
  expect(onMove).not.toHaveBeenCalled()
})
it('放入即保持展开，无需等待请求',()=>{
  start()
  hover(2)
  act(()=>drag.onDragEnd!(event(2)))
  expect(expanded()).toBe(true)
  expect(localStorage.getItem(columnCollapseKey(1,2))).toBe('0')
  expect(onMove).toHaveBeenCalledWith(7,expect.objectContaining({columnId:2}))
})
it('拖离不收起手动展开的列',()=>{
  fireEvent.click(screen.getByRole('button',{expanded:false,name:/ArchiveTarget/}))
  start()
  hover(2)
  hover(1)
  expect(expanded()).toBe(true)
})


it('未放入临时列时恢复原状态', () => {
  start()
  hover(2)
  act(() => drag.onDragEnd!(event()))
  expect(expanded()).toBe(false)
  expect(onMove).not.toHaveBeenCalled()
})
