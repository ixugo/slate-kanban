import { useLayoutEffect, useRef, useState, type ReactNode } from 'react'

export function ProjectReveal({ id, open, label, children, keepMounted = false }: {
  id: string
  open: boolean
  label: string
  children: ReactNode
  keepMounted?: boolean
}) {
  const panel = useRef<HTMLElement>(null)
  const [phase, setPhase] = useState<'visible' | 'hidden' | 'absent'>(open ? 'visible' : 'absent')
  if (open && phase !== 'visible') setPhase('visible')

  useLayoutEffect(() => {
    const node = panel.current
    if (!node || phase !== 'visible') return
    const trigger = document.querySelector(`[data-reveal="${id}"]`)
    const finish = () => {
      if (!open) setPhase(keepMounted ? 'hidden' : 'absent')
    }
    if (open && keepMounted) node.querySelector('textarea')?.focus({ preventScroll: true })
    // Sample the current painted shape before cancelling an interrupted transition.
    const current = getComputedStyle(node).clipPath
    node.getAnimations?.().forEach(animation => animation.cancel())
    if (!trigger || !node.animate || window.matchMedia?.('(prefers-reduced-motion: reduce)').matches) {
      finish()
      return
    }
    const button = trigger.getBoundingClientRect()
    const bounds = node.getBoundingClientRect()
    const top = Math.max(0, button.top - bounds.top)
    const bottom = Math.max(top + 8, button.bottom - bounds.top)
    const origin = `inset(${top}px ${bounds.right - button.right}px ${bounds.height - bottom}px ${button.left - bounds.left}px round 16px)`
    const full = 'inset(0px 0px 0px 0px round 0px)'
    const from = current !== 'none' ? current : open ? origin : full
    // A forward close has its own easing. Reversing a fast ease-out leaves
    // almost the entire panel visible until the last few frames.
    const animation = node.animate([{ clipPath: from }, { clipPath: open ? full : origin }], {
      id: open ? 'expand' : 'collapse',
      duration: open ? 300 : 260,
      easing: open ? 'cubic-bezier(.2,.8,.2,1)' : 'cubic-bezier(.35,0,.55,1)',
      fill: 'both',
    })
    animation.onfinish = () => {
      if (open) animation.cancel()
      finish()
    }
    return () => { animation.onfinish = null }
  }, [id, open, keepMounted, phase])

  return phase !== 'absent' ? (
    <section id={id} ref={panel} aria-label={label} inert={!open}
      style={phase === 'hidden' ? { display: 'none' } : undefined}
      className="absolute inset-0 z-20 flex min-h-0 flex-col bg-background">
      {children}
    </section>
  ) : null
}
