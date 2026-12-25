import { Navigate, Route, Routes } from 'react-router-dom'
import { ChatActivity, ChatTranscript } from './ChatActivity'
import { fireEvent, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { en } from '@/i18n/locales/en'
import { renderApp } from '@/test/renderApp'
import { installFakeApi, type FakeCall } from '@/test/fakeApi'
import { makeBoard, makeSnapshot } from '@/test/factories'
import ChatPage from './ChatPage'
import { newDraft, draftDescription, chatSource } from './chatDrafts'

const source = {id:'a'.repeat(32),native_id:'native',host:'codex',title:'Discuss navigation',directory:'/project',updated:'2026-12-03T00:00:00Z',resumable:true}
const pi = { ...source, id:'b'.repeat(32),host:'pi',title:'Pi history' }
const webSource={...source,id:'c'.repeat(32),host:'chatgpt',title:'Imported ChatGPT conversation',resumable:false}
const hosts=[{id:'codex',name:'Codex',available:true,efforts:['low','high']},{id:'pi',name:'Pi',available:true,efforts:['high']},{id:'chatgpt',name:'ChatGPT',available:false,efforts:[]}]
afterEach(()=>vi.unstubAllGlobals())

function setup(route='/chat?board=1', profile={host:'',model:'',effort:''}, installed=hosts, quickBoard?:number, replyUsage={used:4200,limit:16000}) {
  vi.stubGlobal('slateDesktopChat','/chat-bridge')
  const board=makeBoard({id:1,name:'Slate',project_path:'/project'})
  const api=installFakeApi({
    'GET /api/v1/boards':[board],
    'GET /api/v1/boards/1/snapshot':makeSnapshot(board),
    'GET /chat-bridge':(call:FakeCall)=>{
      const action=call.query.get('action')
      if(action==='profile')return {body:profile}
      if(action==='hosts')return {body:installed}
      if(action==='skills')return {body:[{name:'design-review',description:'Review design',source:'agents'}]}
      if(action==='models')return {body:[{id:'model-test',efforts:['high']}]}
      if(action==='history')return {body:{items:call.query.get('host')==='pi'?[pi]:[source,webSource],more:false}}
      if(action==='messages')return {body:{item:call.query.get('id')===pi.id?pi:source,messages:[{role:'user',text:'Improve navigation'},{role:'assistant',text:'Use a sidebar.'}],more:false}}
      return {status:404}
    },
    'PUT /chat-bridge': (call:FakeCall)=>({body:call.body}),
    'POST /chat-bridge': (call:FakeCall)=>({body:{
      id:source.id,native_id:'native',reply:'The navigation plan is ready.',usage:replyUsage,
      ...((call.body as {task_board_id?:number}).task_board_id ? {tasks:[{id:4,key:'SLATE-4',board_id:1,title:'Build navigation'},{id:5,key:'SLATE-5',board_id:1,title:'Export report',moved_to:'To do'}]} : {}),
    }}),
  })
  const ui=renderApp(<Routes>
    <Route path="/start" element={<Navigate to="/chat?board=1" state={{starter:profile,newSession:true}}/>}/>
    <Route path="/chat" element={<ChatPage quickBoard={quickBoard}/>}/>
    <Route path="/b/1" element={<p>First project board</p>}/>
  </Routes>,{route})
  return {...api, unmount:ui.unmount}
}

async function selectOption(label: string, option: string) {
  await userEvent.click(screen.getByRole('combobox', { name: label }))
  await userEvent.click(await screen.findByRole('option', { name: option }))
}

async function setChatModel() {
  await userEvent.click(screen.getByRole('button',{name:en.chat.model}))
  await selectOption(en.chat.tool, 'Codex')
  await userEvent.click(await screen.findByRole('button',{name:'model-test'}))
  await userEvent.keyboard('{Escape}')
}

describe('Chat workspace',()=>{
  it('renders large context counts in M while retaining the exact accessibility label', async () => {
    const api=setup('/chat?board=1',{host:'codex',model:'model-test',effort:''},hosts,undefined,{used:1234567,limit:2000000})
    fireEvent.change(screen.getByRole('textbox',{name:en.chat.prompt}),{target:{value:'Synthetic usage fixture'}})
    await waitFor(()=>expect(screen.getByRole('button',{name:en.chat.send})).toBeEnabled())
    await userEvent.click(screen.getByRole('button',{name:en.chat.send}))
    await screen.findByText('The navigation plan is ready.')
    const context=await screen.findByRole('img',{name:'1,234,567 / 2,000,000 context tokens'})
    await userEvent.hover(context)
    expect((await screen.findAllByText('1.23M tokens used of 2.00M')).length).toBeGreaterThan(0)
    api.unmount()
  })

  it('restores independent project shortcut input and one global conversation input', async () => {
    const global=setup()
    const prompt=()=>screen.getByRole('textbox',{name:en.chat.prompt})
    fireEvent.change(prompt(),{target:{value:'全局草稿\n下一行'}})
    global.unmount()
    const first=setup('/chat?board=1',undefined,hosts,1)
    expect(prompt()).toHaveValue('')
    fireEvent.change(prompt(),{target:{value:'项目一'}})
    first.unmount()
    const second=setup('/chat?board=2',undefined,hosts,2)
    expect(prompt()).toHaveValue('')
    fireEvent.change(prompt(),{target:{value:'项目二'}})
    second.unmount()
    const restored=setup('/chat?board=1',undefined,hosts,1)
    expect(prompt()).toHaveValue('项目一')
    fireEvent.change(prompt(),{target:{value:''}})
    restored.unmount()
    const cleared=setup('/chat?board=1',undefined,hosts,1)
    expect(prompt()).toHaveValue('')
    cleared.unmount()
    const other=setup('/chat?board=2',undefined,hosts,2)
    expect(prompt()).toHaveValue('项目二')
    other.unmount()
    setup('/chat?board=2')
    expect(prompt()).toHaveValue('全局草稿\n下一行')
  })

  it('keeps the global input while switching conversation and clears it after successful send', async () => {
    const api=setup('/chat?board=1',{host:'codex',model:'model-test',effort:''})
    const prompt=screen.getByRole('textbox',{name:en.chat.prompt})
    fireEvent.change(prompt,{target:{value:'同一个草稿'}})
    await userEvent.click(await screen.findByRole('button',{name:/Discuss navigation/}))
    expect(screen.getByRole('textbox',{name:en.chat.prompt})).toHaveValue('同一个草稿')
    await userEvent.click(screen.getByRole('button',{name:en.chat.new}))
    expect(screen.getByRole('textbox',{name:en.chat.prompt})).toHaveValue('同一个草稿')
    await waitFor(()=>expect(screen.getByRole('button',{name:en.chat.send})).toBeEnabled())
    await userEvent.click(screen.getByRole('button',{name:en.chat.send}))
    await screen.findByText('The navigation plan is ready.')
    api.unmount()
    setup()
    expect(screen.getByRole('textbox',{name:en.chat.prompt})).toHaveValue('')
  })

  it('never sends without a project, even through a legacy task=0 URL', async () => {
    const api=setup('/chat?task=0', {host:'codex',model:'model-test',effort:''})
    const prompt = await screen.findByRole('textbox',{name:en.chat.prompt})
    await userEvent.type(prompt,'Build a form')
    expect(screen.getByRole('button',{name:en.chat.send})).toBeEnabled()
    await userEvent.keyboard('{Enter}')
    expect(api.count('POST /chat-bridge')).toBe(0)
    await userEvent.click(await screen.findByRole('option',{name:'Slate'}))
    await userEvent.click(screen.getByRole('button',{name:en.chat.send}))
    await waitFor(()=>expect(api.calls.find(c=>c.method==='POST')?.body).toMatchObject({task_board_id:1}))
  })

  it('returns to the first board only when onboarding creates a card', async () => {
    setup('/start', {host:'codex',model:'model-test',effort:''})
    await screen.findByText(en.setup.compose)
    await userEvent.type(screen.getByRole('textbox',{name:en.chat.prompt}),'Build a form')
    await userEvent.click(screen.getByRole('button',{name:en.chat.send}))
    await screen.findByText('First project board')
  })

  it('shows progress inline and groups commands by call ID between public messages', async () => {
    renderApp(<ChatTranscript messages={[
      {role:'thinking', text:'private'},
      {role:'progress', text:'**Checking tests**'},
      {role:'tool',call_id:'1',tool:'exec_command',text:'pwd'},
      {role:'thinking',text:''},
      {role:'tool',call_id:'2',tool:'exec_command',text:'git status'},
      {role:'tool',call_id:'2',text:'clean',exit_code:0},
      {role:'tool',call_id:'1',text:'/project',exit_code:0},
      {role:'tool',tool:'mcp__slate__list_cards',text:'cards'},
      {role:'assistant',text:'Done'},
    ]}/>)
    expect(screen.getByText('Checking tests').tagName).toBe('STRONG')
    expect(screen.queryByText('private')).toBeNull()
    expect(screen.queryByText(en.chat.thought)).toBeNull()
    expect(screen.getByText('Used the Slate integration')).toBeVisible()
    expect(screen.getByText('Done')).toBeVisible()
    const group=screen.getByText('Ran 2 commands')
    expect(group.closest('details')?.open).toBe(false)
    await userEvent.click(group)
    const command=screen.getByText('Ran pwd')
    await userEvent.click(command)
    expect(command.closest('details')?.querySelector('pre')?.textContent).toBe('$ pwd\n/project')
  })

  it('collapses script metadata and preserves the raw result on demand',async()=>{
    const raw='Script completed\nWall time 0.2 seconds\nOutput:\n{"exit_code":0,"output":"hello"}'
    renderApp(<ChatActivity message={{role:'tool',text:raw}}/>)
    const summary=screen.getByText(en.chat.script)
    const details=summary.closest('details')!
    expect(details.open).toBe(false)
    expect(details).toHaveTextContent('0.2s · exit 0')
    await userEvent.click(summary)
    expect(details.open).toBe(true)
    expect(details.querySelector('pre')?.textContent).toBe('hello')
    await userEvent.click(screen.getByText(en.chat.rawOutput))
    expect(details.querySelector('details')?.querySelector('pre')?.textContent).toBe(raw)
  })

  it('limits pasted files, allows attachment-only turns and preserves the draft after failure', async () => {
    const api = setup()
    await setChatModel()
    const prompt = screen.getByRole('textbox', { name: en.chat.prompt })
    const send = screen.getByRole('button', { name: en.chat.send })
    const file = new File(['hello'], 'demo.txt', { type: 'text/plain' })
    fireEvent.paste(prompt, { clipboardData: { files: Array(7).fill(file) } })
    expect(screen.getByText(en.chat.fileLimit)).toBeVisible()
    expect(send).toBeDisabled()
    fireEvent.paste(prompt, { clipboardData: { files: [file] } })
    expect(send).toBeEnabled()
    api.set('POST /chat-bridge', () => ({ status: 422, body: 'failed' }))
    await userEvent.click(send)
    await waitFor(() => expect(api.count('POST /chat-bridge')).toBe(1))
    await waitFor(() => expect(send).toBeEnabled())
    expect(screen.getByText('demo.txt')).toBeVisible()
    await userEvent.click(screen.getByRole('button', { name: 'Remove demo.txt' }))
    expect(send).toBeDisabled()
  })

  it('saves one complete custom model and keeps it when another tool has no selection', async () => {
    const api = setup()
    const modelButton = screen.getByRole('button', { name: en.chat.model })
    await userEvent.click(modelButton)
    await selectOption(en.chat.tool, 'Pi')
    await userEvent.type(screen.getByRole('textbox', { name: en.chat.model }), 'provider/my-model')
    expect(api.count('PUT /chat-bridge')).toBe(0)
    await userEvent.keyboard('{Escape}')
    await waitFor(() => expect(api.count('PUT /chat-bridge')).toBe(1))
    expect(api.calls.find(call => call.method === 'PUT')?.body).toEqual({
      host: 'pi', model: 'provider/my-model', effort: '',
    })
    await userEvent.click(modelButton)
    await selectOption(en.chat.tool, 'Codex')
    await userEvent.keyboard('{Escape}')
    await userEvent.click(screen.getByRole('button', { name: en.chat.new }))
    expect(modelButton).toHaveTextContent('provider/my-model')
    expect(api.count('PUT /chat-bridge')).toBe(1)
  })

  it('restores the saved reasoning effort and keeps it out of a different tool’s history', async () => {
    const profile = { host: 'codex', model: 'model-test', effort: 'high' }
    const api = setup('/chat', profile)
    const modelButton = screen.getByRole('button', { name: en.chat.model })
    await waitFor(() => expect(modelButton).toHaveTextContent(profile.model))
    await userEvent.click(modelButton)
    expect(screen.getByRole('combobox', { name: en.chat.effort })).toHaveTextContent('High')
    await userEvent.keyboard('{Escape}')
    await selectOption(en.chat.historyTool, 'Pi')
    await userEvent.click(await screen.findByRole('button', { name: /Pi history/ }))
    expect(modelButton).toHaveTextContent(en.chat.chooseModel)
    expect(api.count('PUT /chat-bridge')).toBe(0)
  })

  it('automatically loads and filters history by native host, then restores the selected session',async()=>{
    const api=setup()
    await screen.findByRole('button',{name:/Discuss navigation/})
    await selectOption(en.chat.historyTool, 'Pi')
    await userEvent.click(await screen.findByRole('button',{name:/Pi history/}))
    await screen.findByText('Use a sidebar.')
    await userEvent.click(screen.getByRole('button',{name:en.chat.model}))
    expect(screen.getByRole('combobox',{name:en.chat.tool})).toHaveTextContent(en.chat.chooseTool)
    await userEvent.keyboard('{Escape}')
    await selectOption(en.chat.historyTool, 'Codex')
    await userEvent.click(await screen.findByRole('button',{name:/Discuss navigation/}))
    await userEvent.type(screen.getByRole('textbox',{name:en.chat.prompt}),'Continue planning')
    await setChatModel()
    expect(screen.getByRole('button',{name:en.chat.model})).toHaveTextContent('model-test')
    await userEvent.click(screen.getByRole('button',{name:en.chat.send}))
    await waitFor(()=>expect(api.count('POST /chat-bridge')).toBe(1))
    expect(api.calls.find(c=>c.method==='POST'&&c.path==='/chat-bridge')?.body).toMatchObject({
      profile:{host:'codex',model:'model-test'},source_id:source.id,prompt:'Continue planning',directory:'/project',
    })
  })

  it('only shows native tools and native history; old web providers are excluded',async()=>{
    const api=setup('/chat?host=chatgpt')
    await screen.findByRole('button',{name:/Discuss navigation/})
    expect(screen.getByRole('combobox',{name:en.chat.historyTool})).toHaveTextContent('Codex')
    expect(screen.queryByRole('option',{name:'ChatGPT'})).not.toBeInTheDocument()
    expect(screen.queryByRole('button',{name:/Imported ChatGPT conversation/})).not.toBeInTheDocument()
    expect(api.calls.some(c=>c.query.get('action')==='sources')).toBe(false)
  })

  it('formats the model and reasoning effort without rewriting the profile', async () => {
    const api = setup('/chat', { host: 'codex', model: 'gpt-6.3-astra', effort: 'medium' })
    const trigger = screen.getByRole('button', { name: en.chat.model })
    await waitFor(() => expect(trigger).toHaveTextContent('GPT-6.3 Astra'))
    expect(trigger).toHaveTextContent('Medium')
    expect(api.count('PUT /chat-bridge')).toBe(0)
  })

  it('activates task mode from a board link and sends the selected local skill',async()=>{
    const api=setup('/chat?board=1&task=1')
    await screen.findByRole('button',{name:/Discuss navigation/})
    await waitFor(() => expect(screen.getByRole('combobox',{name:en.chat.selectProject})).toHaveTextContent('Slate'))
    expect(screen.getByText(en.chat.taskMode)).toBeVisible()
    expect(screen.queryByRole('button',{name:en.chat.generate})).not.toBeInTheDocument()
    const input=screen.getByRole('textbox',{name:en.chat.prompt})
    await userEvent.type(input,'/des')
    expect(await screen.findByRole('option',{name:/design-review/})).toBeInTheDocument()
    await userEvent.keyboard('{Enter}')
    expect(input).toHaveValue('/design-review ')
    expect(screen.getByText('/design-review', {selector:'span'})).toBeVisible()
    await userEvent.type(input,'Create a card for navigation')
    const send=screen.getByRole('button',{name:en.chat.send})
    expect(send).toBeEnabled()
    await userEvent.click(send)
    expect(await screen.findByRole('combobox',{name:en.chat.tool})).toBeVisible()
    expect(api.count('POST /chat-bridge')).toBe(0)
    await selectOption(en.chat.tool, 'Codex')
    await userEvent.click(screen.getByRole('button',{name:'model-test'}))
    await userEvent.keyboard('{Escape}')
    await userEvent.click(screen.getByRole('button',{name:en.chat.send}))
    await waitFor(()=>expect(api.count('POST /chat-bridge')).toBe(1))
    expect(api.calls.find(c=>c.method==='POST'&&c.path==='/chat-bridge')?.body).toMatchObject({
      task_board_id:1,skills:['design-review'],prompt:'/design-review Create a card for navigation',
    })
    expect(await screen.findByRole('link',{name:/SLATE-4.*Build navigation/})).toHaveAttribute('href','/b/1?card=4')
    expect(screen.getByRole('link',{name:/Moved to To do.*SLATE-5.*Export report/})).toHaveAttribute('href','/b/1?card=5')
    const ring = screen.getByRole('img',{name:'4,200 / 16,000 context tokens'})
    await userEvent.hover(ring)
    expect(await screen.findByRole('tooltip')).toHaveTextContent('26% used (74% remaining)')
  })

  it('does not expose the native chat interface in a regular browser',()=>{
    vi.stubGlobal('slateDesktopChat',undefined)
    renderApp(<ChatPage/>)
    expect(screen.getByText(en.chat.desktopOnly)).toBeInTheDocument()
  })
})

describe('task draft data',()=>{
  it('manual drafts keep acceptance and source metadata for human approval',()=>{
    const draft={...newDraft(),title:'Plan',description:'scope',acceptance:'pass'}
    expect(draft.risk).toBe('medium')
    const description=draftDescription(draft,source)
    expect(description).toContain('- [ ] pass')
    expect(chatSource(description)).toEqual({host:'codex',id:source.id})
  })
})

it.each([['codex','Codex'],['claude','Claude Code']])('refreshes %s availability only on send and opens model guidance', async (host,name) => {
  const api = setup('/chat?board=1',{host,model:'model-test',effort:''},[{id:host,name,available:true,efforts:[]}])
  let available = true
  api.set('GET /chat-bridge', (call:FakeCall) => {
    switch(call.query.get('action')) {
      case 'hosts': return {body:[{id:host,name,available,efforts:[]}]}
      case 'profile': return {body:{host,model:'model-test',effort:''}}
      case 'history': return {body:{items:[],more:false}}
      case 'messages': return {body:{item:source,messages:[{role:'user',text:'Plan a task'},{role:'assistant',text:'The navigation plan is ready.'}],more:false}}
      default: return {body:[]}
    }
  })
  const prompt = await screen.findByRole('textbox',{name:en.chat.prompt})
  await userEvent.type(prompt,'Plan a task')
  const send = screen.getByRole('button',{name:en.chat.send})
  await waitFor(()=>expect(send).toBeEnabled())
  available = false
  const previousHostRequests=api.calls.filter(call=>call.query.get('action')==='hosts').length
  await userEvent.hover(send)
  expect(api.calls.filter(call=>call.query.get('action')==='hosts')).toHaveLength(previousHostRequests)
  expect(screen.queryByRole('tooltip')).toBeNull()
  await userEvent.click(send)
  expect(await screen.findByRole('alert')).toHaveTextContent(name+' is unavailable.')
  expect(screen.getByRole('combobox',{name:en.chat.tool})).toBeVisible()
  expect(api.count('POST /chat-bridge')).toBe(0)
  expect(prompt).toHaveValue('Plan a task')
  await userEvent.keyboard('{Escape}')
  available = true
  await userEvent.click(send)
  await waitFor(()=>expect(api.count('POST /chat-bridge')).toBe(1))
  await screen.findByText('The navigation plan is ready.')
})
