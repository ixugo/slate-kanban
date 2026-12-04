import type { BoardEvent, CardDetail, Column, Comment } from '@/lib/api/types'

export type DeliveryField = 'result' | 'evidence' | 'risks' | 'preview'
export type DeliverySection = { text: string; comment: Comment }
export type DeliverySummary = Partial<Record<DeliveryField, DeliverySection>> & { legacy?: Comment }
export type ReplayKind = 'goal' | 'plan' | 'implementation' | 'verification' | 'risk' | 'preview' | 'decision' | 'event' | 'comment'
export type ReplayStep = { id: string; kind: ReplayKind; at: string; text: string; comment?: Comment; event?: BoardEvent }

const fields: Record<string, DeliveryField> = {
  '实际结果':'result','實際結果':'result','actual result':'result','results':'result','実際の結果':'result',
  '测试证据':'evidence','測試證據':'evidence','test evidence':'evidence','verification':'evidence','テスト証拠':'evidence',
  '剩余风险':'risks','剩餘風險':'risks','remaining risks':'risks','残存リスク':'risks',
  '截图或预览':'preview','截圖或預覽':'preview','screenshots or preview':'preview','スクリーンショット・プレビュー':'preview',
}
const sectionKinds: Record<DeliveryField, ReplayKind> = {result:'implementation',evidence:'verification',risks:'risk',preview:'preview'}
const machineSection = /^\s*<!--\s*slate-delivery:(result|evidence|risks|preview)\s*-->\s*$/i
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
      const marker = line.match(machineSection)?.[1] as DeliveryField|undefined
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
    if(blocks.result) {delete result.evidence;delete result.risks;delete result.preview}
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

/** The replay intentionally retains only source excerpts, not tool calls or hidden reasoning. */
export function compactDeliveryText(text:string, limit=850) {
  const clean=text.replace(/<!--[^]*?-->/g,'').replace(/(?:```|~~~)[^\n]*\n[\s\S]*?(?:```|~~~)/g, block=>block.length>420||block.split('\n').length>8?'':block)
    .split('\n').filter(line=>!/^(?:\s*(?:\[?\d{2}:\d{2}:\d{2}|DEBUG\b|TRACE\b|tool_(?:call|result)\b|function_call\b))/i.test(line)).join('\n').trim()
  const chars=Array.from(clean)
  return chars.length>limit?chars.slice(0,limit).join('').trimEnd()+'…':clean
}

export function buildDeliveryReplay(card:CardDetail, events:readonly BoardEvent[]):ReplayStep[] {
  const steps:ReplayStep[]=[]
  steps.push({id:'goal',kind:'goal',at:card.created_at,text:compactDeliveryText(card.description||card.title)})
  for(const event of events) {
    if(event.type==='card.moved'||event.type==='card.archived'||(event.type==='card.updated'&&event.payload.description_change_id)) {
      steps.push({id:'event-'+event.id,kind:'event',text:'',at:event.created_at,event})
    }
  }
  for(const comment of ordered(card.comments)) {
    const body=comment.body.trim()
    if(!body)continue
    const blocks=deliveryBlocks(body)
    const kinds=Object.keys(blocks) as DeliveryField[]
    if(kinds.length) {
      for(const field of kinds) steps.push({id:'comment-'+comment.id+'-'+field,kind:sectionKinds[field],text:compactDeliveryText(blocks[field]!),at:comment.created_at,comment})
      continue
    }
    const text=compactDeliveryText(body)
    if(!text)continue
    let kind:ReplayKind='comment'
    if(decisionPattern.test(body)&&comment.author_kind==='human')kind='decision'
    else if(/^(?:#{1,4}\s*)?(研发方案|研發方案|审查方案|審查方案|development plan|review plan|計画)/i.test(body))kind='plan'
    else if(/^(?:#{1,4}\s*)?(已实现|已實作|已完成|实施结果|實作結果|implemented|implementation|delivered|実装)/i.test(body))kind='implementation'
    else if(/(?:^|\n)(?:#{1,4}\s*)?(测试|驗證|验证|审查通过|审查不通过|測試|tests?\b|verification|review (?:pass|fail)|テスト)/i.test(body))kind='verification'
    else if(comment.author_kind!=='human') {
      // Preserve the raw comment in the full timeline; don't promote noisy agents' logs to replay.
      if(!/!\[|https?:\/\/|风险|風險|risk\b|blocked|失败|失敗|修复|修復|fix\b|提交|commit\b/i.test(body))continue
    }
    steps.push({id:'comment-'+comment.id,kind,text,at:comment.created_at,comment})
  }
  const goal=steps.shift()!
  return [goal,...steps.sort((a,b)=>Date.parse(a.at)-Date.parse(b.at)||Number(!!a.event)-Number(!!b.event))]
}

export function latestDeliveryDecision(comments:readonly Comment[],events:readonly BoardEvent[]=[]) {
  const latest=ordered(comments).filter(c=>c.author_kind==='human'&&decisionPattern.test(c.body)).at(-1)
  if(!latest)return undefined
  const at=Date.parse(latest.created_at)
  if(returnedAt(comments,events)>at || comments.some(c=>Date.parse(c.created_at)>at&&!!deliveryBlocks(c.body).result))return undefined
  return decisionPattern.exec(latest.body)?.[1]
}
