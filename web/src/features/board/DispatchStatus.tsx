import { useQuery } from '@tanstack/react-query'
import { Link } from 'react-router-dom'
import { Sheet, SheetContent, SheetHeader, SheetTitle, SheetDescription } from '@/components/ui/sheet'
import { useTranslation } from '@/i18n/react'
import { request } from '@/lib/api/client'
import type { CardView } from '@/lib/api/types'

// 只在抽屉打开时刷新，查询不会延长任何心跳或租约。
const refreshMs = 10_000
type State = 'online' | 'paused' | 'unknown' | 'expired'
type Reason = 'claimed' | 'human' | 'waiting' | 'backoff' | 'assigned' | 'unavailable' | 'busy' | 'no_worker' | 'ready'
interface Status {
  desktop: State
  desktop_at?: string
  mcp: State
  mcp_at?: string
  last_claim?: string
  last_dispatch?: string
  eligible: number
  queue: {
    card_id: number
    reason: Reason
    wait_seconds?: number
    risk?: { state: 'conflict' | 'clean' | 'unknown'; target: string; shared_paths: string[] | null; truncated: boolean }
  }[]
}

// 未上报不表示离线。使用本地时区显示服务记录的事件时间。
function stamp(at?: string) {
  return at ? new Date(at).toLocaleString() : '—'
}

// 空闲卡还要看是否有可用的调度来源，不能把“可领取”误报为正在执行。
function explain(status: Status, reason: Reason) {
  if (reason !== 'ready') return reason
  if (status.desktop === 'online' || status.mcp === 'online') return reason
  if (status.desktop === 'paused') return 'paused'
  return status.desktop === 'expired' || status.mcp === 'expired' ? 'expired' : 'unknown'
}

// 按当前整板快照映射任务，每次渲染 O(卡数)，未知或已移除的卡不提供错误链接。
export default function DispatchStatus({ boardId, cards, close }: {
  boardId: number; cards: CardView[]; close: () => void
}) {
  const { t } = useTranslation()
  const {data, isError} = useQuery({
    queryKey: ['dispatch-status', boardId],
    queryFn: ({ signal }) => request<Status>(`/boards/${boardId}/dispatch-status`, { signal }),
    refetchInterval: refreshMs, staleTime: 0, retry: false,
  })
  const byId = new Map(cards.map(c => [c.id, c]))
  return <Sheet open onOpenChange={open => { if (!open) close() }}>
    <SheetContent className="gap-0 data-[side=right]:w-full">
      <SheetHeader className="border-b pr-14">
        <SheetTitle>{t('dispatchPanel.title')}</SheetTitle>
        <SheetDescription>{t('dispatchPanel.description')}</SheetDescription>
      </SheetHeader>
      {isError ? <p role="alert" className="p-5">{t('dispatchPanel.error')}</p> : !data ?
        <p role="status" className="p-5">{t('dispatchPanel.loading')}</p> :
        <div className="min-h-0 space-y-4 overflow-y-auto p-5 text-ui tabular-nums">
          {(['desktop', 'mcp'] as const).map(key =>
            <section key={key}>
              <div className="flex items-center justify-between gap-2">
                <h3 className="font-medium">{t(`dispatchPanel.${key}`)}</h3>
                <span className={data[key]==='online'?'text-emerald-600':'text-muted-foreground'}>{t(`dispatchPanel.${data[key]}`)}</span>
              </div>
              <div className="text-muted-foreground">{t('dispatchPanel.last')} · {stamp(data[`${key}_at`])}</div>
            </section>)}
          <div className="flex justify-between gap-2 border-t pt-3">{t('dispatchPanel.lastDispatch')}<span>{stamp(data.last_dispatch)}</span></div>
          <div className="flex justify-between gap-2 border-b pb-3">{t('dispatchPanel.lastClaim')}<span>{stamp(data.last_claim)}</span></div>
          <div className="flex justify-between font-semibold">{t('dispatchPanel.ready')}<span>{data.eligible} / {data.queue.length}</span></div>
          {!data.queue.length && <p className="text-muted-foreground">{t('dispatchPanel.empty')}</p>}
          <div>{data.queue.map(row => {
            const card = byId.get(row.card_id)
            if (!card) return null
            return <Link key={card.id} to={'?card='+card.id} onClick={close}
              className="flex items-baseline justify-between gap-3 rounded-lg px-2 py-2 hover:bg-accent focus-visible:ring-2 focus-visible:ring-ring">
              <span className="min-w-0">
                <span className="block truncate"><span className="mr-1 text-muted-foreground">#{card.number}</span> {card.title}</span>
                {row.wait_seconds != null && <span className="block text-muted-foreground">{t('dispatchPanel.reviewWait')} · {row.wait_seconds}{t('dispatchPanel.seconds')}</span>}
                {row.risk && <span className={row.risk.state === 'conflict' ? 'block text-destructive' : 'block text-muted-foreground'}>
                  {t(`dispatchPanel.${row.risk.state === 'unknown' ? 'unchecked' : row.risk.state}`)} {row.risk.target.slice(0, 6)}
                  {!!row.risk.shared_paths?.length && <span className="block [overflow-wrap:anywhere]">{t('dispatchPanel.shared')} · {row.risk.shared_paths.join(', ')}{row.risk.truncated ? '…' : ''}</span>}
                </span>}
              </span>
              <span className="max-w-1/2 shrink-0 text-right text-muted-foreground">{t(`dispatchPanel.${explain(data,row.reason)}`)}</span>
            </Link>
          })}</div>
        </div>}
    </SheetContent>
  </Sheet>
}
