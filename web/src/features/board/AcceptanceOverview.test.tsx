import { expect, it, vi } from 'vitest'
import { screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { renderApp } from '@/test/renderApp'
import { makeCard } from '@/test/factories'
import { en } from '@/i18n/locales/en'
import { summarize } from './acceptanceStats'
import AcceptanceOverview from './AcceptanceOverview'

// 空板不展示无意义的比率。
it('shows an empty project without claiming any acceptance', () => {
  renderApp(<AcceptanceOverview cards={[]} open onOpenChange={vi.fn()} />)
  expect(screen.getByText(en.overview.empty)).toBeVisible()
  expect(screen.queryByText('0 / 0')).toBeNull()
})

// 人工验收和范围独立统计，未交付的关联任务不进入验收分母。
it('tracks unknown scope, unverified ownership and pending follow-ups', async () => {
  const cards = [
    makeCard({ id: 1, done: true, delivery_approved: true }),
    makeCard({ id: 2, done: true, pending_acceptance: true, title: 'Origin',
      delivery_scope: { kind: 'integration', unverified: [{ item: 'Offline', owner: 'QA' }] } }),
    makeCard({ id: 3, done: false, delivery_approved: true, delivery_scope: { follow_up_of: [2] } }),
    makeCard({ id: 4, done: true, delivery_scope: { kind: 'prototype', verifies: [2] } }),
  ]
  expect(summarize(cards)).toMatchObject({
    delivered: 3, approved: 1, pending: 1, checks: 1, linked: 2, linkedDone: 1,
    kinds: { unknown: 1, integration: 1, prototype: 1 },
  })
  const close = vi.fn()
  renderApp(<AcceptanceOverview cards={cards} open onOpenChange={close} />)
  const link = screen.getByRole('link', { name: /Origin/ })
  expect(link).toHaveAttribute('href', '/?card=2')
  expect(screen.getByText(/Offline/)).toHaveTextContent('QA')
  await userEvent.setup().click(link)
  expect(close).toHaveBeenCalledWith(false)
})

// 缺报的旧卡不能解释为已经检查且没有遗留项。
it('separates incomplete reporting from explicitly clear deliveries', () => {
  for (const known of [false, true]) {
    const cards = [makeCard({ id: 1, done: true })]
    if (known) cards.push(makeCard({ id: 2, done: true, delivery_scope: { kind: 'full' } }))
    const view = renderApp(<AcceptanceOverview cards={cards} open onOpenChange={vi.fn()} />)
    expect(screen.queryByText(en.overview.clear)).toBeNull()
    expect(screen.queryByText(en.overview.checks + ' · 0')).toBeNull()
    expect(screen.getByText(known ? en.overview.partial : en.overview.missing)).toBeVisible()
    view.unmount()
  }
  renderApp(<AcceptanceOverview cards={[makeCard({ id: 2, done: true, delivery_scope: { kind: 'full' } })]} open onOpenChange={vi.fn()} />)
  expect(screen.getByText(en.overview.clear)).toBeVisible()
})

it('excludes archived reviews without changing the delivery record', () => {
  const pending = makeCard({ id: 8, done: true, pending_acceptance: true })
  const archived = { ...pending, archived_at: '2026-12-15T00:00:00Z' }
  expect(summarize([archived])).toMatchObject({ pending: 0, delivered: 1 })
  expect(summarize([{ ...archived, archived_at: undefined }]).pending).toBe(1)
})
