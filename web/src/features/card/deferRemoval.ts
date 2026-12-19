import { useSyncExternalStore } from 'react'
import { toast } from '@/lib/toast'

let pending = new Set<number>()
const listeners = new Set<() => void>()
function subscribe(fn: () => void) {
  listeners.add(fn)
  return () => { listeners.delete(fn) }
}
export const usePendingRemoval = () => useSyncExternalStore(subscribe, () => pending)

function mark(id: number, hidden: boolean) {
  pending = new Set(pending)
  if (hidden) pending.add(id)
  else pending.delete(id)
  listeners.forEach(fn => fn())
}

// Keep removals independent across drawer unmounts and live board refreshes.
export function deferRemoval(id: number, title: string, label: string, commit: () => Promise<void>) {
  if (pending.has(id)) return
  mark(id, true)
  const duration = 2000
  const key = toast.success(title, { duration, action: { label, run() {
    clearTimeout(timer)
    toast.dismiss(key)
    mark(id, false)
  } } })
  const timer = setTimeout(() => {
    toast.dismiss(key)
    void commit().finally(() => mark(id, false))
  }, duration)
}
