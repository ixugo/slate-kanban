import { render, waitFor } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { describe, expect, it, vi } from 'vitest'
import { EngineerDispatchFields } from './EngineerDispatchFields'
import type { DispatchHost, DispatchProfile } from '@/features/agents/useDispatchSettings'

const codexHost: DispatchHost = {
  id: 'codex',
  name: 'Codex',
  available: true,
  efforts: ['none', 'low', 'medium', 'high'],
}

function renderFields(profile: DispatchProfile, onChange: (next: DispatchProfile) => void, models: { id: string; efforts?: string[] }[]) {
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue({ ok: true, json: async () => models }))
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={client}>
      <EngineerDispatchFields bridge="http://test/.slate-desktop/x" hosts={[codexHost]} profile={profile} onChange={onChange} />
    </QueryClientProvider>,
  )
}

describe('EngineerDispatchFields', () => {
  it('模型目录加载后会把不在档位内的 effort 自动清空', async () => {
    const onChange = vi.fn()
    const profile = { host: 'codex', model: 'gpt-5.6-luna', effort: 'none' }
    renderFields(profile, onChange, [{ id: 'gpt-5.6-luna', efforts: ['low', 'medium', 'high'] }])
    await waitFor(() => {
      expect(onChange).toHaveBeenCalledWith({ host: 'codex', model: 'gpt-5.6-luna', effort: '' })
    })
  })
})