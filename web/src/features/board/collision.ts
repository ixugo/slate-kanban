// 看板的拖拽碰撞检测：决定拖动中的任务此刻落在哪个落点上。

import {
  closestCorners,
  pointerWithin,
  type ClientRect,
  type CollisionDetection,
  type DroppableContainer,
  type KeyboardCoordinateGetter,
} from '@dnd-kit/core'
import { sortableKeyboardCoordinates } from '@dnd-kit/sortable'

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

/** 键盘拖动的坐标：用收回槽位大小的外框再交给 dnd-kit 的排序键盘算法。 */
export const boardKeyboardCoordinates: KeyboardCoordinateGetter = (event, args) => {
  const { active, collisionRect, droppableRects } = args.context
  if (!active || !collisionRect) return sortableKeyboardCoordinates(event, args)
  const rect = unscaledCollisionRect(collisionRect, droppableRects.get(active.id))
  return sortableKeyboardCoordinates(event, { ...args, context: { ...args.context, collisionRect: rect } })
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
  return closestCorners(args)
}
