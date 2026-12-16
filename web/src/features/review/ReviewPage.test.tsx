import { expect, it } from 'vitest'
import { makeCard, makeColumn, makeSnapshot } from '@/test/factories'
import { screen } from '@testing-library/react'
import { renderApp } from '@/test/renderApp'
import { installFakeApi } from '@/test/fakeApi'
import ReviewPage, { needsReview } from './ReviewPage'

it('人工待审核只收已交付待验收、显式人工任务及人工关卡', () => {
  const board = makeSnapshot({columns:[
    makeColumn({id:1,name:'Review',workflow_stage:'review',next_column_id:2}),
    makeColumn({id:2,name:'Delivered',is_done:true}),
    makeColumn({id:3,human_gate:true}),
  ]})
  const card=makeCard({id:1,column_id:1,column:'Review'})
  expect(needsReview(card,board)).toBe(false)
  expect(needsReview({...card,human_only:true},board)).toBe(true)
  expect(needsReview({...card,column_id:3},board)).toBe(true)
  const delivered={...card,column_id:2,done:true}
  expect(needsReview({...delivered,pending_acceptance:true},board)).toBe(true)
  expect(needsReview(delivered,board)).toBe(true)
  expect(needsReview({...delivered,delivery_approved:true},board)).toBe(false)
  expect(needsReview({...delivered,archived_at:'2026-12-15T00:00:00Z'},board)).toBe(false)
})

it('orders pending reviews by numeric card number across projects', async () => {
  const cards = [10, 2, 1].map((number, i) => makeCard({
    id: i + 1, number, done: true, board_id: number === 1 ? 2 : 1, title: 'Pending ' + number,
  }))
  const boards = [1, 2].map(id => makeSnapshot({ id, cards: cards.filter(c => c.board_id === id) }))
  installFakeApi({
    'GET /api/v1/boards': boards,
    'GET /api/v1/boards/1/snapshot': boards[0],
    'GET /api/v1/boards/2/snapshot': boards[1],
  })
  renderApp(<ReviewPage />)
  await screen.findByText('Pending 1')
  expect(screen.getAllByText(/^Pending [0-9]+$/).map(el => el.textContent)).toEqual(['Pending 1', 'Pending 2', 'Pending 10'])
})
