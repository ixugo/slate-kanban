import { useLayoutEffect, useRef, useState, type ReactNode } from 'react'

// Keep the actual page mounted until the return trip finishes. Reversing an
// in-flight animation also handles Escape or a second click during expansion.
export function ProjectReveal({ id, open, label, children }: {
  id: string
  open: boolean
  label: string
  children: ReactNode
}) {
  const panel = useRef<HTMLElement>(null)
  const [mounted, setMounted] = useState(open)
  if (open && !mounted) setMounted(true)

  useLayoutEffect(() => {
    const node = panel.current
    if (!node) return
    const trigger = document.querySelector(`[data-reveal="${id}"]`)
    const previous = node.getAnimations?.()[0]
    if (!node.animate || window.matchMedia?.('(prefers-reduced-motion: reduce)').matches || (!previous && !trigger)) {
      previous?.cancel()
      if (!open) setMounted(false)
      return
    }
    let animation = previous
    if (!animation) {
      const button = trigger!.getBoundingClientRect()
      const bounds = node.getBoundingClientRect()
      const x = button.left + button.width / 2 - bounds.left
      const y = Math.max(0, button.top - bounds.top)
      const bottom = Math.max(y + 8, button.bottom - bounds.top)
      const start = `inset(${y}px calc(100% - ${x + 16}px) calc(100% - ${bottom}px) ${x - 16}px round 16px)`
      animation = node.animate([{ clipPath: start }, { clipPath: 'inset(0 round 0)' }],
        { duration: 300, easing: 'cubic-bezier(.2,.8,.2,1)', fill: 'both' })
      if (!open) animation.finish()
    }
    animation.playbackRate = open ? 1 : -1.8
    animation.play()
    animation.onfinish = () => {
      animation.cancel()
      if (!open) setMounted(false)
    }
    return () => { animation.onfinish = null }
  }, [id, open])

  return mounted ? (
    <section id={id} ref={panel} aria-label={label} inert={!open}
      className="absolute inset-0 z-20 flex min-h-0 flex-col bg-background">
      {children}
    </section>
  ) : null
}
