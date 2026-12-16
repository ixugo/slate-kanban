import { expect, it } from 'vitest'
import { layoutGraph } from './graph'

it('keeps both sides of a merge connected until their shared ancestor', () => {
  const { rows } = layoutGraph([
    { id: 'merge', parents: ['main', 'topic'] },
    { id: 'topic', parents: ['base'] },
    { id: 'main', parents: ['base'] },
    { id: 'base', parents: [] },
  ])
  expect(rows[0].outgoing).toEqual([0, 1])
  expect(rows[1].through).toEqual([0])
  expect(rows[2].outgoing).toEqual([rows[3].lane])
  expect(rows[3]).toEqual({ lane: 1, through: [], incoming: true, outgoing: [] })
})
