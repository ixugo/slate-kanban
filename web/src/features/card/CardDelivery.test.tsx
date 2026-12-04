import { screen,waitFor,within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { it,expect } from 'vitest'
import { makeCard,makeColumn } from '@/test/factories'
import { renderApp } from '@/test/renderApp'
import { installFakeApi } from '@/test/fakeApi'
import { en } from '@/i18n/locales/en'
import { CardDelivery } from './CardDelivery'
import { CardReplay } from './CardReplay'
import type { CardDetail,Comment } from '@/lib/api/types'
const c:Comment={id:1,board_id:1,card_id:1,author:'Atlas',author_kind:'agent',body:'## Actual result\nReport ready\n## Test evidence\n3 checks passed\n## Remaining risks\nWindows untested\n## Screenshots or preview\n[Actual preview](https://example.com/demo)',created_at:'2026-12-04T12:00:00Z',updated_at:'2026-12-04T12:00:00Z'}
const card:CardDetail={...makeCard({id:1,version:9,column_id:2,column:'Review',description:'Daily report goal'}),comments:[c],dependencies:[],column_instruction:''}
const columns=[makeColumn({id:1,name:'In progress',next_column_id:2}),makeColumn({id:2,name:'Review',next_column_id:3}),makeColumn({id:3,name:'Delivered',is_done:true})]
it('shows reported sections and requires a reason for rework with the reviewed version',async()=>{
 const api=installFakeApi({'POST /api/v1/cards/1/delivery-review':{...card,column_id:1,column:'In progress'}})
 renderApp(<CardDelivery card={card} columns={columns} events={[]} renderCardReference={(_,s)=>s}/>)
 for(const text of ['Daily report goal','Report ready','3 checks passed','Windows untested'])expect(screen.getByText(text)).toBeInTheDocument()
 expect(screen.getByRole('link',{name:'Actual preview'})).toBeInTheDocument()
 await userEvent.click(screen.getByRole('button',{name:en.delivery.return}))
 const dialog=screen.getByRole('dialog')
 expect(within(dialog).getByRole('button',{name:en.delivery.return})).toBeDisabled()
 await userEvent.type(within(dialog).getByRole('textbox',{name:en.delivery.reason}),'Add Windows tests')
 await userEvent.click(within(dialog).getByRole('button',{name:en.delivery.return}))
 await waitFor(()=>expect(api.count('POST /api/v1/cards/1/delivery-review')).toBe(1))
 expect(api.calls[0].body).toEqual({decision:'return',reason:'Add Windows tests',version:9})
})
it('can step through chronological replay without calling any model',async()=>{
 installFakeApi({})
 renderApp(<CardReplay card={card} events={[]} engineers={[]} renderCardReference={(_,s)=>s} onRaw={()=>{}}/>)
 expect(screen.getByRole('slider',{name:en.delivery.progress})).toHaveValue('0')
 await userEvent.click(screen.getByRole('button',{name:en.delivery.next}))
 expect(screen.getByRole('slider',{name:en.delivery.progress})).toHaveValue('1')
 expect(screen.getAllByText('Report ready').length).toBeGreaterThan(0)
 await userEvent.click(screen.getByRole('button',{name:en.delivery.restart}))
 expect(screen.getByRole('slider',{name:en.delivery.progress})).toHaveValue('0')
})
