import { useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Link } from 'react-router-dom'
import { MessageSquareIcon } from 'lucide-react'
import { useDesktopChat } from '@/lib/useDesktopChat'
import { useTranslation } from '@/i18n/react'
import { Button } from '@/components/ui/button'
import { chatTaskSessions } from '@/features/chat/chatApi'
import type { CardDetail } from '@/lib/api/types'

export function TaskSessionLinks({card}:{card:CardDetail}) {
  const bridge=useDesktopChat()
  const {t}=useTranslation()
  const [open,setOpen]=useState(false)
  const query=useQuery({queryKey:['task-chat-sessions',bridge,card.board_id,card.id],queryFn:({signal})=>chatTaskSessions(bridge!,card.board_id,card.id,signal),enabled:open&&!!bridge,refetchInterval:open?30000:false})
  if(!bridge)return null
  return <section className="space-y-2">
    <Button variant="outline" size="sm" onClick={()=>setOpen(v=>!v)} aria-expanded={open}><MessageSquareIcon/>{t('chat.taskSessions')}</Button>
    {open&&<div className="space-y-2 rounded-2xl border p-3">
      <p className="text-xs text-muted-foreground">{t('chat.taskSessionsHint')}</p>
      {query.isPending&&<p>{t('common.loading')}</p>}
      {query.isError&&<p role="alert">{t('chat.failed')}</p>}
      {query.data?.length===0&&<p className="text-ui text-muted-foreground">{t('chat.noHistory')}</p>}
      {query.data?.map(s=><Link key={s.id} to={`/chat?session=${s.id}&host=${s.host}&board=${card.board_id}`} className="block rounded-2xl border px-3 py-2 text-ui hover:bg-secondary">
        <span className="font-medium">{s.task_phase==='review'?t('card.terminal.review'):t('card.terminal.development')}</span> · {s.host}
        <p className="truncate text-xs text-muted-foreground">{s.title}</p>
      </Link>)}
    </div>}
  </section>
}
