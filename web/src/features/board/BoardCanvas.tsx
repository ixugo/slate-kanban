// 横向滚动的列画布，接上 dnd-kit 多容器拖拽。

import {
  DndContext,
  DragOverlay,
  KeyboardCode,
  KeyboardSensor,
  PointerSensor,
  TouchSensor,
  useDndContext,
  useSensor,
  useSensors,
  type DragEndEvent,
  type DragOverEvent,
  type DragStartEvent,
} from '@dnd-kit/core'
import { useLayoutEffect, useMemo, useRef, useState, type KeyboardEvent } from 'react'
import { flushSync } from 'react-dom'
import type { Card, CardView, Column } from '@/lib/api/types'
import { buildItems, findColumnOf, moveToColumn, pickShownItems, type Items, type MovePlan, type Settling } from './dnd'
import { boardCollision, createBoardKeyboard } from './collision'
import { handleDragEnd } from './handleDragEnd'
import { createDropAnimation, prefersReducedMotion } from './dropAnimation'
import { ColumnView } from './ColumnView'
import { CardTileOverlay } from './CardTile'
import type { CollapsedColumnsHandle } from './useCollapsedColumns'
import type { SearchHighlights } from './searchHighlights'

interface BoardCanvasProps {
  collapse: CollapsedColumnsHandle
  columns: Column[]
  cardsById: Map<number, CardView>
  visibleIds: ReadonlySet<number> | null
  highlights?: SearchHighlights
  reviewOnly?: boolean
  dragDisabled: boolean
  /** 搜索框有文字时提供清空回调，拾起卡片后恢复完整看板 */
  onClearSearch?: () => void
  onMove: (cardId: number, plan: MovePlan) => void
  addColumnId: number | null
  onAddOpen: (columnId: number) => void
  onAddClose: () => void
  onAddCard: (columnId: number, title: string) => Promise<Card>
  addBusy?: boolean
}

/** 浮层完成初次测量后再恢复搜索隐藏的任务，避免卡片回到原列位置时浮层跟着跳动。 */
function DragOverlayReady({ onReady }: { onReady: () => void }) {
  const { active, dragOverlay } = useDndContext()
  const ready = active !== null && dragOverlay.rect !== null
  useLayoutEffect(() => {
    if (ready) onReady()
  }, [ready, onReady])
  return null
}

/**
 * dnd-kit 激活指针拖拽后会阻止 click 传播，链接的浏览器默认跳转仍需取消。
 * 保护这一次指针操作直到 click 或下一次按下，Escape 取消后再松手也不会误开任务。
 */
function guardDragLinkClick(): () => void {
  const controller = new AbortController()
  /** 一次操作结束后移除所有临时监听器。 */
  const stop = () => controller.abort()
  const options = { capture: true, signal: controller.signal }
  document.addEventListener('click', (event) => {
    if (event.detail > 0 && event.target instanceof Element && event.target.closest('a[data-card-id]')) {
      event.preventDefault()
    }
    stop()
  }, options)
  document.addEventListener('pointerdown', stop, options)
  document.addEventListener('touchstart', stop, options)
  return stop
}

/** 看板列与拖拽上下文 */
export function BoardCanvas({
  collapse,
  columns,
  cardsById,
  visibleIds,
  highlights,
  reviewOnly,
  dragDisabled,
  onClearSearch,
  onMove,
  addColumnId,
  onAddOpen,
  onAddClose,
  onAddCard,
  addBusy,
}: BoardCanvasProps) {
  const cards = useMemo(() => [...cardsById.values()], [cardsById])
  const baseItems = useMemo(() => buildItems(columns, cards, visibleIds, reviewOnly), [columns, cards, visibleIds, reviewOnly])
  const [preview, setPreview] = useState<number | null>(null)
  const [dragItems, setDragItems] = useState<Items | null>(null)
  const [settling, setSettling] = useState<Settling | null>(null)
  const [activeId, setActiveId] = useState<number | null>(null)
  const [waitingForOverlay, setWaitingForOverlay] = useState(false)
  const originalRef = useRef<Items>(baseItems)
  const stopDragClickGuard = useRef<(() => void) | null>(null)
  const shownItems = pickShownItems(dragItems, settling, baseItems)
  // 键盘左右键要按任务实时所在的列定落点，每次渲染后把最新排列登记给键盘计算器，按键时读
  const [keyboard] = useState(createBoardKeyboard)
  useLayoutEffect(() => {
    keyboard.setLayout({ columnIds: columns.map((c) => c.id), items: dragItems ?? shownItems })
  })
  const dropAnimation = useMemo(() => createDropAnimation(prefersReducedMotion()), [])

  useLayoutEffect(() => () => stopDragClickGuard.current?.(), [])

  const pointer = useRef<number | null>(null)
  useLayoutEffect(() => {
    const id = pointer.current
    if (activeId === null || id === null) return
    // The pointer may be released outside the WebView without a pointerup.
    // Cancel through the sensor so its listeners and internal state are cleared too.
    const cancel = () => document.dispatchEvent(new PointerEvent('pointercancel', { pointerId: id }))
    const checkButtons = (e: PointerEvent) => {
      if (e.pointerId === id && e.pointerType === 'mouse' && !e.buttons) cancel()
    }
    window.addEventListener('blur', cancel)
    document.addEventListener('pointermove', checkButtons, true)
    return () => {
      window.removeEventListener('blur', cancel)
      document.removeEventListener('pointermove', checkButtons, true)
    }
  }, [activeId])

  const sensors = useSensors(
    useSensor(PointerSensor, { activationConstraint: { distance: 6 } }),
    useSensor(TouchSensor, { activationConstraint: { delay: 200, tolerance: 5 } }),
    useSensor(KeyboardSensor, {
      coordinateGetter: keyboard.coordinates,
      keyboardCodes: {
        start: [KeyboardCode.Space],
        cancel: [KeyboardCode.Esc],
        end: [KeyboardCode.Space],
      },
    }),
  )

  /** 拖动前记住完整排列。鼠标和触摸需要先固定浮层位置，键盘拾起则直接定位到任务原位。 */
  const onDragStart = (e: DragStartEvent) => {
    const id = Number(e.active.id)
    const initialItems = visibleIds === null ? shownItems : buildItems(columns, cards, null)
    originalRef.current = initialItems
    pointer.current = e.activatorEvent instanceof PointerEvent ? e.activatorEvent.pointerId : null
    const pointerDrag = !(e.activatorEvent instanceof KeyboardEvent)
    stopDragClickGuard.current?.()
    stopDragClickGuard.current = pointerDrag ? guardDragLinkClick() : null
    const waitForOverlay = onClearSearch !== undefined && pointerDrag
    setWaitingForOverlay(waitForOverlay)
    if (!waitForOverlay) onClearSearch?.()
    setSettling(null)
    setDragItems(waitForOverlay ? shownItems : initialItems)
    setActiveId(id)
  }

  /**
   * 搜索中用键盘拾起任务时，先同步清空搜索，让完整看板在 dnd-kit 测量位置前渲染完。
   * 之后的测量、方向键和落点计算就和没搜索时完全一样，不会在拾起后才重排导致落点错位。
   */
  const onKeyDownCapture = (event: KeyboardEvent<HTMLDivElement>) => {
    if (event.code !== KeyboardCode.Space || activeId !== null || dragDisabled || !onClearSearch) return
    if (!(event.target instanceof Element) || !event.target.closest('[data-card-id]')) return
    flushSync(onClearSearch)
  }

  /** 初次浮层坐标已固定，立即清空搜索并用完整排列开始拖拽。 */
  const onOverlayReady = () => {
    onClearSearch?.()
    setDragItems(originalRef.current)
    setWaitingForOverlay(false)
  }

  // 待审核交付可以排序，但不能通过拖动绕开审核。预览与松手使用同一限制。
  const outsideDelivery = (active: number, over: NonNullable<DragOverEvent['over']>) => {
    const card = cardsById.get(active)
    if (!card?.pending_acceptance) return false
    const target = over.data.current?.type === 'column' ? over.data.current.columnId : cardsById.get(Number(over.id))?.column_id
    return target !== card.column_id
  }

  /** 浮层尚未固定时忽略过渡落点；恢复完整排列后按真实任务位置预览拖动。 */
  const onDragOver = (e: DragOverEvent) => {
    const active = Number(e.active.id)
    const over = e.over
    if (!over || outsideDelivery(active, over) || dragDisabled || waitingForOverlay || dragItems === null) {
      if (preview !== null) setDragItems(originalRef.current)
      setPreview(null)
      return
    }
    const overData = over.data.current as { type?: string; columnId?: number } | undefined
    const targetColumnId = overData?.columnId
    const target = overData?.type === 'column' ? targetColumnId : findColumnOf(dragItems, Number(over.id))
    setPreview(target != null && collapse.isCollapsed(target) ? target : null)
    if (overData?.type === 'column' && targetColumnId !== undefined) {
      setDragItems((prev) => (prev ? moveToColumn(prev, active, targetColumnId, prev[targetColumnId]?.length ?? 0) : prev))
      return
    }
    // 不是列就是另一个任务，任务的 over.id 就是任务编号
    const overId = Number(over.id)
    const overColumn = findColumnOf(dragItems, overId)
    if (overColumn === null) return
    const index = dragItems[overColumn].indexOf(overId)
    setDragItems((prev) =>
      prev ? moveToColumn(prev, active, overColumn, index < 0 ? prev[overColumn].length : index) : prev,
    )
  }

  /** 取消拖拽或过快松手时清空已激活的搜索，并恢复任务排列。 */
  const endDrag = (restore: boolean) => {
    if (waitingForOverlay) {
      onClearSearch?.()
      setWaitingForOverlay(false)
    }
    setPreview(null)
    setActiveId(null)
    if (restore) setDragItems(null)
  }

  /** 松手时用完整的拖动前后顺序计算移动参数，取消未完成测量的拖动。 */
  const onDragEnd = (e: DragEndEvent) => {
    const active = Number(e.active.id)
    const over = e.over
    const workItems = dragItems ?? baseItems
    if (!over || outsideDelivery(active, over) || dragDisabled || waitingForOverlay) {
      endDrag(true)
      return
    }
    const overData = over.data.current as { type?: string } | undefined
    const overIsColumn = overData?.type === 'column'
    // 落在列上时 over.id 是 columnDropId 生成的字符串，不是任务编号；这种情况 handleDragEnd 不看 overId
    const overId = overIsColumn ? 0 : Number(over.id)
    const { items: next, plan } = handleDragEnd(workItems, originalRef.current, active, overId, overIsColumn)
    // 有移动时先保持松手时的排列，等乐观更新落地再换成服务端数据；
    // 否则这一瞬间任务会退回旧位置，落下动画就飞向旧位置，再跳到新位置
    setSettling(plan ? { items: next, base: baseItems } : null)
    setDragItems(null)
    setPreview(null)
    setActiveId(null)
    if (plan) {
      if (collapse.isCollapsed(plan.columnId)) collapse.expandColumn(plan.columnId)
      onMove(active, plan)
    }
  }

  const activeCard = activeId !== null ? cardsById.get(activeId) : undefined

  return (
    <DndContext
      sensors={sensors}
      collisionDetection={boardCollision}
      onDragStart={onDragStart}
      onDragOver={onDragOver}
      onDragEnd={onDragEnd}
      onDragCancel={() => endDrag(true)}
    >
      <div
        className="flex min-h-0 flex-1 snap-x snap-mandatory gap-3 overflow-x-auto px-4 pt-1 pb-4 sm:px-6"
        onKeyDownCapture={onKeyDownCapture}
      >
        {columns.map((column, columnIndex) => {
          const ids = shownItems[column.id] ?? []
          if (reviewOnly && !ids.length) return null
          const columnCards = ids.map((id) => cardsById.get(id)).filter((c): c is CardView => c !== undefined)
          return (
            <ColumnView
              key={column.id}
              column={column}
              cards={columnCards}
              cardIds={ids}
              addOpen={addColumnId === column.id}
              onAddOpen={() => onAddOpen(column.id)}
              onAddClose={onAddClose}
              onAddCard={(title) => onAddCard(column.id, title)}
              addBusy={addBusy}
              dragDisabled={dragDisabled}
              highlights={highlights}
              preview={preview === column.id}
              collapsed={preview !== column.id && collapse.isCollapsed(column.id)}
              columnIndex={columnIndex}
              columnCount={columns.length}
              onExpand={() => collapse.expandColumn(column.id)}
              onCollapse={() => collapse.collapseColumn(column.id)}
            />
          )
        })}
      </div>
      <DragOverlay dropAnimation={dropAnimation}>
        {activeCard ? <CardTileOverlay card={activeCard} /> : null}
      </DragOverlay>
      {waitingForOverlay && <DragOverlayReady onReady={onOverlayReady} />}
    </DndContext>
  )
}
