import { useRef, useState, type ReactNode } from 'react'
import { useTranslation } from '@/i18n/react'

const storageKey = 'slate.chat.historyWidth'
const clamp = (width: number) => Math.max(168, Math.min(480, width))

export function HistoryPane({children}: {children: ReactNode}) {
  const { t } = useTranslation()
  const [width,setWidth] = useState(() => clamp(Number(localStorage.getItem(storageKey)) || 240))
  const start = useRef<{x:number; width:number} | null>(null)
  function save(next: number) {
    setWidth(clamp(next))
    localStorage.setItem(storageKey, String(clamp(next)))
  }
  return <aside className="chat-history relative flex max-w-[45%] shrink-0 flex-col gap-2 bg-muted/25 p-3" style={{width}}>
    {children}
    <div role="separator" tabIndex={0} aria-label={t('chat.history')} aria-orientation="vertical"
      aria-valuenow={width} aria-valuemin={168} aria-valuemax={480}
      className="absolute inset-y-0 -right-1 z-20 w-2 cursor-col-resize touch-none select-none after:absolute after:inset-y-0 after:left-1/2 after:w-px after:bg-border hover:after:bg-foreground/50 focus-visible:after:bg-ring active:after:bg-ring"
      onDoubleClick={()=>save(240)}
      onKeyDown={e=>{
        if(e.key!=='ArrowLeft' && e.key!=='ArrowRight') return
        e.preventDefault()
        save(width+(e.key==='ArrowLeft'?-16:16))
      }}
      onPointerDown={e=>{
        if(e.button!==0) return
        e.preventDefault()
        e.currentTarget.setPointerCapture(e.pointerId)
        start.current={x:e.clientX,width:e.currentTarget.parentElement!.getBoundingClientRect().width}
      }}
      onPointerMove={e=>{
        if(!start.current || !e.currentTarget.hasPointerCapture(e.pointerId)) return
        const max = (e.currentTarget.parentElement!.parentElement!.clientWidth * .45)
        setWidth(clamp(Math.round(Math.min(max,start.current.width+e.clientX-start.current.x))))
      }}
      onLostPointerCapture={()=>{start.current=null; save(width)}}/>
  </aside>
}
