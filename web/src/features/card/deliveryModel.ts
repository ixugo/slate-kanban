import type { BoardEvent, CardDetail, CardView, Column, Comment, Snapshot } from '@/lib/api/types'

export function needsDeliveryReview(card: CardView) {
  return !card.archived_at && (card.done ? !card.delivery_approved : !!card.pending_acceptance)
}

export function needsReview(card: CardView, snapshot: Snapshot) {
  if (card.archived_at) return false
  if (card.done || card.pending_acceptance) return needsDeliveryReview(card)
  return !!(card.human_only || card.human_gate || snapshot.columns.some(c => c.id === card.column_id && c.human_gate))
}

export type DeliveryField = 'result' | 'solution' | 'evidence' | 'risks' | 'preview'
export type DeliverySection = { text: string; comment: Comment }
export type DeliverySummary = Partial<Record<DeliveryField, DeliverySection>> & { legacy?: Comment }

const fields: Record<string, DeliveryField> = {
  '实际结果':'result','實際結果':'result','actual result':'result','results':'result','実際の結果':'result',
  '解决方案':'solution','解決方案':'solution','solution':'solution','technical solution':'solution','解決策':'solution',
  '测试证据':'evidence','測試證據':'evidence','test evidence':'evidence','verification':'evidence','テスト証拠':'evidence',
  '剩余风险':'risks','剩餘風險':'risks','remaining risks':'risks','残存リスク':'risks',
  '截图或预览':'preview','截圖或預覽':'preview','screenshots or preview':'preview','スクリーンショット・プレビュー':'preview',
}
const machineSection = /^\s*<!--\s*slate-delivery:(result|solution|evidence|risks|preview)\s*-->\s*$/i
const decisionPattern = /<!--\s*slate-delivery-review:(approved|returned|approved_pending_merge)\s*-->/
const imageOrLink = /!\[[^\]]*\]\([^\n]+\)|\[[^\]]+\]\(https?:\/\/[^\n]+\)/gi

/** Comments are the source of truth. Recognize explicit headings, not inferred outcomes. */
export function deliveryBlocks(body:string): Partial<Record<DeliveryField,string>> {
  const output: Partial<Record<DeliveryField,string>> = {}
  let current: DeliveryField|undefined
  let fence = false
  for (const line of body.split('\n')) {
    if (/^\s*(?:```|~~~)/.test(line)) fence = !fence
    if (!fence) {
      const marker = line.match(machineSection)?.[1]?.toLowerCase() as DeliveryField|undefined
      const heading = line.match(/^\s*#{1,4}\s+(.+?)\s*[:：]?\s*$/)?.[1]?.trim().replace(/[:：]$/,'').toLowerCase()
      if (marker || heading) {
        const field = marker ?? fields[heading!]
        if (field) { current = field; continue }
        // Do not absorb an unrelated Markdown section into a delivery result.
        current = undefined
      }
    }
    if (current) output[current] = (output[current] ? output[current]+'\n' : '') + line
  }
  for (const key of Object.keys(output) as DeliveryField[]) {
    const value = output[key]?.trim()
    if (value) output[key] = value
    else delete output[key]
  }
  return output
}

export function isDeliveryReview(col:Column|undefined, columns:readonly Column[]) {
  return !!col && !col.is_done && !!columns.find(c=>c.id===col.next_column_id&&c.is_done) &&
    (col.workflow_stage==='review'||!!col.human_gate||/^(审查|審查|review|レビュー|검토)$/i.test(col.name))
}

function ordered(comments:readonly Comment[]) {
  return comments.slice().sort((a,b)=>Date.parse(a.created_at)-Date.parse(b.created_at)||a.id-b.id)
}
function returnedAt(comments:readonly Comment[], events:readonly BoardEvent[]) {
  const times = [
    ...comments.filter(c=>c.author_kind==='human'&&decisionPattern.exec(c.body)?.[1]==='returned').map(c=>Date.parse(c.created_at)),
    ...events.filter(e=>e.type==='card.moved'&&/^(审查|審查|review|レビュー|검토)$/i.test(String(e.payload.from))&&/^(进行中|進行中|in progress|진행 중)$/i.test(String(e.payload.to))).map(e=>Date.parse(e.created_at)),
  ].filter(Number.isFinite)
  return times.length?Math.max(...times):-Infinity
}

export function deliverySummary(card:CardDetail, events:readonly BoardEvent[]):DeliverySummary {
  const result:DeliverySummary={}
  const after=returnedAt(card.comments,events)
  const comments=ordered(card.comments).filter(c=>Date.parse(c.created_at)>after && !decisionPattern.test(c.body))
  for(const comment of comments) {
    const blocks=deliveryBlocks(comment.body)
    // A new explicit result starts a new delivery attempt; only later evidence belongs to it.
    if(blocks.result) {delete result.solution;delete result.evidence;delete result.risks;delete result.preview}
    for(const field of Object.keys(blocks) as DeliveryField[]) result[field]={text:blocks[field]!,comment}
    const attachments=comment.body.match(imageOrLink)
    if(!blocks.preview&&attachments?.length&&!result.preview) result.preview={text:attachments.join('\n\n'),comment}
    if(!Object.keys(blocks).length&&comment.author_kind==='agent'&&!/^(?:#{1,4}\s*)?(研发方案|研發方案|审查方案|審查方案|development plan|review plan|計画)/i.test(comment.body.trim())) {
      result.legacy=comment
      const lines=comment.body.split('\n')
      const evidence=lines.filter(line=>/^(?:\s*[-*]\s*)?(?:测试|測試|验证|驗證|构建|建置|tests?\b|verification|build\b|テスト)/i.test(line.trim()))
      const risks=lines.filter(line=>/^(?:\s*[-*]\s*)?(?:剩余风险|剩餘風險|限制|未验证|未驗證|risks?\b|limitations?\b|not verified|残存リスク)/i.test(line.trim()))
      if(evidence.length&&!result.evidence) result.evidence={text:evidence.join('\n'),comment}
      if(risks.length&&!result.risks) result.risks={text:risks.join('\n'),comment}
    }
  }
  return result
}

/** The delivery summary retains only source excerpts, not tool calls or hidden reasoning. */
export function compactDeliveryText(text:string, limit=850) {
  const clean=text.replace(/<!--[^]*?-->/g,'').replace(/(?:```|~~~)[^\n]*\n[\s\S]*?(?:```|~~~)/g, block=>block.length>420||block.split('\n').length>8?'':block)
    .split('\n').filter(line=>!/^(?:\s*(?:\[?\d{2}:\d{2}:\d{2}|DEBUG\b|TRACE\b|tool_(?:call|result)\b|function_call\b))/i.test(line)).join('\n').trim()
  const chars=Array.from(clean)
  return chars.length>limit?chars.slice(0,limit).join('').trimEnd()+'…':clean
}

export function latestDeliveryDecision(comments:readonly Comment[],events:readonly BoardEvent[]=[]) {
  const latest=ordered(comments).filter(c=>c.author_kind==='human'&&decisionPattern.test(c.body)).at(-1)
  if(!latest)return undefined
  const at=Date.parse(latest.created_at)
  if(returnedAt(comments,events)>at || comments.some(c=>Date.parse(c.created_at)>at&&!!deliveryBlocks(c.body).result))return undefined
  return decisionPattern.exec(latest.body)?.[1]
}
