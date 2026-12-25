import { useTranslation } from '@/i18n/react'
import { formatTokenCount } from '@/lib/format'
import type { TFunction } from '@/i18n/types'
import { cacheRate, compositionFields, metricFields, partial, tokenFields, tokenTotal, totalPartial, type UsageField, type UsageSummary, type UsageTotals } from './usageApi'

const labels = {
  input_tokens: 'usage.input', uncached_input_tokens: 'usage.uncachedInput', output_tokens: 'usage.output', cache_read_tokens: 'usage.cacheRead',
  cache_write_tokens: 'usage.cacheWrite', reasoning_tokens: 'usage.reasoning', tool_calls: 'usage.tools',
  mcp_calls: 'usage.mcp', command_calls: 'usage.commands', other_tool_calls: 'usage.otherTools',
  tool_input_bytes: 'usage.toolInputBytes', tool_output_bytes: 'usage.toolOutputBytes',
  ordinary_input_tokens: 'usage.ordinaryInput', model_requests: 'usage.modelRequests', average_input_tokens: 'usage.averageInput',
} as const
const phases = {
  development: 'card.terminal.development', review: 'card.terminal.review',
  keywords: 'card.terminal.keywords', context: 'card.terminal.context', plan: 'card.terminal.plan',
  verification: 'verification.title',
} as const
function phaseText(phase: string, t: TFunction) {
  return Object.hasOwn(phases, phase) ? t(phases[phase as keyof typeof phases]) : t('usage.auxiliary')
}

export function UsageNumber({ value, incomplete = false, percent = false, token = false }: { value: number | null | undefined; incomplete?: boolean; percent?: boolean; token?: boolean }) {
  const { t, i18n } = useTranslation()
  if (value == null) return <span className="text-muted-foreground" title={t('usage.unknown')}>{t('usage.unknown')}</span>
  const text = token ? formatTokenCount(value, i18n.language) : new Intl.NumberFormat(i18n.language, percent ? { style: 'percent', maximumFractionDigits: 1 } : { maximumFractionDigits: 2 }).format(value)
  const exact = token ? new Intl.NumberFormat(i18n.language).format(value) : undefined
  const title = [exact, incomplete ? t('usage.partialHint') : undefined].filter(Boolean).join(' · ') || undefined
  return <span className="tabular-nums whitespace-nowrap" title={title}>{text}{incomplete && <span className="ms-1 text-[0.7rem] text-muted-foreground">{t('usage.partial')}</span>}</span>
}
function FieldValue({ usage, field }: { usage: UsageTotals; field: UsageField }) {
  return <UsageNumber value={usage[field]} token={field === 'ordinary_input_tokens' || field === 'average_input_tokens' || tokenFields.some(tokenField => tokenField === field)} incomplete={partial(usage, field)} />
}

export function UsageMetrics({ usage, compact = false }: { usage: UsageTotals; compact?: boolean }) {
  const { t } = useTranslation()
  const rate = cacheRate(usage)
  return <div className="space-y-3">
    <dl className={`grid grid-cols-2 gap-2 ${compact ? '' : 'sm:grid-cols-4'}`}>
      <div className="rounded-xl border bg-card px-3 py-3"><dt className="text-xs text-muted-foreground">{t('usage.total')}</dt><dd className="mt-1 text-xl font-semibold tracking-tight"><UsageNumber value={tokenTotal(usage)} token incomplete={totalPartial(usage)} /></dd></div>
      <div className="rounded-xl border bg-card px-3 py-3"><dt className="text-xs text-muted-foreground">{t('usage.modelRequests')}</dt><dd className="mt-1 text-xl font-semibold tracking-tight"><FieldValue usage={usage} field="model_requests" /></dd></div>
      <div className="rounded-xl border bg-card px-3 py-3"><dt className="text-xs text-muted-foreground" title={t('usage.averageInputHint')}>{t('usage.averageInput')}</dt><dd className="mt-1 text-xl font-semibold tracking-tight"><FieldValue usage={usage} field="average_input_tokens" /></dd></div>
      <div className="min-w-0 rounded-xl border bg-card px-3 py-3"><dt className="text-xs text-muted-foreground" title={t('usage.cacheRateHint')}>{t('usage.cacheRate')}</dt><dd className="mt-1 text-xl font-semibold tracking-tight"><UsageNumber value={rate} percent incomplete={rate != null && (usage.cache_eligible_runs ?? 0) < usage.runs} /></dd></div>
    </dl>
    <dl className={`grid grid-cols-2 gap-x-4 gap-y-2 rounded-xl border px-3 py-3 text-ui ${compact ? '' : 'sm:grid-cols-4'}`}>
      {compositionFields.map(field => <div key={field} className="min-w-0"><dt className="text-xs text-muted-foreground">{t(labels[field])}</dt><dd className="mt-0.5 font-medium"><FieldValue usage={usage} field={field} /></dd></div>)}
    </dl>
    <p className="text-xs text-muted-foreground">{t('usage.coverage', { known: usage.known_runs, runs: usage.runs })}</p>
    {!!usage.reconciliation_conflict_runs && <p className="text-xs text-muted-foreground">{t('usage.reconciliationConflict', { count: usage.reconciliation_conflict_runs })}</p>}
    <p className="text-xs leading-relaxed text-muted-foreground">{t('usage.accountingHint')}</p>
  </div>
}

const tableFields = [...compositionFields, ...metricFields] as const
export function UsageGroups({ groups, boards, showBoard = true }: { groups: UsageSummary['groups']; boards?: ReadonlyMap<number, string>; showBoard?: boolean }) {
  const { t } = useTranslation()
  if (!groups.length) return null
  return <div className="overflow-x-auto" tabIndex={0} role="region" aria-label={t('usage.breakdown')}>
    <table className="w-full min-w-max text-left text-ui">
      <thead className="text-xs text-muted-foreground"><tr>
        <th scope="col" className="p-2 font-medium">{t('usage.stageModel')}</th>
        <th scope="col" className="p-2 font-medium">{t('usage.total')}</th>
        {tableFields.map(field => <th scope="col" key={field} className="p-2 font-medium">{t(labels[field])}</th>)}
      </tr></thead>
      <tbody>{groups.map(group => <tr key={`${group.board_id}/${group.phase}/${group.host}/${group.model}/${group.actual_model ?? ''}`} className="border-t border-border/70">
        <th scope="row" className="max-w-64 p-2 text-start font-medium">
          <div>{phaseText(group.phase, t)} · {group.host || t('usage.unknown')}</div>
          <div className="break-words text-xs font-normal text-muted-foreground">{group.actual_model || t('usage.unknown')}{showBoard && ` · ${boards?.get(group.board_id) ?? `#${group.board_id}`}`}</div>
          <div className="text-xs font-normal text-muted-foreground">{t('usage.coverage', { known: group.usage.known_runs, runs: group.usage.runs })}</div>
        </th>
        <td className="p-2 font-medium"><UsageNumber value={tokenTotal(group.usage)} token incomplete={totalPartial(group.usage)} /></td>
        {tableFields.map(field => <td key={field} className="p-2"><FieldValue usage={group.usage} field={field} /></td>)}
      </tr>)}</tbody>
    </table>
  </div>
}

export function UsageDays({ days }: { days: UsageSummary['days'] }) {
  const { t } = useTranslation()
  if (!days.length) return null
  const max = Math.max(1, ...days.map(({ usage }) => tokenTotal(usage) ?? 0))
  return <div className="overflow-x-auto" tabIndex={0} role="region" aria-label={t('usage.daily')}>
    <table className="w-full min-w-max text-left text-ui">
      <thead className="text-xs text-muted-foreground"><tr>
        <th scope="col" className="p-2 font-medium">{t('usage.date')}</th>
        <th scope="col" className="p-2 font-medium">{t('usage.total')}</th>
        {tableFields.map(field => <th key={field} scope="col" className="p-2 font-medium">{t(labels[field])}</th>)}
      </tr></thead>
      <tbody>{days.map(({ day, usage }) => <tr className="border-t border-border/70" key={day}>
        <th scope="row" className="p-2 font-medium tabular-nums">{day}</th>
        <td className="min-w-32 p-2"><UsageNumber value={tokenTotal(usage)} token incomplete={totalPartial(usage)} />
          {tokenTotal(usage) != null && <div aria-hidden className="mt-1 h-1 rounded-full bg-secondary"><div className="h-1 rounded-full bg-primary/65" style={{ width: `${(tokenTotal(usage) ?? 0) / max * 100}%` }} /></div>}
        </td>
        {tableFields.map(field => <td key={field} className="p-2"><FieldValue usage={usage} field={field} /></td>)}
      </tr>)}</tbody>
    </table>
  </div>
}
