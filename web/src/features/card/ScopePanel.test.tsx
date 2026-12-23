import { screen } from '@testing-library/react'
import { expect, it } from 'vitest'
import { renderApp } from '@/test/renderApp'
import { makeCard } from '@/test/factories'
import { ScopePanel } from './ScopePanel'

// 原卡无需修改，已交付和进行中的后续任务都能从看板快照反查。
it('shows open checks and both directions of linked tasks', () => {
  const card = makeCard({ id: 1, delivery_scope: { kind: 'limited', verifies: [2], unverified: [{ item: '恢复流程', owner: '研发组' }] } })
  const cards = [card, makeCard({ id: 2 }), makeCard({ id: 3, done:true, delivery_scope: { follow_up_of: [1] } }), makeCard({ id:4, delivery_scope: { regression_of: [1] } })]
  renderApp(<ScopePanel card={card} cards={cards} renderCardReference={(_, label) => label} />)
  expect(screen.getByText('恢复流程')).toBeInTheDocument()
  expect(screen.getByText('研发组')).toBeInTheDocument()
  for (const id of [2,3,4]) expect(screen.getByText('#'+id)).toBeInTheDocument()
  expect(screen.getByText('1 / 3')).toBeInTheDocument()
})

it('双向关联去重，保留明确的验证关系', () => {
  const card = makeCard({ id: 1, delivery_scope: { verifies: [2], related_ids: [3] } })
  const cards = [card, ...[2, 3].map(id => makeCard({ id, delivery_scope: { related_ids: [1] } }))]
  renderApp(<ScopePanel card={card} cards={cards} renderCardReference={(_, label) => label} />)
  for (const id of [2, 3]) expect(screen.getAllByText('#'+id)).toHaveLength(1)
})
