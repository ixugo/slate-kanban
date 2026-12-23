// 看板的拖拽碰撞检测：决定拖动中的任务此刻落在哪个落点上。

import {
  closestCorners,
  KeyboardCode,
  pointerWithin,
  type ClientRect,
  type CollisionDetection,
  type DroppableContainer,
  type KeyboardCoordinateGetter,
} from '@dnd-kit/core'
import { sortableKeyboardCoordinates } from '@dnd-kit/sortable'
import { columnDropId, findColumnOf, type Items } from './dnd'

/** 这个落点是不是收起成窄边的列：ColumnView 在登记落点时用 data.collapsed 标记 */
function isRail(container: DroppableContainer): boolean {
  return (container.data.current as { collapsed?: boolean } | undefined)?.collapsed === true
}

/**
 * 跟手的浮层带轻微放大和旋转，它的外框比任务槽位大几个像素，左缘会跑到同列任务的左边。
 * dnd-kit 判断“往右”是看落点的左缘是否在浮层左缘右边，同列任务因此也被当成“右边”，
 * 键盘右移就落到同列邻居上。这里把外框收回槽位大小，中心不变，方向判断和落点计算就和任务本身一致。
 */
export function unscaledCollisionRect(collisionRect: ClientRect, slot: ClientRect | undefined): ClientRect {
  if (!slot) return collisionRect
  const left = collisionRect.left + (collisionRect.width - slot.width) / 2
  const top = collisionRect.top + (collisionRect.height - slot.height) / 2
  return { left, top, width: slot.width, height: slot.height, right: left + slot.width, bottom: top + slot.height }
}

/** 键盘拖动时看板当前的排列：列从左到右的 id，和每列里任务的实时顺序 */
export interface KeyboardLayout {
  columnIds: number[]
  items: Items
}

/**
 * 左右键的落点：按任务当前所在的列和相邻列来定，不看浮层的像素位置。
 * 相邻列有可测量的任务就落在同样序号（超出就取最后一个）的任务上，否则（空列、收起的窄边）落在列本身上；
 * 左边或右边没有列时返回 null，任务保持原位。复杂度 O(列数)。
 */
export function pickHorizontalTarget(
  layout: KeyboardLayout,
  activeId: number,
  step: 1 | -1,
  hasRect: (id: number | string) => boolean,
): number | string | null {
  const current = findColumnOf(layout.items, activeId)
  if (current === null) return null
  const nextColumn = layout.columnIds[layout.columnIds.indexOf(current) + step]
  if (nextColumn === undefined) return null
  const index = layout.items[current].indexOf(activeId)
  const others = (layout.items[nextColumn] ?? []).filter((id) => id !== activeId && hasRect(id))
  const target = others[Math.min(index, others.length - 1)]
  return target ?? columnDropId(nextColumn)
}

/** 键盘拖动：setLayout 登记看板最新的排列，coordinates 交给 KeyboardSensor 当 coordinateGetter */
export interface BoardKeyboard {
  setLayout: (layout: KeyboardLayout) => void
  coordinates: KeyboardCoordinateGetter
}

/**
 * 造一个键盘拖动的坐标计算器。左右键自己定落点（见 pickHorizontalTarget），
 * 上下键用收回槽位大小的外框再交给 dnd-kit 的排序键盘算法。排列由界面每次渲染后用 setLayout 更新，按键时读最新的。
 */
export function createBoardKeyboard(): BoardKeyboard {
  let layout: KeyboardLayout = { columnIds: [], items: {} }
  const coordinates: KeyboardCoordinateGetter = (event, args) => {
    const { active, collisionRect, droppableRects } = args.context
    if (!active || !collisionRect) return sortableKeyboardCoordinates(event, args)
    const rect = unscaledCollisionRect(collisionRect, droppableRects.get(active.id))
    const step = event.code === KeyboardCode.Right ? 1 : event.code === KeyboardCode.Left ? -1 : 0
    if (step === 0) {
      return sortableKeyboardCoordinates(event, { ...args, context: { ...args.context, collisionRect: rect } })
    }
    event.preventDefault()
    const targetId = pickHorizontalTarget(layout, Number(active.id), step, (id) => droppableRects.has(id))
    const target = targetId === null ? undefined : droppableRects.get(targetId)
    if (!target) return undefined
    // 传回的是浮层自身外框的左上角，把收回大小造成的偏移补上，收回后的外框才正好压在落点的左上角
    return { x: target.left - (rect.left - collisionRect.left), y: target.top - (rect.top - collisionRect.top) }
  }
  return { setLayout: (next) => (layout = next), coordinates }
}

/**
 * 默认按「拖动任务的四个角离哪个落点最近」选落点，但收起的窄边又窄又高（48 像素宽、整列那么高），
 * 浮起的任务比它宽得多，四个角永远离旁边的任务更近，用四个角几乎选不中它。
 * 所以先看指针：指针落在某个窄边上，就直接选它；否则（包括键盘拖动，没有指针坐标）回到四个角的算法。
 * 复杂度 O(落点数)，一块看板的落点是几十个。
 */
export const boardCollision: CollisionDetection = (args) => {
  const onRail = pointerWithin({ ...args, droppableContainers: args.droppableContainers.filter(isRail) })
  if (onRail.length > 0) return onRail
  // 键盘拖动没有指针坐标，用收回槽位大小的外框，避免放大旋转的浮层偏向同列邻居
  if (args.pointerCoordinates == null) {
    return closestCorners({ ...args, collisionRect: unscaledCollisionRect(args.collisionRect, args.droppableRects.get(args.active.id)) })
  }
  // 临时展开后整列仍是落点。避免浮层四角更靠近相邻列时来回开合。
  const preview = args.droppableContainers.find(c => c.data.current?.preview)
  if (preview) {
    const hits = pointerWithin(args)
    if (hits.some(hit => hit.id === preview.id)) {
      const cards = hits.filter(hit => typeof hit.id === 'number' && hit.id !== args.active.id)
      return cards.length ? cards : hits.filter(hit => hit.id === preview.id)
    }
    // 指针已离开临时列，不能让仍覆盖该列的浮层将其误判成落点。
    return hits.filter(hit => hit.id !== args.active.id)
  }
  return closestCorners({ ...args, droppableContainers: args.droppableContainers.filter(c => !isRail(c)) })
}
