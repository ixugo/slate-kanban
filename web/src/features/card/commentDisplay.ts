import type { Comment } from '@/lib/api/types'

/** Server-confirmed machine test receipts remain in ext for audit/validation.
 * Hide only their exact rendered lines, not human prose or Markdown examples. */
export function visibleCommentBody(comment: Comment): string {
  if (comment.author_kind !== 'agent' || !comment.ext) return comment.body
  const receipts = new Set<string>()
  try {
    const metadata = JSON.parse(comment.ext)
    if (!Array.isArray(metadata?.test_runs)) return comment.body
    for (const record of metadata.test_runs) {
      if (typeof record !== 'string') continue
      const fields = record.trim().split(/\s+/)
      if (fields.length !== 11 || !/^[a-f0-9]{40}(?:[a-f0-9]{24})?$/.test(fields[1])) continue
      receipts.add('Slate test: ' + fields.join(' '))
      fields[1] = fields[1].slice(0, 6)
      receipts.add('Slate test: ' + fields.join(' '))
    }
  } catch {
    return comment.body
  }
  if (!receipts.size) return comment.body
  let fence = ''
  return comment.body.split('\n').filter(line => {
    const trimmed = line.trim()
    if (fence) {
      if (trimmed.startsWith(fence) && [...trimmed].every(ch => ch === fence[0])) fence = ''
      return true
    }
    const opener = trimmed.match(/^(`{3,}|~{3,})/)
    if (opener) {
      fence = opener[0]
      return true
    }
    return !receipts.has(trimmed.replace(/\s+/g, ' '))
  }).join('\n').trim()
}
