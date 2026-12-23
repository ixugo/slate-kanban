import { CARD_DESC_MAX } from '@/lib/limits'

export type Risk = 'low' | 'medium' | 'high'
export interface TaskDraft {
  id: string
  title: string
  description: string
  acceptance: string
  risk: Risk
  selected: boolean
  createdId?: number
}
export const newDraft = (): TaskDraft => ({
  id: crypto.randomUUID(), title: '', description: '', acceptance: '', risk: 'medium', selected: true,
})

// Opaque source reference only; never include the original chat transcript or local filesystem path.
export function draftDescription(draft: TaskDraft, source: {id:string;host:string} | null) {
  const acceptance = draft.acceptance.split('\n').map(line=>line.trim()).filter(Boolean).map(line=>`- [ ] ${line.replace(/^-\s*(?:\[[ xX]\]\s*)?/, '')}`).join('\n')
  const meta = `\n\nSlate risk: ${draft.risk}` + (source ? `\nSlate chat: ${source.host}/${source.id}` : '')
  const checks = acceptance ? `\n\n## Acceptance criteria\n${acceptance}` : ''
  return draft.description.replace(/^Slate (?:chat|risk):.*$/gm, "").trim().slice(0,Math.max(0,CARD_DESC_MAX - meta.length - checks.length)) + checks + meta
}
export function chatSource(description: string) {
  const match = description.match(/^Slate chat: (codex|claude|pi|on-my-pi)\/([a-f0-9]{32})$/m)
  return match ? {host:match[1],id:match[2]} : null
}
