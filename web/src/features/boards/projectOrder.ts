import { useCallback, useSyncExternalStore, type DragEvent } from 'react'
import type { Board } from '@/lib/api/types'

// Personal navigation preference. Keep the server's creation order for new projects.
const key = 'slate.project-order.v1'
const mime = 'application/x-slate-project'
let volatileOrder: string | undefined

function readOrder() {
  try { return volatileOrder ?? localStorage.getItem(key) ?? '[]' }
  catch { return volatileOrder ?? '[]' }
}

function subscribe(notify: () => void) {
  window.addEventListener(key, notify)
  window.addEventListener('storage', notify)
  return () => {
    window.removeEventListener(key, notify)
    window.removeEventListener('storage', notify)
  }
}

export function useProjectOrder() {
  const saved = useSyncExternalStore(subscribe, readOrder)
  return useCallback((boards: Board[]) => {
    try {
      const ids: unknown = JSON.parse(saved)
      if (!Array.isArray(ids)) return boards
      const rank = new Map(ids.map((id, index) => [id, index]))
      return [...boards].sort((a, b) => (rank.get(a.id) ?? ids.length) - (rank.get(b.id) ?? ids.length))
    } catch { return boards }
  }, [saved])
}

export function moveProject(boards: Board[], source: number, target: number) {
  const ids = boards.map(board => board.id)
  const from = ids.indexOf(source)
  const to = ids.indexOf(target)
  if (from < 0 || to < 0 || from === to) return
  ids.splice(from, 1)
  ids.splice(to, 0, source)
  const next = JSON.stringify(ids)
  try {
    localStorage.setItem(key, next)
    volatileOrder = undefined
  } catch { volatileOrder = next }
  window.dispatchEvent(new Event(key))
}

export function projectDrag(boards: Board[], id: number) {
  return {
    draggable: true,
    onDragStart(e: DragEvent<HTMLAnchorElement>) {
      e.dataTransfer.clearData()
      e.dataTransfer.setData(mime, String(id))
      e.dataTransfer.effectAllowed = 'move'
    },
    onDragOver(e: DragEvent<HTMLAnchorElement>) {
      if (!e.dataTransfer.types.includes(mime)) return
      e.preventDefault()
      e.dataTransfer.dropEffect = 'move'
      e.currentTarget.classList.add('ring-2', 'ring-ring')
    },
    onDragLeave(e: DragEvent<HTMLAnchorElement>) {
      if (!(e.relatedTarget instanceof Node) || !e.currentTarget.contains(e.relatedTarget))
        e.currentTarget.classList.remove('ring-2', 'ring-ring')
    },
    onDrop(e: DragEvent<HTMLAnchorElement>) {
      if (!e.dataTransfer.types.includes(mime)) return
      e.preventDefault()
      e.currentTarget.classList.remove('ring-2', 'ring-ring')
      moveProject(boards, Number(e.dataTransfer.getData(mime)), id)
    },
  }
}
