import { useState } from 'react'
import { Link } from 'react-router-dom'
import { useTranslation } from '@/i18n/react'
import { Button } from '@/components/ui/button'
import { UsageGroups, UsageMetrics, UsageNumber } from './UsageViews'
import { tokenTotal, totalPartial, useUsage } from './usageApi'

/** Load the usage ledger only when its disclosure is opened. */
export function CardUsage({ boardId, cardId }: { boardId: number; cardId: number }) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const query = useUsage({ board_id: boardId, card_id: cardId }, open)
  const data = query.data
  return <details className="rounded-2xl border" onToggle={event => setOpen(event.currentTarget.open)}>
    <summary className="cursor-pointer rounded-2xl px-3 py-3 text-ui font-medium focus-visible:ring-2 focus-visible:ring-ring">
      {t('usage.title')}{data && <> · <UsageNumber value={tokenTotal(data.total)} token incomplete={totalPartial(data.total)} /></>}
    </summary>
    {open && <div className="space-y-4 px-3 pb-3">
      {query.isPending && <p role="status" className="text-ui text-muted-foreground">{t('common.loading')}</p>}
      {query.isError && <div role="alert" className="flex items-center gap-2 text-ui text-destructive">{t('usage.error')} <Button variant="outline" size="sm" onClick={() => void query.refetch()}>{t('usage.refresh')}</Button></div>}
      {data && <>
        {!data.total.runs ? <p className="text-ui text-muted-foreground">{t('usage.empty')}</p> : <>
          <UsageMetrics usage={data.total} compact />
          <h3 className="text-ui font-medium">{t('usage.breakdown')}</h3>
          <UsageGroups groups={data.groups} showBoard={false} />
        </>}
      </>}
      <Button variant="outline" size="sm" asChild><Link to={`/usage?board=${boardId}`}>{t('usage.viewAll')}</Link></Button>
    </div>}
  </details>
}
