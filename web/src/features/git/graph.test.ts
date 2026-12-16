import { expect, it } from 'vitest'
import { edgePath, layoutGraph } from './graph'

it('keeps first-parent history on the trunk when a side branch reaches the base first', () => {
  const { rows } = layoutGraph([
    { id: 'merge', parents: ['main', 'topic'] },
    { id: 'topic', parents: ['base'] },
    { id: 'main', parents: ['base'] },
    { id: 'base', parents: [] },
  ])
  expect(rows.map(r=>r.lane)).toEqual([0, 1, 0, 0])
  expect(rows[0].below).toContainEqual({ from: 0, to: 1, color: 1 })
  expect(rows[1].below).toContainEqual({ from: 1, to: 1, color: 1 })
  expect(rows[3].above).toContainEqual({ from: 1, to: 0, color: 1 })
  expect(rows[3].below).toEqual([])
})

it('interleaves dated tips and waits until the last row to curve into their common parent', () => {
  const { rows } = layoutGraph([
    { id: 'dev', parents: ['edges'] },
    { id: 'idle', parents: ['base'] },
    { id: 'edges', parents: ['base'] },
    { id: 'base', parents: [] },
  ])
  expect(rows.map(r=>r.lane)).toEqual([0, 1, 0, 0])
  expect(rows[1].below).toContainEqual({ from: 1, to: 1, color: 1 })
  const join = rows[2].below[1]
  expect(join).toEqual({ from: 1, to: 0, color: 1 })
  expect(rows[3].above).toEqual(rows[2].below)
  expect(edgePath(join, false)).toMatch(/^M25 12C.* 10 36$/)
  expect(edgePath(join, true)).toMatch(/^M25 -12C.* 10 12$/)
})
