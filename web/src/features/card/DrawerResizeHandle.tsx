import { useLayoutEffect, useRef } from 'react'
import { useTranslation } from '@/i18n/react'

const storageKey = 'slate.card.drawerWidth'
const minimum = 480
const boardMinimum = 280

function maximum(drawer: HTMLElement) {
  return Math.max(minimum, (drawer.parentElement?.clientWidth ?? window.innerWidth) - boardMinimum)
}

// 调整时只更新抽屉布局，不让编辑器和评论列表逐帧重新渲染。
function resize(drawer: HTMLElement, width: number) {
  if (width > 0) drawer.style.setProperty('--drawer-width', width + 'px')
  else drawer.style.removeProperty('--drawer-width')
}

function save(width: number) {
  try {
    if (width) localStorage.setItem(storageKey, String(width))
    else localStorage.removeItem(storageKey)
  } catch { /* 禁用存储时仍可调整当前抽屉。 */ }
}

export function DrawerResizeHandle() {
  const { t } = useTranslation()
  const handle = useRef<HTMLDivElement>(null)
  const start = useRef<{ x: number; width: number; id: number; target?: number } | null>(null)
  useLayoutEffect(() => {
    const edge = handle.current!
    const drawer = edge.parentElement!
    try {
      const saved = Number(localStorage.getItem(storageKey))
      if (Number.isFinite(saved) && saved >= minimum) resize(drawer, saved)
    } catch { /* 使用默认宽度。 */ }
    const measure = () => {
      edge.setAttribute('aria-valuenow', String(drawer.offsetWidth))
      edge.setAttribute('aria-valuemax', String(maximum(drawer)))
    }
    measure()
    const observer = new ResizeObserver(measure)
    observer.observe(drawer)
    if (drawer.parentElement) observer.observe(drawer.parentElement)
    window.addEventListener('resize', measure)
    return () => {
      observer.disconnect()
      window.removeEventListener('resize', measure)
    }
  }, [])

  const clamp = (drawer: HTMLElement, width: number) => Math.min(maximum(drawer), Math.max(minimum, Math.round(width)))
  return <div ref={handle} role="separator" tabIndex={0} aria-label={t('card.title')}
    aria-orientation="vertical" aria-valuemin={minimum}
    className="card-dock-handle absolute inset-y-0 left-0 z-20 hidden w-2 cursor-col-resize touch-none select-none hover:border-l-2 hover:border-ring focus-visible:border-l-2 focus-visible:border-ring active:border-l-2 active:border-ring"
    onDoubleClick={event => {
      resize(event.currentTarget.parentElement!, 0)
      save(0)
    }}
    onKeyDown={event => {
      if (event.key !== 'ArrowLeft' && event.key !== 'ArrowRight') return
      event.preventDefault()
      const drawer = event.currentTarget.parentElement!
      const width = clamp(drawer, drawer.offsetWidth + (event.key === 'ArrowLeft' ? 16 : -16))
      resize(drawer, width)
      save(width)
    }}
    onPointerDown={event => {
      if (event.button !== 0 || !event.isPrimary) return
      event.preventDefault()
      event.currentTarget.setPointerCapture(event.pointerId)
      start.current = { x: event.clientX, width: event.currentTarget.parentElement!.offsetWidth, id: event.pointerId }
    }}
    onPointerMove={event => {
      const drag = start.current
      if (drag?.id !== event.pointerId) return
      drag.target = clamp(event.currentTarget.parentElement!, drag.width + drag.x - event.clientX)
      resize(event.currentTarget.parentElement!, drag.target)
    }}
    onLostPointerCapture={event => {
      const drag = start.current
      if (drag?.id !== event.pointerId) return
      start.current = null
      // 松手时布局可能还在过渡，保存拖动目标值，避免记住中间帧。
      if (drag.target !== undefined) save(drag.target)
    }}
  />
}
