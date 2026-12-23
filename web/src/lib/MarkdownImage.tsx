import { useEffect, useRef, useState, type PointerEvent } from 'react'
import { Dialog } from 'radix-ui'
import { ChevronLeftIcon, ChevronRightIcon, MinusIcon, PlusIcon, XIcon } from 'lucide-react'
import { useTranslation } from '@/i18n/react'

type Picture = { src: string; alt: string }
type Gallery = { images: Picture[]; index: number }
type Point = { x: number; y: number }
const initial = { x: 0, y: 0, scale: 1 }
const control = 'grid size-9 shrink-0 place-items-center rounded-full text-white hover:bg-white/20 focus-visible:ring-2 focus-visible:ring-white disabled:opacity-30'

// 从交付预览打开时只浏览该区域，避免切换到原型、评论和过期截图。
function galleryFor(trigger: HTMLButtonElement): Gallery {
  const scope = trigger.closest('[data-delivery-preview]') ?? trigger.closest('[data-slot="dialog-content"]') ?? trigger.closest('.markdown') ?? trigger
  const nodes = Array.from(scope.querySelectorAll<HTMLImageElement>('img[data-preview]'))
  const images = nodes.map(image => ({ src: image.getAttribute('src') ?? image.src, alt: image.alt }))
  return { images, index: nodes.findIndex(node => trigger.contains(node)) }
}

export function MarkdownImage({ src, alt, diagram }: Picture & { diagram?: boolean }) {
  const { t } = useTranslation()
  const [gallery, setGallery] = useState<Gallery | null>(null)
  return (
    <Dialog.Root open={!!gallery} onOpenChange={open => { if (!open) setGallery(null) }}>
      <Dialog.Trigger type="button" aria-label={alt || t('delivery.openPreview')} title={t('delivery.openPreview')}
        className={`inline-block max-w-full cursor-zoom-in rounded-lg align-bottom focus-visible:ring-2 focus-visible:ring-ring ${diagram ? 'w-full' : ''}`}
        onClick={event => {
          event.stopPropagation()
          setGallery(galleryFor(event.currentTarget))
        }}>
        <img data-preview="" src={src} alt={alt} loading="lazy" className={diagram ? 'w-full rounded-lg object-contain' : 'max-h-96 max-w-full rounded-lg object-contain'} />
      </Dialog.Trigger>
      {gallery && <Preview gallery={gallery} close={() => setGallery(null)} />}
    </Dialog.Root>
  )
}

function Preview({ gallery, close }: { gallery: Gallery; close: () => void }) {
  const { t } = useTranslation()
  const [index, setIndex] = useState(gallery.index)
  const { images } = gallery
  const image = images[index]!
  const [view, setView] = useState(initial)
  const pointers = useRef(new Map<number, Point>())
  const [surface, setSurface] = useState<HTMLDivElement | null>(null)
  const picture = useRef<HTMLImageElement>(null)

  function change(delta: number) {
    if (!images[index + delta]) return
    pointers.current.clear()
    setView(initial)
    setIndex(index + delta)
    surface?.focus({ preventScroll: true })
  }

  // Keep the point between the fingers stationary during a pinch, and leave
  // enough of the image in view to grab it again after panning.
  function transform(factor: number, from: Point, to = from) {
    const node = picture.current
    if (!node) return
    const width = node.offsetWidth
    const height = node.offsetHeight
    setView(prev => {
      const scale = Math.min(8, Math.max(0.25, prev.scale * factor))
      const ratio = scale / prev.scale
      const clamp = (v: number, max: number) => Math.max(-max, Math.min(max, v))
      const x = to.x + (prev.x - from.x) * ratio
      const y = to.y + (prev.y - from.y) * ratio
      return {
        scale,
        x: clamp(x, Math.max(0, (window.innerWidth + width * scale) / 2 - 80)),
        y: clamp(y, Math.max(0, (window.innerHeight + height * scale) / 2 - 110)),
      }
    })
  }

  useEffect(() => {
    if (!surface) return
    const area = surface
    function wheel(e: WheelEvent) {
      e.preventDefault()
      transform(Math.exp(-e.deltaY * (e.ctrlKey ? 0.01 : 0.002)), point(e))
    }
    // WKWebView exposes trackpad pinch as gesture events, Chromium as ctrl+wheel.
    let last = 1
    function gesture(e: Event) {
      e.preventDefault()
      const scale = (e as Event & { scale: number }).scale
      if (e.type === 'gesturestart') last = 1
      if (scale > 0 && pointers.current.size < 2) {
        transform(scale / last, initial)
        last = scale
      }
    }
    area.addEventListener('wheel', wheel, { passive: false })
    area.addEventListener('gesturestart', gesture, { passive: false })
    area.addEventListener('gesturechange', gesture, { passive: false })
    return () => {
      area.removeEventListener('wheel', wheel)
      area.removeEventListener('gesturestart', gesture)
      area.removeEventListener('gesturechange', gesture)
    }
  }, [surface])

  function move(e: PointerEvent<HTMLImageElement>) {
    const points = pointers.current
    const before = points.get(e.pointerId)
    if (!before) return
    const after = point(e)
    points.set(e.pointerId, after)
    const other = Array.from(points.values()).find(p => p !== after)
    if (!other) return transform(1, before, after)
    const distance = (p: Point) => Math.hypot(p.x - other.x, p.y - other.y)
    const center = (p: Point) => ({ x: (p.x + other.x) / 2, y: (p.y + other.y) / 2 })
    transform(distance(after) / Math.max(1, distance(before)), center(before), center(after))
  }

  return <Dialog.Portal>
    <Dialog.Overlay data-slot="image-overlay" onPointerDown={e => e.stopPropagation()}
      className="fixed inset-0 z-[55] bg-black/80 backdrop-blur-sm"
      onClick={e => { e.stopPropagation(); close() }} />
    <Dialog.Content ref={setSurface} tabIndex={-1} data-escape-cancel="" aria-describedby={undefined}
      className="pointer-events-none! fixed inset-0 z-[55] grid touch-none place-items-center overflow-hidden outline-none"
      onClick={e => e.stopPropagation()}
      onKeyDown={e => {
        if (e.nativeEvent.isComposing) return
        switch (e.key) {
          case 'Escape': close(); break
          case 'ArrowLeft': change(-1); break
          case 'ArrowRight': change(1); break
          case '+': case '=': transform(1.25, initial); break
          case '-': transform(0.8, initial); break
          case '0': setView(initial); break
          default: return
        }
        e.preventDefault()
        e.stopPropagation()
      }}>
      <Dialog.Title className="sr-only">{image.alt || t('delivery.openPreview')}</Dialog.Title>
      <img key={index} ref={picture} src={image.src} alt={image.alt} draggable={false}
        style={{ transform: `translate3d(${view.x}px,${view.y}px,0) scale(${view.scale})` }}
        className="pointer-events-auto max-h-[calc(100dvh-9rem)] max-w-[94vw] cursor-grab touch-none rounded-lg object-contain shadow-2xl select-none active:cursor-grabbing"
        onPointerDown={e => {
          if (e.button !== 0 || pointers.current.size >= 2) return
          e.currentTarget.setPointerCapture(e.pointerId)
          pointers.current.set(e.pointerId, point(e))
        }}
        onPointerMove={move}
        onLostPointerCapture={e => pointers.current.delete(e.pointerId)}
        onDoubleClick={() => setView(initial)} />
      <Dialog.Close aria-label={t('common.close')} className={control + ' pointer-events-auto absolute top-4 right-4 bg-black/60'}>
        <XIcon className="size-5" />
      </Dialog.Close>
      <div className="pointer-events-auto absolute bottom-4 flex items-center gap-1 rounded-full bg-black/75 p-1 text-sm text-white tabular-nums shadow-lg">
        {images.length > 1 && <>
          <button type="button" className={control} aria-label={t('delivery.prevImage')} disabled={!index} onClick={() => change(-1)}><ChevronLeftIcon size={20}/></button>
          <span aria-live="polite">{index + 1} / {images.length}</span>
          <button type="button" className={control} aria-label={t('delivery.nextImage')} disabled={index === images.length - 1} onClick={() => change(1)}><ChevronRightIcon size={20}/></button>
          <span className="mx-1 h-4 w-px bg-white/25"/>
        </>}
        <button type="button" className={control} aria-label={t('delivery.zoomOut')} disabled={view.scale <= 0.25} onClick={() => transform(0.8, initial)}><MinusIcon size={18}/></button>
        <button type="button" className="min-w-12 rounded-lg py-1 hover:bg-white/15" aria-label={t('delivery.resetZoom')} onClick={() => setView(initial)}>{Math.round(view.scale * 100)}%</button>
        <button type="button" className={control} aria-label={t('delivery.zoomIn')} disabled={view.scale >= 8} onClick={() => transform(1.25, initial)}><PlusIcon size={18}/></button>
      </div>
    </Dialog.Content>
  </Dialog.Portal>
}

function point(e: { clientX: number; clientY: number }) {
  return { x: e.clientX - window.innerWidth / 2, y: e.clientY - window.innerHeight / 2 }
}
