import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it } from 'vitest'
import { renderApp } from '@/test/renderApp'
import { installFakeApi } from '@/test/fakeApi'
import { makeBoard } from '@/test/factories'
import { en } from '@/i18n/locales/en'
import { CardUsage } from './CardUsage'
import UsagePage from './UsagePage'
import { UsageMetrics, UsageNumber } from './UsageViews'
import { cacheRate, partial, tokenTotal, totalPartial, type UsageSummary, type UsageTotals } from './usageApi'

const totals: UsageTotals = {
  runs: 3, known_runs: 1,
  input_tokens: 1000, uncached_input_tokens: 500, output_tokens: 100, reasoning_tokens: 40, cache_read_tokens: 500, cache_write_tokens: null, ordinary_input_tokens: null, model_requests: 95, average_input_tokens: 102500, average_eligible_runs: 1,
  tool_calls: 0, mcp_calls: 0, command_calls: 0, other_tool_calls: 0, tool_input_bytes: 0, tool_output_bytes: 0,
  reported: { input_tokens: 1, output_tokens: 1, cache_read_tokens: 1, reasoning_tokens: 1, tool_calls: 3, model_requests: 1, average_input_tokens: 1 },
  cache_eligible_runs: 1, cache_eligible_input_tokens: 1000, cache_eligible_read_tokens: 500,
  sources: { 'claude.result_top_level': 1, 'pi.message_end_observed': 1, unknown: 1 },
}
const summary: UsageSummary = {
  from: '2026-11-24', to: '2026-12-23', timezone: 'Asia/Shanghai', total: totals,
  days: [{ day: '2026-12-23', usage: totals }],
  groups: [{ board_id: 8, host: 'claude', model: 'sonnet', actual_model: 'deepseek-v4.1-flash', phase: 'development', usage: totals }],
}

describe('usage accounting', () => {
  it('uses integer K through one million, then two-decimal M, and preserves the exact value', () => {
    renderApp(<>
      {[0, 1, 9, 10, 250, 999, 1000, 1234, 999999, 1000000, 1000001, 1005000, 1234567, 1250000, 96660000].map(value => <UsageNumber key={value} value={value} token />)}
      <UsageNumber value={1234} />
      <UsageNumber value={1234567} />
      <UsageNumber value={null} token />
      <UsageNumber value={0.5} percent />
    </>)
    for (const label of ['0K', '1K', '999K', '1,000K', '1.00M', '1.01M', '1.23M', '1.25M', '96.66M', '1,234', '1,234,567', '50%']) {
      expect(screen.getAllByText(label, { exact: true }).length).toBeGreaterThan(0)
    }
    expect(screen.getByTitle('1,234')).toHaveTextContent('1K')
    expect(screen.getByText('1.23M')).toHaveAttribute('title', '1,234,567')
    expect(screen.getByText('96.66M')).toHaveAttribute('title', '96,660,000')
    expect(screen.getByText('1.00M')).toHaveAttribute('title', '1,000,001')
    expect(screen.getByText('1.01M')).toHaveAttribute('title', '1,005,000')
    expect(screen.getByText('1,000K')).toHaveAttribute('title', '1,000,000')
    expect(screen.queryByText(/\d+[.,]\d{1,2}K$/)).not.toBeInTheDocument()
    expect(screen.getByTitle('1')).toHaveTextContent('0K')
    expect(screen.getByTitle('999')).toHaveTextContent('0K')
    expect(screen.getByTitle('1,000')).toHaveTextContent('1K')
    expect(screen.getByText(en.usage.unknown)).toBeInTheDocument()
  })
  it('adds only input and output, and uses same-coverage inputs for cache rate', () => {
    expect(tokenTotal(totals)).toBe(1100)
    expect(totalPartial(totals)).toBe(true)
    expect(cacheRate(totals)).toBe(.5)
    expect(partial(totals, 'tool_calls')).toBe(false) // observed zero is real zero
    expect(cacheRate({ ...totals, cache_eligible_input_tokens: null })).toBeNull()
    expect(cacheRate({ ...totals, cache_eligible_read_tokens: 0 })).toBe(0)
    expect(tokenTotal({ ...totals, input_tokens: null, output_tokens: null })).toBeNull()
  })
  it('shows a compact reconciliation warning without exposing source reports', () => {
    renderApp(<UsageMetrics usage={{ ...totals, native_partial_runs: 1, reconciliation_conflict_runs: 1 }} />)
    expect(screen.getByText('Usage reports disagree for 1 runs; no duplicate counts were added.')).toBeInTheDocument()
    expect(screen.queryByText('claude.native_terminal_partial')).not.toBeInTheDocument()
  })
  it('shows only final reported tokens, missing values, dates and filter-specific results', async () => {
    const api = installFakeApi({
      'GET /api/v1/boards': [makeBoard({ id: 8, name: 'Slate' })],
      'GET /api/v1/usage': summary,
    })
    renderApp(<UsagePage />)
    expect(await screen.findByRole('heading', { name: en.usage.title })).toBeInTheDocument()
    expect(await screen.findByText('50%')).toBeInTheDocument()
    expect(screen.getAllByText('1K', { exact: false }).length).toBeGreaterThan(0)
    expect(screen.getAllByText(en.usage.unknown).length).toBeGreaterThan(0)
    expect(screen.getAllByText(en.usage.partial).length).toBeGreaterThan(0)
    for (const label of [en.usage.ordinaryInput,en.usage.modelRequests,en.usage.averageInput,en.usage.cacheRead,en.usage.cacheWrite,en.usage.output]) {
      expect(screen.getAllByText(label,{exact:true}).length).toBeGreaterThan(0)
    }
    expect(screen.getAllByText('95',{exact:false}).length).toBeGreaterThan(0)
    expect(screen.getAllByText('102K',{exact:false}).length).toBeGreaterThan(0)
    expect(screen.queryByText(en.usage.nonHitInput)).not.toBeInTheDocument()
    expect(screen.queryByText(en.usage.reasoning)).not.toBeInTheDocument()
    expect(screen.queryByText(en.usage.mcp)).not.toBeInTheDocument()
    expect(screen.getByText(/deepseek-v4.1-flash/)).toBeInTheDocument()
    expect(screen.queryByText(/sonnet/)).not.toBeInTheDocument()
    expect(screen.getByText('2026-12-23', {selector:'th'})).toBeInTheDocument()
    expect(screen.queryByText('claude.result_top_level')).not.toBeInTheDocument()
    expect(screen.queryByText('pi.message_end_observed')).not.toBeInTheDocument()
    expect(screen.queryByText(en.usage.sourceHint)).not.toBeInTheDocument()
    expect(screen.getAllByText('Final Token report coverage: 1 / 3 runs', { exact: false }).length).toBeGreaterThan(0)
    expect(screen.getByText('Asia/Shanghai', {exact:false})).toBeInTheDocument()
    expect(screen.getByText(en.usage.dailyHint,{exact:false})).toBeInTheDocument()
    await userEvent.selectOptions(screen.getByLabelText(en.nav.boards), '8')
    await waitFor(() => expect(api.calls.some(call => call.path === '/api/v1/usage' && call.query.get('board_id') === '8')).toBe(true))
    fireEvent.change(screen.getByLabelText(en.usage.from), { target: { value: '2026-12-01' } })
    fireEvent.change(screen.getByLabelText(en.usage.to), { target: { value: '2026-12-15' } })
    await userEvent.click(screen.getByRole('button', { name: en.usage.apply }))
    await waitFor(() => expect(api.calls.some(call => call.query.get('from') === '2026-12-01' && call.query.get('to') === '2026-12-15' && call.query.get('board_id') === '8')).toBe(true))
    await userEvent.click(screen.getByRole('button', { name: en.usage.allTime }))
    await waitFor(() => expect(api.calls.some(call => call.query.get('all') === '1' && !call.query.has('from'))).toBe(true))
    expect(screen.getByRole('button', { name: en.usage.allTime })).toHaveAttribute('aria-pressed', 'true')
    api.expectNoUnmatched()
  })
  it('queries only the opened card and does not substitute zero for unknown usage', async () => {
    const empty = { ...summary, from: '', total: { ...totals, runs: 0, known_runs: 0, input_tokens: null, output_tokens: null }, days: [], groups: [] }
    const api = installFakeApi({ 'GET /api/v1/usage': empty })
    renderApp(<CardUsage boardId={8} cardId={12} />)
    expect(api.count('GET /api/v1/usage')).toBe(0)
    await userEvent.click(screen.getByText(en.usage.title))
    expect(await screen.findByText(en.usage.empty)).toBeInTheDocument()
    expect(api.calls[0]?.query.get('board_id')).toBe('8')
    expect(api.calls[0]?.query.get('card_id')).toBe('12')
    expect(api.calls[0]?.query.has('from')).toBe(false)
    expect(within(screen.getByRole('link', { name: en.usage.viewAll }).parentElement!).getByRole('link')).toHaveAttribute('href', '/usage?board=8')
    api.expectNoUnmatched()
  })
})
