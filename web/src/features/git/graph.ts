export interface Commit {
  id: string
  parents: string[]
  refs: string
  timestamp: number
  author: string
  subject: string
}

// Git's topological order guarantees that parents come after their children.
// Keep a lane until its pending parent arrives, even across unrelated commits.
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
  const rows = commits.map(({ id, parents }) => {
    const incoming = pending.includes(id)
    const lane = reserve(id)
    pending[lane] = null
    const through = pending.flatMap((value, index) => value ? [index] : [])
    const outgoing = parents.map((parent, index) => {
      if (index === 0 && !pending.includes(parent)) pending[lane] = parent
      return reserve(parent)
    })
    return { incoming, lane, through, outgoing }
  })
  return { rows, width: Math.max(110, 18 * pending.length + 18) }
}
