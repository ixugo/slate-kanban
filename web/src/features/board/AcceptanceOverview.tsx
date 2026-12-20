import { Link } from 'react-router-dom'
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from '@/components/ui/sheet'
import { useTranslation } from '@/i18n/react'
import type { CardView } from '@/lib/api/types'

import { ReviewReturns } from './ReviewReturns'
import { summarize } from './acceptanceStats'

// 按稳定的展示顺序列出交付范围和历史未知项。
const kinds = ['prototype', 'full', 'limited', 'integration', 'unknown'] as const

// 每行直接进入对应卡片，保留现有详情的双向关联导航。
function Tasks({ cards, close }: { cards: CardView[]; close: () => void }) {
  return cards.map(card => (
    <Link key={card.id} to={'?card=' + card.id} onClick={close}
      className="block rounded-lg px-2 py-2 hover:bg-accent focus-visible:ring-2 focus-visible:ring-ring [overflow-wrap:anywhere]">
      <span className="mr-2 text-muted-foreground">#{card.number}</span>{card.title}
      {card.done && card.delivery_scope?.unverified?.map(({ item, owner }, i) =>
        <p key={i} className="mt-1 text-muted-foreground">{item} · {owner}</p>)}
    </Link>
  ))
}

// 只在抽屉打开时计算，避免看板实时刷新时反复扫描。
export default function AcceptanceOverview({ cards, open, onOpenChange }: {
  cards: CardView[]; open: boolean; onOpenChange: (open: boolean) => void
}) {
  const { t } = useTranslation()
  const s = summarize(cards)
  // 先关闭抽屉，让任务详情接管焦点。
  const close = () => onOpenChange(false)
  return <Sheet open={open} onOpenChange={onOpenChange}>
    <SheetContent className="gap-0 data-[side=right]:w-full">
      <SheetHeader className="border-b pr-14">
        <SheetTitle>{t('overview.title')}</SheetTitle>
        <SheetDescription>{t('overview.description')}</SheetDescription>
      </SheetHeader>
      {!cards.length ? <p className="p-5 text-muted-foreground">{t('overview.empty')}</p> :
        <div className="min-h-0 space-y-5 overflow-y-auto p-5 text-ui tabular-nums">
          <div className="flex justify-between font-semibold">{t('scope.delivered')}<span>{s.delivered} / {cards.length}</span></div>
          <progress className="block h-1.5 w-full rounded-full accent-primary" aria-label={t('scope.delivered')} value={s.delivered} max={cards.length} />
          {!!s.delivered && <Breakdown stats={s} />}
          {!!s.linked && <div className="flex justify-between font-medium">{t('overview.linked')}<span>{s.linkedDone} / {s.linked}</span></div>}
          <section className="border-t pt-4">
            <h3 className="mb-2 font-semibold">{t('overview.checks')}{s.delivered > 0 && !s.kinds.unknown && ` · ${s.checks}`}</h3>
            {!s.delivered ? <p>{t('overview.none')}</p> : s.kinds.unknown > 0 ?
              <p className="mb-2 rounded-lg bg-secondary p-3 font-medium">
                {t(s.kinds.unknown === s.delivered ? 'overview.missing' : 'overview.partial')}
              </p> : !s.checks && <p className="text-muted-foreground">{t('overview.clear')}</p>}
            <Tasks cards={s.risks} close={close} />
          </section>
          {open && <ReviewReturns cards={cards} close={close} />}
          {!!s.open.length && <section className="border-t pt-4">
            <h3 className="mb-2 font-semibold">{t('overview.open')} · {s.open.length}</h3>
            <Tasks cards={s.open} close={close} />
          </section>}
        </div>}
    </SheetContent>
  </Sheet>
}

// 不为历史任务推断范围或审核结果，缺少记录时单独列出。
function Breakdown({ stats }: { stats: ReturnType<typeof summarize> }) {
  const { t } = useTranslation()
  return <div className="grid grid-cols-2 gap-5">
    <section>
      <h3 className="mb-2 font-semibold">{t('scope.title')}</h3>
      <dl>{kinds.map(k => <div key={k} className="flex justify-between gap-1 py-1">
        <dt className="text-muted-foreground">{k === 'unknown' ? t('overview.unknown') : t(`scope.${k}`)}</dt>
        <dd>{stats.kinds[k]}</dd>
      </div>)}</dl>
    </section>
    <section>
      <h3 className="mb-2 font-semibold">{t('overview.human')}</h3>
      <dl>{(['approved', 'pending', 'unknown'] as const).map(k => <div key={k} className="flex justify-between gap-1 py-1">
        <dt className="text-muted-foreground">{t(`overview.${k}`)}</dt>
        <dd>{k === 'unknown' ? stats.delivered - stats.approved - stats.pending : stats[k]}</dd>
      </div>)}</dl>
    </section>
  </div>
}
