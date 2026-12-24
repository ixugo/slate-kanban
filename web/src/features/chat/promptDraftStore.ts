import { useCallback, useSyncExternalStore, type SetStateAction } from 'react'

const prefix = 'slate.chat.prompt.v1.'
export const promptDraftKey = (projectId?: number) => prefix + (projectId === undefined ? 'global' : 'project.' + projectId)

interface InFlight {
  text: string
  pending: Map<string, string>
}

function joined(parts: string[]) {
  return parts.filter(Boolean).join('\n')
}

/** Keep unsent input on disk, including text in flight until its turn succeeds.
 * Separate keys avoid one project's quick entry overwriting another or the
 * single full conversation composer. Nothing here sends or stores attachments.
 */
export function createPromptDraftStore(storage: () => Storage = () => localStorage) {
  const active = new Map<string, InFlight>()
  const fallback = new Map<string, string>()
  const listeners = new Map<string, Set<() => void>>()

  function read(key: string): string {
    const entry = active.get(key)
    if (entry) return entry.text
    if (fallback.has(key)) return fallback.get(key)!
    try { return storage().getItem(key) ?? '' } catch { return '' }
  }
  function persist(key: string, text: string) {
    const entry = active.get(key)
    const saved = entry ? joined([...entry.pending.values(), text]) : text
    try {
      if (saved) storage().setItem(key, saved)
      else storage().removeItem(key)
      fallback.delete(key)
    } catch {
      fallback.set(key, saved)
    }
    listeners.get(key)?.forEach(fn => fn())
  }
  function write(key: string, update: SetStateAction<string>) {
    const text = typeof update === 'function' ? update(read(key)) : update
    const entry = active.get(key)
    if (entry) entry.text = text
    persist(key, text)
  }
  function begin(key: string, id: string, text: string) {
    const entry = active.get(key) ?? { text: read(key), pending: new Map<string, string>() }
    if (entry.pending.has(id)) return
    entry.pending.set(id, text)
    if (entry.text === text) entry.text = ''
    active.set(key, entry)
    persist(key, entry.text)
  }
  function finish(key: string, ids: string[], success: boolean) {
    const entry = active.get(key)
    if (!entry) return
    const removed: string[] = []
    for (const id of ids) {
      const text = entry.pending.get(id)
      if (text !== undefined) {
        removed.push(text)
        entry.pending.delete(id)
      }
    }
    if (!removed.length) return
    if (!success) entry.text = joined([...removed, entry.text])
    if (!entry.pending.size) active.delete(key)
    persist(key, entry.text)
  }
  function subscribe(key: string, listener: () => void) {
    const set = listeners.get(key) ?? new Set()
    listeners.set(key, set)
    set.add(listener)
    return () => {
      set.delete(listener)
      if (!set.size) listeners.delete(key)
    }
  }
  return { read, write, begin, finish, subscribe }
}

const store = createPromptDraftStore()

export function usePromptDraft(projectId?: number) {
  const key = promptDraftKey(projectId)
  const subscribe = useCallback((listener: () => void) => store.subscribe(key, listener), [key])
  const getSnapshot = useCallback(() => store.read(key), [key])
  const prompt = useSyncExternalStore(subscribe, getSnapshot)
  const setPrompt = useCallback((value: SetStateAction<string>) => store.write(key, value), [key])
  return {
    prompt, setPrompt,
    beginPrompt: (id: string, text: string) => store.begin(key, id, text),
    finishPrompt: (ids: string[], success: boolean) => store.finish(key, ids, success),
  }
}
