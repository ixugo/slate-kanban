import type { CardView } from '@/lib/api/types'

// 一次扫描未筛选的看板快照，关联任务按卡去重，交付与人工验收分别计数。时间复杂度 O(n)。
export function summarize(cards: CardView[]) {
  const stats = {
    delivered: 0, approved: 0, pending: 0, checks: 0, linked: 0, linkedDone: 0,
    kinds: { prototype: 0, full: 0, limited: 0, integration: 0, unknown: 0 },
    risks: [] as CardView[], open: [] as CardView[],
  }
  for (const card of cards) {
    const scope = card.delivery_scope
    if (scope?.related_ids?.length || scope?.follow_up_of?.length || scope?.regression_of?.length || scope?.verifies?.length) {
      stats.linked++
      if (card.done) stats.linkedDone++
      else stats.open.push(card)
    }
    if (!card.done) continue
    stats.delivered++
    if (card.delivery_approved) stats.approved++
    else if (!card.archived_at && card.pending_acceptance) stats.pending++
    stats.kinds[scope?.kind ?? 'unknown']++
    if (scope?.unverified?.length) {
      stats.checks += scope.unverified.length
      stats.risks.push(card)
    }
  }
  return stats
}
