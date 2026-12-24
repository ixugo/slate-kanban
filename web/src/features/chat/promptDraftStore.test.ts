import { expect, it } from 'vitest'
import { createPromptDraftStore, promptDraftKey } from './promptDraftStore'

it('rehydrates exact text for each project and a single global key after a fresh store', () => {
  const original = createPromptDraftStore()
  const global = promptDraftKey()
  const first = promptDraftKey(1)
  const second = promptDraftKey(2)
  original.write(global, 'chat\n  draft ')
  original.write(first, 'project A')
  original.write(second, 'project B')
  const reopened = createPromptDraftStore()
  expect(reopened.read(global)).toBe('chat\n  draft ')
  expect(reopened.read(first)).toBe('project A')
  expect(reopened.read(second)).toBe('project B')
  reopened.write(first, '')
  expect(localStorage.getItem(first)).toBeNull()
  expect(reopened.read(second)).toBe('project B')
  expect(reopened.read(global)).toBe('chat\n  draft ')
})

it('keeps in-flight text on disk until success, without erasing the next draft', () => {
  const store = createPromptDraftStore()
  const key = promptDraftKey(1)
  store.write(key, 'send')
  store.begin(key, 'turn', 'send')
  expect(store.read(key)).toBe('')
  // Simulates a completely new WebView / app process mid-turn.
  expect(createPromptDraftStore().read(key)).toBe('send')
  store.write(key, 'next')
  expect(createPromptDraftStore().read(key)).toBe('send\nnext')
  store.finish(key, ['turn'], true)
  expect(createPromptDraftStore().read(key)).toBe('next')
})

it('restores failed turn and steering in order and preserves later input', () => {
  const store = createPromptDraftStore()
  const key = promptDraftKey()
  store.write(key, 'turn')
  store.begin(key, 'turn', 'turn')
  store.write(key, 'steer')
  store.begin(key, 'steer', 'steer')
  store.write(key, 'new')
  store.finish(key, ['turn','steer'], false)
  expect(store.read(key)).toBe('turn\nsteer\nnew')
  expect(createPromptDraftStore().read(key)).toBe('turn\nsteer\nnew')
  // A late duplicate completion must not discard the restored draft.
  store.finish(key, ['turn'], true)
  expect(store.read(key)).toBe('turn\nsteer\nnew')
})

it('retains the current input in memory if storage is unavailable', () => {
  const store = createPromptDraftStore(() => { throw new Error('unavailable') })
  const key = promptDraftKey()
  store.write(key, 'unsent')
  expect(store.read(key)).toBe('unsent')
  store.begin(key, 'send', 'unsent')
  expect(store.read(key)).toBe('')
  store.finish(key, ['send'], false)
  expect(store.read(key)).toBe('unsent')
})
