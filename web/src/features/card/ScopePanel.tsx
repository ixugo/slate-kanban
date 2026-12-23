import type { CardView } from '@/lib/api/types'
import type { CardReferenceRenderer } from '@/lib/markdown'
import { useTranslation } from '@/i18n/react'

const reverse = { follow_up_of: 'followUps', regression_of: 'regressions', verifies: 'checks' } as const
type Relation = keyof typeof reverse

// 同一对卡片优先显示具体关系，双向自动关联只展示一次。
function linkedCards(card: CardView, cards: CardView[]) {
  const rows = []
  const related = new Set(card.delivery_scope?.related_ids)
  for (const other of cards) {
    if (other.board_id !== card.board_id || other.id === card.id) continue
    const before = rows.length
    for (const key of Object.keys(reverse) as Relation[]) {
      if (card.delivery_scope?.[key]?.includes(other.id)) rows.push({ other, label: key })
      if (other.delivery_scope?.[key]?.includes(card.id)) rows.push({ other, label: reverse[key] })
    }
    if (rows.length === before && (related.has(other.id) || other.delivery_scope?.related_ids?.includes(card.id))) {
      rows.push({ other, label: 'links' as const })
    }
  }
  return rows
}

// 单独展示交付范围、未验项及关联进度，保持原有人工验收和调度依赖不变。
export function ScopePanel({ card, cards, renderCardReference }: {
  card: CardView; cards: CardView[]; renderCardReference: CardReferenceRenderer
}) {
  const { t } = useTranslation()
  const scope = card.delivery_scope
  const rows = linkedCards(card, cards)
  if (!card.done && !scope?.kind && !rows.length) return null
  return <section className="space-y-2 rounded-2xl border border-border bg-secondary/30 px-4 py-3 text-ui">
    {scope?.kind && <h3 className="flex items-center gap-2 font-medium">
      {t('scope.title')}
      <span className="rounded-md bg-primary/10 px-2 py-0.5 text-primary">{t(`scope.${scope.kind}`)}</span>
    </h3>}
    {card.done && !scope?.kind && <p className="font-medium">{t('overview.missing')}</p>}
    {card.done && scope?.kind && !scope.unverified?.length && <p>{t('overview.clear')}</p>}
    {!!scope?.unverified?.length && <>
      <h4 className="text-muted-foreground">{t('scope.unverified')}</h4>
      {scope.unverified.map(({ item, owner }, i) => <div key={i} className="flex flex-wrap justify-between gap-x-3 break-words [overflow-wrap:anywhere]">
        <span>{item}</span><span className="text-muted-foreground">{owner}</span>
      </div>)}
    </>}
    {!!rows.length && <details open={rows.length <= 4}>
      <summary className="cursor-pointer font-medium">{t('scope.links')} · {t('scope.delivered')} <span className="tabular-nums">{rows.filter(r => r.other.done).length} / {rows.length}</span></summary>
      {rows.map(({ other, label }) => <div key={label + other.id} className="mt-2 flex flex-wrap items-baseline gap-x-2">
        <span className="text-muted-foreground">{t(`scope.${label}`)}</span>
        {renderCardReference(other.number, '#' + other.number)}
        <span className="min-w-0 flex-1 truncate">{other.title}</span>
        <span className="text-muted-foreground">{t(other.done ? 'scope.delivered' : 'scope.open')}</span>
      </div>)}
    </details>}
  </section>
}
