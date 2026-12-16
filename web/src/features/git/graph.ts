export interface Commit {
  id: string
  parents: string[]
  refs: string
  timestamp: number
  author: string
  subject: string
}

type Edge = { from: number; to: number; color: number }
type Row = { lane: number; above: Edge[]; below: Edge[] }

// --date-order interleaves branches but still visits every child before its parents.
// Multiple lanes may point at the same ancestor. Keep them distinct until the
// last row before that ancestor so a topic never disappears into the trunk early.
export function layoutGraph(commits: Pick<Commit, 'id' | 'parents'>[]) {
  const pending: (string | null)[] = []
  function reserve(id: string) {
    const existing = pending.indexOf(id)
    if (existing !== -1) return existing
    const free = pending.indexOf(null)
    const index = free === -1 ? pending.length : free
    pending[index] = id
    return index
  }
  const rows: Row[] = []
  for (const [i, { id, parents }] of commits.entries()) {
    const lane = reserve(id)
    pending[lane] = parents[0] ?? null
    const forks = new Map<number, number>()
    for (const parent of parents.slice(1)) {
      const existing = pending.includes(parent)
      const target = reserve(parent)
      forks.set(target, existing ? target : lane)
    }
    const next = commits[i + 1]?.id
    const trunk = next ? pending.indexOf(next) : -1
    const below: Edge[] = []
    for (const [column, parent] of pending.entries()) {
      if (!parent) continue
      const to = parent === next ? trunk : column
      if (to !== column) pending[column] = null
      const from = forks.get(column)
      if (from !== lane) below.push({ from: column, to, color: column })
      if (from !== undefined) below.push({ from: lane, to, color: column })
    }
    rows.push({ lane, above: rows[i - 1]?.below ?? [], below })
  }
  return { rows, width: Math.max(96, 15 * pending.length + 9) }
}

export const laneX = (lane: number) => 10 + lane * 15

// Draw the same centre-to-centre cubic in both adjacent cells. Each SVG clips
// its own half, so wrapped branch labels can increase row height without gaps.
export function edgePath(edge: Edge, top: boolean) {
  const a = laneX(edge.from), b = laneX(edge.to)
  const y = top ? -12 : 12
  return a === b ? `M${a} ${y}v24`
    : `M${a} ${y}C${a} ${y + 19.2} ${b} ${y + 4.8} ${b} ${y + 24}`
}
