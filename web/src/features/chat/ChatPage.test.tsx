import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { en } from '@/i18n/locales/en'
import { renderApp } from '@/test/renderApp'
import { installFakeApi, type FakeCall } from '@/test/fakeApi'
import { makeBoard, makeCard, makeSnapshot } from '@/test/factories'
import ChatPage from './ChatPage'
import { parseTaskDrafts, draftDescription, chatSource } from './chatDrafts'

const source = {id:'a'.repeat(32),native_id:'native',host:'codex',title:'Discuss navigation',directory:'/project',updated:'2026-12-03T00:00:00Z',resumable:true}
const pi = { ...source, id:'b'.repeat(32),host:'pi',title:'Pi history' }
const webSource={...source,id:'c'.repeat(32),host:'chatgpt',title:'Imported ChatGPT conversation',resumable:false}
const sourceSettings={selected:{chatgpt:'',claude_web:''},automatic:{chatgpt:['/config/chat-history/chatgpt'],'claude-web':['/config/chat-history/claude-web']}}
const hosts=[{id:'codex',name:'Codex',available:true,efforts:['low','high']},{id:'pi',name:'Pi',available:true,efforts:['high']},{id:'chatgpt',name:'ChatGPT',available:false,efforts:[]}]
afterEach(()=>vi.unstubAllGlobals())

function setup(route='/chat?board=1') {
  vi.stubGlobal('slateDesktopChat','/chat-bridge')
  const board=makeBoard({id:1,name:'Slate',project_path:'/project'})
  const response=makeCard({id:4,title:'Build navigation'})
  const api=installFakeApi({
    'GET /api/v1/boards':[board],
    'GET /api/v1/boards/1/snapshot':makeSnapshot(board),
    'GET /chat-bridge':(call:FakeCall)=>{
      const action=call.query.get('action')
      if(action==='hosts')return {body:hosts}
      if(action==='models')return {body:[{id:'model-test',efforts:['high']}]}
      if(action==='sources')return {body:sourceSettings}
      if(action==='history')return {body:{items:call.query.get('host')==='pi'?[pi]:call.query.get('host')==='chatgpt'?[webSource]:[source],more:false}}
      if(action==='messages')return {body:{item:call.query.get('id')===pi.id?pi:source,messages:[{role:'user',text:'Improve navigation'},{role:'assistant',text:'Use a sidebar.'}],more:false}}
      return {status:404}
    },
    'POST /chat-bridge':(call:FakeCall)=>call.query.get('action')==='sources'?{body:{...sourceSettings,selected:call.body}}:{body:{id:source.id,native_id:'native',reply:'[{"title":"Build navigation","description":"Add sidebar","acceptance":["Tests pass"],"risk":"high"}]'}},
    'POST /api/v1/boards/1/cards':response,
  })
  renderApp(<ChatPage/>,{route})
  return api
}

describe('Chat workspace',()=>{
  it('automatically loads and filters history by native host, then restores the selected session',async()=>{
    const api=setup()
    await screen.findByRole('button',{name:/Discuss navigation/})
    await userEvent.selectOptions(screen.getByRole('combobox',{name:en.chat.historyTool}),'pi')
    await userEvent.click(await screen.findByRole('button',{name:/Pi history/}))
    await screen.findByText('Use a sidebar.')
    expect(screen.getByRole('combobox',{name:en.chat.tool})).toHaveValue('pi')
    await userEvent.selectOptions(screen.getByRole('combobox',{name:en.chat.historyTool}),'codex')
    await userEvent.click(await screen.findByRole('button',{name:/Discuss navigation/}))
    await userEvent.type(screen.getByRole('textbox',{name:en.chat.prompt}),'Continue planning')
    await userEvent.type(screen.getByRole('combobox',{name:en.chat.model}),'model-test')
    await userEvent.click(screen.getByRole('button',{name:en.chat.send}))
    await waitFor(()=>expect(api.count('POST /chat-bridge')).toBe(1))
    expect(api.calls.find(c=>c.method==='POST'&&c.path==='/chat-bridge')?.body).toMatchObject({
      profile:{host:'codex',model:'model-test'},source_id:source.id,prompt:'Continue planning',directory:'/project',
    })
  })

  it('saves authorized local history sources and automatically loads the selected provider',async()=>{
    const api=setup()
    await screen.findByRole('button',{name:/Discuss navigation/})
    await userEvent.click(screen.getByRole('button',{name:en.chat.sourceSettings}))
    const field=await screen.findByRole('textbox',{name:'ChatGPT · '+en.chat.sourcePath})
    await userEvent.type(field,'/exports/ChatGPT')
    await userEvent.click(screen.getByRole('button',{name:en.common.save}))
    await waitFor(()=>expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    expect(api.calls.find(c=>c.method==='POST'&&c.query.get('action')==='sources')?.body).toEqual({chatgpt:'/exports/ChatGPT',claude_web:''})
    await userEvent.selectOptions(screen.getByRole('combobox',{name:en.chat.historyTool}),'chatgpt')
    await screen.findByRole('button',{name:/Imported ChatGPT conversation/})
  })

  it('requires explicit approval of generated drafts before creating a risk-classified task',async()=>{
    const api=setup('/chat?board=1&session='+source.id+'&host=codex')
    await screen.findByText('Use a sidebar.')
    const generate=await screen.findByRole('button',{name:en.chat.generate})
    await waitFor(()=>expect(generate).toBeEnabled())
    await userEvent.click(generate)
    const title=await screen.findByRole('textbox',{name:en.chat.taskTitle})
    expect(title).toHaveValue('Build navigation')
    expect(api.count('POST /api/v1/boards/1/cards')).toBe(0)
    await userEvent.click(screen.getByRole('button',{name:'Review and create 1 tasks'}))
    await waitFor(()=>expect(api.count('POST /api/v1/boards/1/cards')).toBe(1))
    expect(api.calls.find(c=>c.path==='/api/v1/boards/1/cards')?.body).toMatchObject({
      title:'Build navigation',risk:'high',human_only:true,column_id:1,
      description: expect.stringContaining('Slate chat: codex/'+source.id),
    })
    await screen.findByText(en.chat.created)
  })

  it('does not expose the native chat interface in a regular browser',()=>{
    vi.stubGlobal('slateDesktopChat',undefined)
    renderApp(<ChatPage/>)
    expect(screen.getByText(en.chat.desktopOnly)).toBeInTheDocument()
  })
})

describe('task draft data',()=>{
  it('only parses bounded and validated proposals; arbitrary text never creates tasks',()=>{
    expect(parseTaskDrafts('invalid')).toEqual([])
    const [draft]=parseTaskDrafts('```json\n[{"title":"Plan","description":"scope","acceptance":["pass"],"risk":"unknown"}]\n```')
    expect(draft.risk).toBe('medium')
    const description=draftDescription(draft,source)
    expect(description).toContain('- [ ] pass')
    expect(chatSource(description)).toEqual({host:'codex',id:source.id})
  })
})
