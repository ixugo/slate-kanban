import type { BoardEvent, CardDetail, CardView, Column, Comment, Snapshot } from '@/lib/api/types'
import { inlineSource, parseInline } from '@/lib/md/inline'

export function needsDeliveryReview(card: CardView) {
  return !card.archived_at && (card.done ? !card.delivery_approved : !!card.pending_acceptance)
}

export function needsReview(card: CardView, snapshot: Snapshot) {
  if (card.archived_at) return false
  if (card.done || card.pending_acceptance) return needsDeliveryReview(card)
  return !!(card.human_only || card.human_gate || snapshot.columns.some(c => c.id === card.column_id && c.human_gate))
}

export type DeliveryField = 'result' | 'solution' | 'evidence' | 'risks' | 'preview'
export type DeliverySection = { text: string; comment: Comment; sources?: Comment[] }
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

// 只接受明确写进交付预览的网页，排除设计稿、原型分享域名和无效地址。
function isPreviewLink(href:string) {
  if (!URL.canParse(href)) return false
  const url=new URL(href)
  return /^https?:$/.test(url.protocol) && !/(^|\.)(figma\.com|figma\.site|fig\.ma|figma\.short\.gy)\.*$/i.test(url.hostname)
}

const attachmentPath=/\/api\/v1\/attachments\/[a-f0-9]{32}/g

// 按评论顺序扫描本轮证据，附件去重后排在补充链接之前。总耗时随评论正文长度线性增长。
function collectPreview(card:CardDetail, comments:readonly Comment[]):DeliverySection|undefined {
  const images=new Map<string,string>(), links=new Map<string,string>(), sources:Comment[]=[]
  const current=new Set(comments)
  const inputs=new Set(card.description.match(attachmentPath))
  // 旧交付和人工反馈的附件即使被重新引用，仍然属于历史证据或输入。
  for(const comment of card.comments) {
    if(current.has(comment)) continue
    for(const src of comment.body.match(attachmentPath)??[]) inputs.add(src)
  }
  for(const comment of comments) {
    const {body}=comment
    if(comment.author_kind!=='agent') {
      for(const src of body.match(attachmentPath)??[]) inputs.add(src)
      continue
    }
    const {preview}=deliveryBlocks(body)
    if(/(?:审查|复审)结论[：:]\s*不通过|review failed/i.test(body)) continue
    // 旧版审查可能只在正文里贴图。仅在注明运行截图时回收，避免把计划和设计说明当成果。
    if(!preview&&!/运行截图|实机截图|runtime screenshots?/i.test(body)) continue
    const before=images.size+links.size
    const source=(preview??body).replace(/^(?:\x60{3}|~~~)[^]*?^(?:\x60{3}|~~~)/gm,'')
    for(const node of parseInline(source)) {
      if(node.kind==='image'&&!inputs.has(node.src)&&!images.has(node.src)) images.set(node.src,inlineSource([node]))
      if(preview&&node.kind==='link'&&isPreviewLink(node.href)&&!links.has(node.href)) links.set(node.href,inlineSource([node]))
    }
    if(images.size+links.size>before) sources.push(comment)
  }
  if(sources.length) return {text:[...images.values(),...links.values()].join('\n\n'),comment:sources[0],sources}
}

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

// 只聚合最近一次研发结果之后的截图，返工前的证据留在评论里。
export function deliverySummary(card:CardDetail, events:readonly BoardEvent[]):DeliverySummary {
  const result:DeliverySummary={}
  const after=returnedAt(card.comments,events)
  const comments=ordered(card.comments).filter(c=>Date.parse(c.created_at)>after && !decisionPattern.test(c.body))
  let start=0
  for(const [index,comment] of comments.entries()) {
    const blocks=deliveryBlocks(comment.body)
    // A new explicit result starts a new delivery attempt; only later evidence belongs to it.
    if(blocks.result) {delete result.solution;delete result.evidence;delete result.risks;start=index}
    for(const field of Object.keys(blocks) as DeliveryField[]) if(field!=='preview') result[field]={text:blocks[field]!,comment}
    if(!Object.keys(blocks).length&&comment.author_kind==='agent'&&!/^(?:#{1,4}\s*)?(研发方案|研發方案|审查方案|審查方案|development plan|review plan|計画)/i.test(comment.body.trim())) {
      result.legacy=comment
      const lines=comment.body.split('\n')
      const evidence=lines.filter(line=>/^(?:\s*[-*]\s*)?(?:测试|測試|验证|驗證|构建|建置|tests?\b|verification|build\b|テスト)/i.test(line.trim()))
      const risks=lines.filter(line=>/^(?:\s*[-*]\s*)?(?:剩余风险|剩餘風險|限制|未验证|未驗證|risks?\b|limitations?\b|not verified|残存リスク)/i.test(line.trim()))
      if(evidence.length&&!result.evidence) result.evidence={text:evidence.join('\n'),comment}
      if(risks.length&&!result.risks) result.risks={text:risks.join('\n'),comment}
    }
  }
  result.preview=collectPreview(card,comments.slice(start))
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
