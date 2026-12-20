import type { Comment, DecisionAction } from '@/lib/api/types'

// 只读取服务端决策标记，普通评论不解析成决定。
export function actionOf(c: Comment): DecisionAction | undefined {
  if (!c.ext) return
  try { return JSON.parse(c.ext)?.decision } catch { return undefined }
}

// 按编号关联依据和处理记录，避免为每项决定扫描完整评论。时间复杂度 O(n)。
export function decisionIndex(comments: Comment[]) {
  const sources = new Map<number, Comment>()
  const records = new Map<number, { source: Comment; decision: Comment; result?: Comment }>()
  const locked = new Set<number>()
  for (const c of comments) {
    const action = actionOf(c)
    if (!action) { if (c.body) sources.set(c.id, c); continue }
    locked.add(c.id)
    locked.add(action.ref)
    const source = sources.get(action.ref)
    const item = records.get(action.ref)
    if (action.action === 'confirm' && source) records.set(c.id, { source, decision: c })
    else if (item) item.result = c
  }
  return { sources: [...sources.values()], records: [...records.values()], locked }
}
