import { describe, expect, it } from 'vitest'
import type { Comment } from '@/lib/api/types'
import { visibleCommentBody } from './commentDisplay'
const full = 'a'.repeat(40)
const raw = 'review-1221-pg ' + full + ' darwin-arm64 go-test-pg migration 1798097789 1798097820 passed 0 normal pg-pass'
const line = 'Slate test: ' + raw.replace(full, full.slice(0,6))
const example = 'Slate test: ' + raw
function comment(body: string, kind: Comment['author_kind'] = 'agent', ext = JSON.stringify({test_runs: [raw]})): Comment {
  return { id: 1, board_id: 1, card_id: 1, author_kind: kind, author: 'Reviewer', body, ext, created_at: '', updated_at: '' }
}
describe('visibleCommentBody', () => {
  it('suppresses exact persisted machine lines without altering meaningful evidence', () => {
    const c = comment('实际 PostgreSQL 迁移通过。\n\n- [x] 旧数据未改变\n' + line + '\n![截图](/api/v1/attachments/a)\n' + example)
    expect(visibleCommentBody(c)).toBe('实际 PostgreSQL 迁移通过。\n\n- [x] 旧数据未改变\n![截图](/api/v1/attachments/a)')
    expect(c.body).toContain(line)
    expect(c.ext).toContain(full)
  })
  it('removes only registered adjacent legacy cumulative statistics and keeps original evidence', () => {
    const stats = '**测试统计** 累计 1 次，重复 0.0%，主动复跑 0 次，已结束跨度 31s，并行重叠 0s。go-test-pg 31s'
    const humanEvidence = stats + '\nHuman observation: 31 seconds'
    const body = humanEvidence + '\n' + stats + '\n\n' + line + '\nActual failed assertion'
    expect(visibleCommentBody(comment(body))).toBe(humanEvidence + '\nActual failed assertion')
    expect(visibleCommentBody(comment(stats + '\n\n' + line, 'human'))).toContain(stats)
    expect(visibleCommentBody(comment(stats + '\n\n' + line.replace('pg-pass','other')))).toContain(stats)
  })
  it('preserves human prose, unmatched receipts, fenced examples and malformed metadata', () => {
    expect(visibleCommentBody(comment(line, 'human'))).toBe(line)
    expect(visibleCommentBody(comment(line, 'agent','{}'))).toBe(line)
    expect(visibleCommentBody(comment(line, 'agent','bad'))).toBe(line)
    const block = '```text\n' + example + '\n```\n~~~\n' + line + '\n~~~'
    expect(visibleCommentBody(comment(block + '\n' + line))).toBe(block)
    expect(visibleCommentBody(comment(line.replace('pg-pass','other')))).toBe(line.replace('pg-pass','other'))
  })
})
