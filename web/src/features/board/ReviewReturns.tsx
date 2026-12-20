import { useQuery } from '@tanstack/react-query'
import { Link } from 'react-router-dom'
import { useTranslation } from '@/i18n/react'
import { request } from '@/lib/api/client'
import type { CardView } from '@/lib/api/types'

const reasons = ['defect', 'correction', 'merge', 'waiting', 'other', 'unknown'] as const
type Entry = { card_id: number; reason: typeof reasons[number] }

// 仅在概览打开时读取最近五百次移列。按轮统计，同一任务在同一分类中只显示一条跳转链接。
export function ReviewReturns({ cards, close }: { cards: CardView[]; close: () => void }) {
  const { t } = useTranslation()
  const board = cards[0]?.board_id
  const { data, isError } = useQuery({
    queryKey: ['review-returns', board],
    queryFn: ({ signal }) => request<Entry[]>(`/boards/${board}/review-returns`, { signal }),
    enabled: !!board, retry: false, staleTime: 0,
  })
  const active = new Map(cards.map(c => [c.id, c]))
  const rows = data?.filter(e => active.has(e.card_id))
  return <section className="border-t pt-4">
    <h3 className="mb-1 font-semibold">{t('returns.title')} · {rows?.length ?? '—'}</h3>
    <p className="mb-2 text-muted-foreground">{isError ? t('returns.error') : t('returns.window')}</p>
    {!!rows?.length && reasons.map(reason => {
      const group = rows.filter(r => r.reason === reason)
      if (!group.length) return null
      return <details key={reason} className="py-1">
        <summary className="cursor-pointer">{t(`returns.${reason}`)} · {group.length}</summary>
        {[...new Set(group.map(r => r.card_id))].map(id => {
          const c = active.get(id)!
          return <Link key={id} to={'?card=' + id} onClick={close}
            className="block rounded-lg px-3 py-2 hover:bg-accent focus-visible:ring-2 [overflow-wrap:anywhere]">
            #{c.number} {c.title}
          </Link>
        })}
      </details>
    })}
  </section>
}
