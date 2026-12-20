import { screen,waitFor,within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { it,expect } from 'vitest'
import { makeCard,makeColumn } from '@/test/factories'
import { renderApp } from '@/test/renderApp'
import { installFakeApi } from '@/test/fakeApi'
import { en } from '@/i18n/locales/en'
import { CardDelivery } from './CardDelivery'
import type { CardDetail,Comment } from '@/lib/api/types'
const c:Comment={id:1,board_id:1,card_id:1,author:'Atlas',author_kind:'agent',body:'## Actual result\nReport ready\n## Technical solution\nDeduplicate by primary key\n## Test evidence\n3 checks passed\n## Remaining risks\nWindows untested\n## Screenshots or preview\n[Actual preview](https://example.com/demo)',created_at:'2026-12-04T12:00:00Z',updated_at:'2026-12-04T12:00:00Z'}
const card:CardDetail={...makeCard({id:1,version:9,column_id:3,column:'Delivered',done:true,pending_acceptance:true,description:'Daily report goal'}),comments:[c],dependencies:[],column_instruction:''}
const columns=[makeColumn({id:1,name:'In progress',next_column_id:2}),makeColumn({id:2,name:'Review',next_column_id:3}),makeColumn({id:3,name:'Delivered',is_done:true})]
it('shows reported sections and requires a reason for rework with the reviewed version',async()=>{
 const api=installFakeApi({'POST /api/v1/cards/1/delivery-review':{...card,column_id:1,column:'In progress'}})
 renderApp(<CardDelivery card={card} columns={columns} events={[]} renderCardReference={(_,s)=>s}/>)
 for(const text of ['Daily report goal','Report ready',en.delivery.solution,'Deduplicate by primary key','3 checks passed','Windows untested'])expect(screen.getByText(text)).toBeInTheDocument()
 expect(screen.queryByText(en.delivery.delivered)).not.toBeInTheDocument()
 expect(screen.queryByText(en.delivery.awaiting)).not.toBeInTheDocument()
 expect(screen.getByRole('link',{name:'Actual preview'})).toBeInTheDocument()
 await userEvent.click(screen.getByRole('button',{name:en.delivery.return}))
 const dialog=screen.getByRole('dialog')
 expect(within(dialog).getByRole('button',{name:en.delivery.return})).toBeDisabled()
 await userEvent.type(within(dialog).getByRole('textbox',{name:en.delivery.reason}),'Add Windows tests')
 await userEvent.click(within(dialog).getByRole('button',{name:en.delivery.return}))
 await waitFor(()=>expect(api.count('POST /api/v1/cards/1/delivery-review')).toBe(1))
 expect(api.calls[0].body).toEqual({decision:'return',reason:'Add Windows tests',version:9})
})

it('does not offer automatic branch approval for a human-only card',()=>{
 installFakeApi({})
 renderApp(<CardDelivery card={{...card,column_id:2,done:false,pending_acceptance:false,human_only:true,branch:'slate/'+card.key.toLowerCase()+'-desktop'}} columns={columns} events={[]} renderCardReference={(_,s)=>s}/>)
 expect(screen.getByRole('button',{name:en.delivery.reviewAction})).toBeDisabled()
 expect(screen.getByText(en.delivery.manualMergeHint)).toBeVisible()
 expect(screen.getByRole('button',{name:en.delivery.return})).toBeEnabled()
})

// 用返工前后的评论复现 IMPC-85，确保原型和旧图都不会冒充本轮成果。
it('keeps design inputs, rejected screenshots and placeholder text out of the latest preview',()=>{
 const url='https://www.figma.com/design/mock'
 const old='![旧图](/api/v1/attachments/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa)'
 const requirement='![输入](/api/v1/attachments/eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee)'
 const comments=[
  {...c,id:0,body:requirement,author_kind:'human' as const},
  {...c,body:'## 实际结果\n第一版\n## 截图或预览\n'+old},
  {...c,id:2,body:'## 实际结果\n返工\n## 截图或预览\n标题三语实机结果\n[设计](https://WWW.FIGMA.COM./design/a)\n'+old+'\n'+requirement},
  {...c,id:3,body:'## 审查结论：不通过\n'+old},
 ]
 renderApp(<CardDelivery card={{...card,url,comments}} columns={columns} events={[]} renderCardReference={(_,s)=>s}/>)
 const preview=within(screen.getByText(en.delivery.preview).parentElement!)
 expect(preview.queryAllByRole('link')).toHaveLength(0)
 expect(preview.queryAllByRole('img')).toHaveLength(0)
 expect(preview.getByText(en.delivery.missing)).toBeVisible()
})

// 同一轮的研发图、补充图和审查图都要保留，按附件去重，点击查看时不混入需求图片。
it('combines runtime screenshots across reports before links and isolates the gallery',async()=>{
 const dev='![研发](/api/v1/attachments/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa)'
 const review='![复审](/api/v1/attachments/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb)'
 const extra='![补图](/api/v1/attachments/cccccccccccccccccccccccccccccccc)'
 const input='![需求](/api/v1/attachments/dddddddddddddddddddddddddddddddd)'
 const comments=[
  {...c,body:c.body+'\n运行截图\n'+dev},
  {...c,id:2,body:'补充运行截图\n'+extra},
  {...c,id:3,body:'<!-- slate-delivery:preview -->\n运行截图\n'+review+'\n'+dev},
  {...c,id:4,body:input+'\n'+dev,author_kind:'human' as const},
 ]
 renderApp(<div data-slot="dialog-content"><CardDelivery card={{...card,description:input,comments}} columns={columns} events={[]} renderCardReference={(_,s)=>s}/></div>)
 const preview=within(screen.getByText(en.delivery.preview).parentElement!)
 expect(preview.getAllByRole('img').map(img=>img.getAttribute('alt'))).toEqual(['研发','补图','复审'])
 expect(preview.getByRole('link',{name:'Actual preview'})).toBeVisible()
 await userEvent.click(preview.getByRole('button',{name:'研发'}))
 expect(within(screen.getByRole('dialog')).getByText('1 / 3')).toBeVisible()
})

// 保留原来的展开布局和提交原文，避免前端把技术说明或第五条结果截掉。
it('shows all sections and the complete numbered result as written',()=>{
 const body=c.body.replace('Report ready','1. 打开文件\n2. 预览文本\n3. 下载文件\n4. 定位消息\n5. 切换标题')
 renderApp(<CardDelivery card={{...card,comments:[{...c,body}]}} columns={columns} events={[]} renderCardReference={(_,s)=>s}/>)
 for(const text of ['Daily report goal','切换标题','Deduplicate by primary key','3 checks passed','Windows untested'])expect(screen.getByText(text)).toBeVisible()
 expect(screen.getAllByRole('listitem')).toHaveLength(5)
})
