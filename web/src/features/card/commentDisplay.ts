import type { Comment } from '@/lib/api/types'

// Only the exact historical aggregate, adjacent to a registered machine row.
const legacyTestStats = /^\*\*测试统计\*\* 累计 [0-9]+ 次，重复 [0-9]+\.[0-9]%，主动复跑 [0-9]+ 次，已结束跨度 [0-9]+s，并行重叠 [0-9]+s。(?:[A-Za-z0-9][A-Za-z0-9_.-]{0,47} [0-9]+s(?:、[A-Za-z0-9][A-Za-z0-9_.-]{0,47} [0-9]+s)*(?:、其余见 get_test_runs)?)?$/
const label = /^[A-Za-z0-9][A-Za-z0-9_.-]{0,47}$/
function validRecord(fields: string[]) {
  if (fields.length !== 11 || !/^[a-f0-9]{40}(?:[a-f0-9]{24})?$/.test(fields[1])) return false
  if (![0, 2, 3, 4, 10].every(i => label.test(fields[i])) || !['normal', 'rerun'].includes(fields[9])) return false
  if (!/^\d+$/.test(fields[5]) || !/^\d+$/.test(fields[6])) return false
  const start = Number(fields[5]), end = Number(fields[6])
  if (start <= 0 || start >= 2**34 || end >= 2**34 || (fields[7] === 'running' ? end !== 0 : end < start)) return false
  switch (fields[7]) {
    case 'passed': return fields[8] === '0'
    case 'failed': return /^\d+$/.test(fields[8]) && Number(fields[8]) >= 1 && Number(fields[8]) <= 255
    case 'running':
    case 'interrupted': return fields[8] === '-'
    default: return false
  }
}

/** Server-confirmed machine test receipts remain in ext for audit/validation.
 * Hide only their exact rendered lines, not human prose or Markdown examples. */
export function visibleCommentBody(comment: Comment): string {
  if (comment.author_kind !== 'agent' || !comment.ext) return comment.body
  const receipts = new Set<string>()
  try {
    const metadata = JSON.parse(comment.ext)
    if (!Array.isArray(metadata?.test_runs)) return comment.body
    for (const record of metadata.test_runs) {
      if (typeof record !== 'string') return comment.body
      const fields = record.trim().split(/\s+/)
      if (!validRecord(fields)) return comment.body
      receipts.add('Slate test: ' + fields.join(' '))
      fields[1] = fields[1].slice(0, 6)
      receipts.add('Slate test: ' + fields.join(' '))
    }
  } catch {
    return comment.body
  }
  if (!receipts.size) return comment.body
  let fence = ''
  const lines = comment.body.split('\n')
  const plain = new Set<number>()
  const remove = new Set<number>()
  lines.forEach((line, i) => {
    const trimmed = line.trim()
    if (fence) {
      if (trimmed.startsWith(fence) && [...trimmed].every(ch => ch === fence[0])) fence = ''
      return
    }
    const opener = trimmed.match(/^(`{3,}|~{3,})/)
    if (opener) {
      fence = opener[0]
      return
    }
    plain.add(i)
    if (!receipts.has(trimmed.replace(/\s+/g, ' '))) return
    remove.add(i)
    if (i >= 2 && plain.has(i-2) && plain.has(i-1) && !lines[i-1].trim() && legacyTestStats.test(lines[i-2].trim())) {
      remove.add(i-2)
      remove.add(i-1)
    }
  })
  return lines.filter((_,i) => !remove.has(i)).join('\n').trim()
}
