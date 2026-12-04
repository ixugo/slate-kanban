import { describe, expect,it } from 'vitest'
import { makeCard,makeColumn } from '@/test/factories'
import type { BoardEvent,Comment,CardDetail } from '@/lib/api/types'
import { buildDeliveryReplay,compactDeliveryText,deliveryBlocks,deliverySummary,isDeliveryReview } from './deliveryModel'
function comment(id:number,body:string,author_kind:Comment['author_kind']='agent'):Comment {
  return {id,body,author:'Atlas',author_kind,board_id:1,card_id:1,created_at:`2026-12-04T10:0${id}:00Z`,updated_at:`2026-12-04T10:0${id}:00Z`}
}
function detail(comments:Comment[]):CardDetail{return {...makeCard({id:1,description:'Original acceptance'}),column_instruction:'',dependencies:[],comments}}
const report='<!-- slate-delivery:result -->\nBuilt the report\n<!-- slate-delivery:evidence -->\nTests failed: 1\n<!-- slate-delivery:risks -->\nNot verified on Windows\n<!-- slate-delivery:preview -->\n![actual](/api/v1/attachments/123)'
describe('delivery summary',()=>{
 it('extracts explicitly reported result, evidence, risk and preview without turning report into success',()=>{
   expect(deliveryBlocks(report)).toEqual({result:'Built the report',evidence:'Tests failed: 1',risks:'Not verified on Windows',preview:'![actual](/api/v1/attachments/123)'})
   const summary=deliverySummary(detail([comment(1,report)]),[])
   expect(summary.evidence?.text).toBe('Tests failed: 1')
   expect(summary.risks?.text).toBe('Not verified on Windows')
 })
 it('does not carry previous evidence into a returned delivery or a new attempt',()=>{
   const d=detail([comment(1,report),comment(2,'Return\n<!-- slate-delivery-review:returned -->','human'),comment(3,'## 实际结果\nNew implementation')])
   const s=deliverySummary(d,[])
   expect(s.result?.text).toBe('New implementation')
   expect(s.evidence).toBeUndefined()
   expect(s.risks).toBeUndefined()
 })
 it('only enables review with a valid linked delivery target',()=>{
   const cols=[makeColumn({id:2,name:'Review',next_column_id:3}),makeColumn({id:3,name:'Delivered',is_done:true})]
   expect(isDeliveryReview(cols[0],cols)).toBe(true)
   expect(isDeliveryReview(cols[0],[cols[0]])).toBe(false)
   expect(isDeliveryReview(cols[1],cols)).toBe(false)
 })
})
describe('key replay',()=>{
 it('keeps human decisions, actual reported sections and moves, skips tool logs and routine updates',()=>{
   const d=detail([comment(1,'TRACE do things\nDEBUG next'),comment(2,'研发方案\nCheck existing files'),comment(3,report),comment(4,'Need another test','human')])
   const events:BoardEvent[]=[
     {id:1,type:'card.claimed',board_id:1,card_id:1,actor:'Atlas',actor_kind:'agent',payload:{},created_at:'2026-12-04T10:00:00Z'},
     {id:2,type:'card.moved',board_id:1,card_id:1,actor:'Atlas',actor_kind:'agent',payload:{from:'进行中',to:'审查'},created_at:'2026-12-04T10:05:00Z'},
   ]
   const steps=buildDeliveryReplay(d,events)
   expect(steps.map(s=>s.kind)).toEqual(['goal','plan','implementation','verification','risk','preview','comment','event'])
   expect(compactDeliveryText('Tests: passed\n```\n'+ 'log line\n'.repeat(200)+'```')).toBe('Tests: passed')
 })
})
