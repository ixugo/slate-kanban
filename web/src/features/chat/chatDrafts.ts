import { CARD_DESC_MAX, CARD_TITLE_MAX } from '@/lib/limits'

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

/** Agent proposals are untrusted data; never create tasks directly from a reply. */
function draftRows(text:string): Omit<TaskDraft,"id"|"selected">[] {
  const candidate = text.match(/```(?:json)?\s*([\s\S]*?)```/i)?.[1] ?? text
  let value: unknown
  try { value = JSON.parse(candidate) } catch { return [] }
  if (!Array.isArray(value)) return []
  return value.slice(0,20).flatMap((item: unknown) => {
    if (!item || typeof item !== 'object') return []
    const row = item as Record<string,unknown>
    if (typeof row.title !== 'string' || !row.title.trim()) return []
    const risk = row.risk === 'low' || row.risk === 'high' ? row.risk : 'medium'
    return [{
      title: row.title.trim().slice(0,CARD_TITLE_MAX),
      description: typeof row.description === 'string' ? row.description.slice(0, CARD_DESC_MAX) : '',
      acceptance: Array.isArray(row.acceptance) ? row.acceptance.filter((v):v is string=>typeof v==='string').join('\n').slice(0,8000)
        : typeof row.acceptance === 'string' ? row.acceptance.slice(0,8000) : '',
      risk,
    }]
  })
}

export function parseTaskDrafts(text:string):TaskDraft[] {
  return draftRows(text).map(row=>({...row,id:crypto.randomUUID(),selected:true}))
}
export function proposalTitles(text:string) {
  return draftRows(text).map(d=>d.title)
}

export const taskProposalPrompt = (language: string) =>
  `Based on our discussion, propose practical Slate task drafts in language ${language}. Do not modify code, create tasks, or execute changes. Return only a JSON array (up to 20) with title, description, acceptance (array of clear verifiable checks), risk ("low", "medium", or "high"). Separate independent work; include scope and non-goals. The human will review the drafts before creation.`

// Opaque source reference only; never include the original chat transcript or local filesystem path.
export function draftDescription(draft: TaskDraft, source: {id:string;host:string} | null) {
  const acceptance = draft.acceptance.split('\n').map(line=>line.trim()).filter(Boolean).map(line=>`- [ ] ${line.replace(/^-\s*(?:\[[ xX]\]\s*)?/, '')}`).join('\n')
  const meta = `\n\nSlate risk: ${draft.risk}` + (source ? `\nSlate chat: ${source.host}/${source.id}` : '')
  const checks = acceptance ? `\n\n## Acceptance criteria\n${acceptance}` : ''
  return draft.description.replace(/^Slate (?:chat|risk):.*$/gm, "").trim().slice(0,Math.max(0,CARD_DESC_MAX - meta.length - checks.length)) + checks + meta
}
export function chatSource(description: string) {
  const match = description.match(/^Slate chat: (codex|claude|pi|on-my-pi|chatgpt|claude-web)\/([a-f0-9]{32})$/m)
  return match ? {host:match[1],id:match[2]} : null
}
