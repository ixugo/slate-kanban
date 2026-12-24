import { useTranslation } from '@/i18n/react'
import type { TFunction } from '@/i18n/types'
import { cacheRate, nonHitInput, partial, tokenFields, tokenTotal, totalPartial, type UsageField, type UsageSummary, type UsageTotals } from './usageApi'

const labels = {
  input_tokens: 'usage.input', uncached_input_tokens: 'usage.uncachedInput', output_tokens: 'usage.output', cache_read_tokens: 'usage.cacheRead',
  cache_write_tokens: 'usage.cacheWrite', reasoning_tokens: 'usage.reasoning', tool_calls: 'usage.tools',
  mcp_calls: 'usage.mcp', command_calls: 'usage.commands', other_tool_calls: 'usage.otherTools',
  tool_input_bytes: 'usage.toolInputBytes', tool_output_bytes: 'usage.toolOutputBytes',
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
  const unit = token ? 'K' : ''
  const divisor = token ? 1_000 : 1
  const formatter = new Intl.NumberFormat(i18n.language, percent ? { style: 'percent', maximumFractionDigits: 1 } : { maximumFractionDigits: token ? 0 : 2 })
  const text = token && value > 0 && value < 1_000 ? '<' + formatter.format(1) + unit : formatter.format(value / divisor) + unit
  const exact = token ? new Intl.NumberFormat(i18n.language).format(value) : undefined
  const title = [exact, incomplete ? t('usage.partialHint') : undefined].filter(Boolean).join(' · ') || undefined
  return <span className="tabular-nums whitespace-nowrap" title={title}>{text}{incomplete && <span className="ms-1 text-[0.7rem] text-muted-foreground">{t('usage.partial')}</span>}</span>
}
function FieldValue({ usage, field }: { usage: UsageTotals; field: UsageField }) {
  return <UsageNumber value={usage[field]} token={tokenFields.some(tokenField => tokenField === field)} incomplete={partial(usage, field)} />
}

export function UsageMetrics({ usage, compact = false }: { usage: UsageTotals; compact?: boolean }) {
  const { t } = useTranslation()
  const rate = cacheRate(usage)
  return <div className="space-y-3">
    <dl className={`grid grid-cols-2 gap-2 ${compact ? '' : 'sm:grid-cols-4'}`}>
      <div className="rounded-xl border bg-card px-3 py-3"><dt className="text-xs text-muted-foreground">{t('usage.total')}</dt><dd className="mt-1 text-xl font-semibold tracking-tight"><UsageNumber value={tokenTotal(usage)} token incomplete={totalPartial(usage)} /></dd></div>
      <div className="rounded-xl border bg-card px-3 py-3"><dt className="text-xs text-muted-foreground">{t('usage.input')}</dt><dd className="mt-1 text-xl font-semibold tracking-tight"><FieldValue usage={usage} field="input_tokens" /></dd></div>
      <div className="rounded-xl border bg-card px-3 py-3"><dt className="text-xs text-muted-foreground">{t('usage.output')}</dt><dd className="mt-1 text-xl font-semibold tracking-tight"><FieldValue usage={usage} field="output_tokens" /></dd></div>
      <div className="min-w-0 rounded-xl border bg-card px-3 py-3"><dt className="text-xs text-muted-foreground" title={t('usage.cacheRateHint')}>{t('usage.cacheRate')}</dt><dd className="mt-1 text-xl font-semibold tracking-tight"><UsageNumber value={rate} percent incomplete={rate != null && (usage.cache_eligible_runs ?? 0) < usage.runs} /></dd></div>
    </dl>
    <p className="text-xs text-muted-foreground">{t('usage.coverage', { known: usage.known_runs, runs: usage.runs })} · {t('usage.cacheRateHint')}</p>
    <dl className={`grid grid-cols-2 gap-x-4 gap-y-2 rounded-xl border px-3 py-3 text-ui ${compact ? '' : 'sm:grid-cols-3'}`}>
      <div className="min-w-0"><dt className="text-xs text-muted-foreground">{t('usage.nonHitInput')}</dt><dd className="mt-0.5 font-medium"><UsageNumber value={nonHitInput(usage)} token incomplete={(usage.cache_eligible_runs ?? 0) < usage.runs} /></dd></div>
      {(['uncached_input_tokens', 'cache_read_tokens', 'cache_write_tokens', 'reasoning_tokens', 'tool_calls', 'mcp_calls', 'command_calls', 'other_tool_calls', 'tool_input_bytes', 'tool_output_bytes'] as const).map(field => <div key={field} className="min-w-0"><dt className="text-xs text-muted-foreground">{t(labels[field])}</dt><dd className="mt-0.5 font-medium"><FieldValue usage={usage} field={field} /></dd></div>)}
    </dl>
    <p className="text-xs leading-relaxed text-muted-foreground">{t('usage.accountingHint')}</p>
    {usage.sources && Object.keys(usage.sources).length > 0 && <details className="rounded-lg border px-3 py-2 text-xs text-muted-foreground">
      <summary className="cursor-pointer font-medium">{t('usage.sources')}</summary>
      <div className="mt-2 space-y-2">
        <dl className="grid grid-cols-[minmax(0,1fr)_auto] gap-x-3 gap-y-1">
          {Object.entries(usage.sources).sort(([a], [b]) => a.localeCompare(b)).flatMap(([source, count]) => [<dt key={`${source}-source`} className="break-all">{source}</dt>, <dd key={`${source}-count`} className="tabular-nums">{count}</dd>])}
        </dl>
        <p>{t('usage.sourceHint')}</p>
      </div>
    </details>}
    {(!usage.sources || !Object.keys(usage.sources).length) && <p className="text-xs text-muted-foreground">{t('usage.sourceHint')}</p>}
  </div>
}

const tableFields = ['input_tokens', 'uncached_input_tokens', 'output_tokens', 'cache_read_tokens', 'cache_write_tokens', 'reasoning_tokens', 'mcp_calls', 'command_calls', 'other_tool_calls'] as const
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
      <tbody>{groups.map(group => <tr key={`${group.board_id}/${group.phase}/${group.host}/${group.model}`} className="border-t border-border/70">
        <th scope="row" className="max-w-64 p-2 text-start font-medium">
          <div>{phaseText(group.phase, t)} · {group.host || t('usage.unknown')}</div>
          <div className="break-words text-xs font-normal text-muted-foreground">{group.model || t('chat.modelDefault')}{showBoard && ` · ${boards?.get(group.board_id) ?? `#${group.board_id}`}`}</div>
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
        {(['input_tokens', 'output_tokens', 'cache_read_tokens', 'cache_write_tokens', 'reasoning_tokens'] as const).map(field => <th key={field} scope="col" className="p-2 font-medium">{t(labels[field])}</th>)}
      </tr></thead>
      <tbody>{days.map(({ day, usage }) => <tr className="border-t border-border/70" key={day}>
        <th scope="row" className="p-2 font-medium tabular-nums">{day}</th>
        <td className="min-w-32 p-2"><UsageNumber value={tokenTotal(usage)} token incomplete={totalPartial(usage)} />
          {tokenTotal(usage) != null && <div aria-hidden className="mt-1 h-1 rounded-full bg-secondary"><div className="h-1 rounded-full bg-primary/65" style={{ width: `${(tokenTotal(usage) ?? 0) / max * 100}%` }} /></div>}
        </td>
        {(['input_tokens', 'output_tokens', 'cache_read_tokens', 'cache_write_tokens', 'reasoning_tokens'] as const).map(field => <td key={field} className="p-2"><FieldValue usage={usage} field={field} /></td>)}
      </tr>)}</tbody>
    </table>
  </div>
}
