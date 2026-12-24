// 任务时间信息：只读，有值才显示一行。

import { useTranslation } from '@/i18n/react'
import type { CardDetail } from '@/lib/api/types'
import { formatCalendarDateTime, formatDateTime } from '@/lib/format'

interface CardTimeMetaProps {
  card: CardDetail
  lang: string
}

function formatLeaseDuration(seconds: number, lang: string) {
  const hours = Math.floor(seconds / 3600)
  const minutes = Math.floor((seconds % 3600) / 60)
  const rest = seconds % 60
  const unit = (n: number, u: 'hour' | 'minute' | 'second') =>
    new Intl.NumberFormat(lang, { style: 'unit', unit: u, unitDisplay: 'short' }).format(n)
  return [hours ? unit(hours, 'hour') : '', minutes ? unit(minutes, 'minute') : '', rest || (!hours && !minutes) ? unit(rest, 'second') : ''].filter(Boolean).join(' ')
}

/** 创建、开始、完成时间及工程师租约累计用时 */
export function CardTimeMeta({ card, lang }: CardTimeMetaProps) {
  const { t } = useTranslation()
  const now = Date.now()
  const rows: { label: string; value: string; iso: string }[] = []
  const push = (label: string, iso: string | null) => {
    if (!iso) return
    const value = formatCalendarDateTime(iso, lang, now)
    if (value) rows.push({ label, value, iso })
  }
  push(t('card.field.created'), card.created_at)
  push(t('card.field.started'), card.started_at)
  push(t('card.field.finished'), card.finished_at)
  const usage = card.engineer_lease_usage
  if (rows.length === 0 && !usage?.engineers.length && !usage?.partial) return null
  return (
    <div className="space-y-1 px-1 text-xs text-muted-foreground">
      {rows.map((row) => (
        <div key={row.label} className="flex justify-between gap-2">
          <span>{row.label}</span>
          <time dateTime={row.iso} title={formatDateTime(row.iso, lang)} className="font-mono">{row.value}</time>
        </div>
      ))}
      {usage && (usage.engineers.length > 0 || usage.partial) && (
        <div className="space-y-1 border-t border-border/50 pt-2 mt-2">
          <div>{t('card.field.leaseUsage')}</div>
          {usage.engineers.map((engineer) => (
            <div key={engineer.engineer_id} className="flex justify-between gap-2">
              <span className="min-w-0 truncate" title={engineer.name}>{engineer.name || '#' + engineer.engineer_id}</span>
              <span className="font-mono shrink-0">
                {formatLeaseDuration(engineer.seconds, lang)}
                {engineer.active && <span className="ml-1 font-sans">({t('card.field.leaseActive')})</span>}
              </span>
            </div>
          ))}
          {usage.partial && <div>{t('card.field.leasePartial')}</div>}
        </div>
      )}
    </div>
  )
}
