import { request } from '@/lib/api/client'
import { useQuery } from '@tanstack/react-query'

export const tokenFields = ['input_tokens', 'uncached_input_tokens', 'output_tokens', 'cache_read_tokens', 'cache_write_tokens', 'reasoning_tokens'] as const
export const toolFields = ['tool_calls', 'mcp_calls', 'command_calls', 'other_tool_calls', 'tool_input_bytes', 'tool_output_bytes'] as const
export const compositionFields = ['cache_read_tokens', 'cache_write_tokens', 'ordinary_input_tokens', 'output_tokens'] as const
export const metricFields = ['model_requests', 'average_input_tokens'] as const
export type UsageField = typeof tokenFields[number] | typeof toolFields[number] | typeof compositionFields[number] | typeof metricFields[number]
export type UsageTotals = Record<typeof tokenFields[number] | typeof toolFields[number], number | null> & Partial<Record<typeof compositionFields[number] | typeof metricFields[number], number | null>> & {
  runs: number
  known_runs: number
  native_partial_runs?: number
  reconciliation_conflict_runs?: number
  reported?: Partial<Record<UsageField, number>>
  sources?: Record<string, number>
  cache_eligible_runs?: number
  cache_eligible_input_tokens?: number | null
  cache_eligible_read_tokens?: number | null
  average_eligible_runs?: number
}

export interface UsageSummary {
  from: string
  to: string
  timezone: string
  total: UsageTotals
  days: { day: string; usage: UsageTotals }[]
  groups: { board_id: number; phase: string; host: string; model: string; actual_model?: string; usage: UsageTotals }[]
}
export interface UsageFilter { board_id?: number; card_id?: number; from?: string; to?: string; all?: 1 }

export function useUsage(filter: UsageFilter, enabled = true) {
  return useQuery({
    queryKey: ['usage', filter],
    queryFn: ({ signal }) => request<UsageSummary>('/usage', { query: { ...filter }, signal }),
    enabled,
    refetchInterval: enabled ? 30_000 : false,
  })
}

/** A number by itself is not evidence the provider covered every run. */
export function partial(usage: UsageTotals, field: UsageField) {
  if (usage[field] == null) return false
  const reported = usage.reported?.[field]
  if (reported != null) return reported < usage.runs
  // Older response shapes may lack per-field coverage; don't infer that
  // cache or tool counts cover unreported runs from an input/output total.
  return usage.known_runs < usage.runs
}

/** Cache reads overlap input; reasoning overlaps output. Never add them twice. */
export function tokenTotal(usage: UsageTotals) {
  if (usage.input_tokens == null && usage.output_tokens == null) return null
  return (usage.input_tokens ?? 0) + (usage.output_tokens ?? 0)
}
export function totalPartial(usage: UsageTotals) {
  return usage.input_tokens == null || usage.output_tokens == null || partial(usage, 'input_tokens') || partial(usage, 'output_tokens')
}
export function cacheRate(usage: UsageTotals) {
  const input = usage.cache_eligible_input_tokens
  const read = usage.cache_eligible_read_tokens
  return input != null && read != null && input > 0 && read >= 0 && read <= input ? read / input : null
}
