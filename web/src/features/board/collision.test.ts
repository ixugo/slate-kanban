import { closestCorners, type ClientRect, type Collision, type DroppableContainer } from '@dnd-kit/core'
import { describe, expect, it } from 'vitest'
import { boardCollision, pickHorizontalTarget, unscaledCollisionRect } from './collision'

type Args = Parameters<typeof boardCollision>[0]

/** 造一个矩形：左上角 (left, top)，宽 width，高 height */
function rect(left: number, top: number, width: number, height: number): ClientRect {
  return { left, top, width, height, right: left + width, bottom: top + height }
}

interface Entry {
  id: string | number
  data: Record<string, unknown>
  rect: ClientRect
}

/** 整理成碰撞检测的入参：落点的 data 就是 useDroppable 里传的那份 */
function makeArgs(entries: Entry[], collisionRect: ClientRect, pointer: { x: number; y: number } | null): Args {
  const containers = entries.map((e) => ({ id: e.id, data: { current: e.data }, disabled: false }))
  return {
    active: { id: 99 },
    collisionRect,
    droppableRects: new Map(entries.map((e) => [e.id, e.rect])),
    droppableContainers: containers as unknown as DroppableContainer[],
    pointerCoordinates: pointer,
  } as unknown as Args
}

const firstId = (collisions: Collision[]) => collisions[0]?.id

// 场景取自真实看板：「进行中」里一个任务（宽 268、高 75），右边隔一列是又高又窄的收起窄边（宽 48、高 578）。
// 拖动的任务浮层（宽 268）中心压在窄边中心上，但四个角离「进行中」那个任务自己的位置更近，所以只看四个角永远选不中窄边。
const card: Entry = { id: 5, data: {}, rect: rect(322, 196, 268, 75) }
const railData = { type: 'column', columnId: 3, collapsed: true }
const rail: Entry = { id: 'column-3', data: railData, rect: rect(608, 126, 48, 578) }
const floating = rect(497, 378, 268, 75)
const onRail = { x: 632, y: 415 }

describe('boardCollision', () => {
  it('前提：只看四个角时，选中的是任务而不是窄边', () => {
    expect(firstId(closestCorners(makeArgs([card, rail], floating, onRail)))).toBe(5)
  })

  it('指针落在收起的窄边上时，窄边就是落点', () => {
    expect(firstId(boardCollision(makeArgs([card, rail], floating, onRail)))).toBe('column-3')
  })

  it('指针不在窄边上时，按四个角离得最近的来选', () => {
    expect(firstId(boardCollision(makeArgs([card, rail], floating, { x: 500, y: 415 })))).toBe(5)
  })

  it('键盘拖动没有指针坐标，按四个角离得最近的来选', () => {
    expect(firstId(boardCollision(makeArgs([card, rail], floating, null)))).toBe(5)
  })

  it('展开的列不享受指针优先：指针落在它上面时，仍然选四个角最近的任务', () => {
    const open: Entry = { ...rail, data: { ...railData, collapsed: false } }

    expect(firstId(boardCollision(makeArgs([card, open], floating, onRail)))).toBe(5)
  })
})

describe('键盘拖动用收回槽位大小的外框', () => {
  const slot = rect(30, 343, 268, 75)
  // 浮层放大旋转后外框左缘跑到槽位左边 5 像素
  const overlay = rect(25, 339, 278, 83)

  it('外框收回槽位大小且中心不变', () => {
    const got = unscaledCollisionRect(overlay, slot)
    expect([got.left, got.top, got.width, got.height]).toEqual([30, 343, 268, 75])
    expect([got.right, got.bottom]).toEqual([298, 418])
  })

  it('没有槽位信息时原样返回', () => {
    expect(unscaledCollisionRect(overlay, undefined)).toBe(overlay)
  })

  it('键盘拖动落在自己的槽位上，不被同列上方的邻居抢走', () => {
    const entries: Entry[] = [
      { id: 2, data: {}, rect: rect(30, 261, 268, 75) },
      { id: 99, data: {}, rect: slot },
      { id: 4, data: {}, rect: rect(30, 426, 268, 75) },
    ]
    expect(firstId(boardCollision(makeArgs(entries, overlay, null)))).toBe(99)
  })
})

describe('键盘左右键的落点', () => {
  // 三列：左列 1、2、3，中列 4、5，右列空；拖动的是 3
  const layout = { columnIds: [10, 20, 30], items: { 10: [1, 2, 3], 20: [4, 5], 30: [] } }
  const all = () => true

  it('右移落在相邻列同序号的任务上，序号超出就取最后一个', () => {
    expect(pickHorizontalTarget(layout, 3, 1, all)).toBe(5)
    expect(pickHorizontalTarget({ ...layout, items: { 10: [1, 3], 20: [4, 5], 30: [] } }, 3, 1, all)).toBe(5)
    expect(pickHorizontalTarget({ ...layout, items: { 10: [3, 1], 20: [4, 5], 30: [] } }, 3, 1, all)).toBe(4)
  })

  it('左移落在左边相邻列，不会回到原列', () => {
    expect(pickHorizontalTarget({ columnIds: [10, 20], items: { 10: [1], 20: [2, 3, 4] } }, 4, -1, all)).toBe(1)
  })

  it('相邻列是空的就落在列本身上', () => {
    expect(pickHorizontalTarget({ ...layout, items: { 10: [1], 20: [3], 30: [] } }, 3, 1, all)).toBe('column-30')
  })

  it('相邻列的任务测量不到（收起的窄边）也落在列本身上', () => {
    expect(pickHorizontalTarget(layout, 3, 1, (id) => typeof id === 'string')).toBe('column-20')
  })

  it('左右两端没有相邻列时没有落点，任务保持原位', () => {
    expect(pickHorizontalTarget(layout, 1, -1, all)).toBeNull()
    expect(pickHorizontalTarget({ ...layout, items: { 10: [], 20: [], 30: [3] } }, 3, 1, all)).toBeNull()
  })

  it('任务不在任何列里时没有落点', () => {
    expect(pickHorizontalTarget(layout, 99, 1, all)).toBeNull()
  })
})

it('临时展开后的整列仍接住指针，离开后恢复其他列落点或取消', () => {
  const preview = { ...rail, data: { ...railData, collapsed: false, preview: true }, rect: rect(608,126,280,578) }
  const entries = [card,preview]
  expect(firstId(boardCollision(makeArgs(entries,floating,onRail)))).toBe(rail.id)
  expect(firstId(boardCollision(makeArgs(entries,floating,{x:850,y:130})))).toBe(rail.id)
  expect(firstId(boardCollision(makeArgs(entries,floating,{x:480,y:230})))).toBe(card.id)
  expect(boardCollision(makeArgs(entries,floating,{x:999,y:400}))).toEqual([])
})
