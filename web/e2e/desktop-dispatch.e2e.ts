import { execFileSync } from 'node:child_process'
import { expect, test, type APIRequestContext, type Page } from '@playwright/test'
import { existsSync, readFileSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { en } from '../src/i18n/locales/en'

const root = process.env.SLATE_DESKTOP_E2E_ROOT!
type Call = { effort: string; stage: string; id: string; ephemeral: boolean }
function calls(): Call[] {
  try { return readFileSync(join(root,'calls.jsonl'),'utf8').trim().split('\n').filter(Boolean).map(line=>JSON.parse(line)) }
  catch (err) { if ((err as NodeJS.ErrnoException).code === 'ENOENT') return []; throw err }
}
async function json<T>(response: Awaited<ReturnType<APIRequestContext['get']>>): Promise<T> {
  expect(response.ok(), await response.text()).toBeTruthy()
  return response.json()
}

test.beforeEach(async ({page})=>{
  await page.route('**/api/v1/update',route=>route.fulfill({json:{current:'0.0.1',latest:'',notes:'',url:'',has_update:false,can_apply:false}}))
  await page.addInitScript({content:readFileSync(join(root,'bridge.js'),'utf8')})
})

async function saveDescription(page:Page, text:string, cardId:number) {
  const card = page.getByRole('dialog').first()
  await card.getByRole('button',{name:en.card.descEdit,exact:true}).click()
  const editor=card.getByRole('textbox',{name:en.card.field.description,exact:true})
  await editor.click()
  await page.keyboard.press('ControlOrMeta+a')
  await page.keyboard.insertText(text)
  const saved=page.waitForResponse(r=>r.request().method()==='PATCH'&&r.url().endsWith('/api/v1/cards/'+cardId))
  await page.keyboard.press('ControlOrMeta+Enter')
  await expect.poll(async()=> (await saved).status()).toBe(200)
}

test('actual desktop bridge: one description save, bounded outage, readable terminal, recovery and review',async({page,request})=>{
  const board=await json<{id:number; columns:{id:number;name:string}[]; engineers:{id:number;role_id:number;kind:string}[]}>(await request.post('/api/v1/boards',{data:{name:'Desktop browser E2E',slug:'E2EDESK',template:'dev',locale:'en',project_path:join(root,'project')}}))
  const dev=board.columns[2]!,review=board.columns[3]!
  const engineer=board.engineers.find(e=>e.kind==='dev')!
  expect(engineer).toBeTruthy()
  const card=await json<{id:number}>(await request.post('/api/v1/boards/'+board.id+'/cards',{data:{title:'Browser dispatch test',description:'Fixture network outage first attempt',column_id:dev.id}}))
  const detail=()=>request.get('/api/v1/cards/'+card.id).then(r=>json<{description:string;column_id:number;claim_active:boolean;comments:{body:string}[]}>(r))
  await page.goto('/b/'+board.id+'?card='+card.id)
  await expect(page.getByRole('textbox',{name:en.card.field.title})).toHaveValue('Browser dispatch test')
  // Real bridge setup follows the same-origin private API; the browser never
  // intercepts dispatch/board traffic. Only the unrelated release check is stubbed.
  const bridge=await page.evaluate(()=>window.slateDesktopDispatch!)
  expect(bridge).toBeTruthy()
  const mutate=async(method:string, suffix:string,body:object)=>page.evaluate(async({bridge,method,suffix,body})=>{
    const res=await fetch(bridge+suffix,{method,headers:{'Content-Type':'application/json','X-Slate-Desktop':'dispatch'},body:JSON.stringify(body)})
    return {status:res.status,body:await res.text()}
  },{bridge,method,suffix,body})
  expect((await mutate('PATCH','?engineer_id='+engineer.role_id,{host:'codex',model:'fixture-model',effort:''})).status).toBe(200)
  expect((await mutate('PUT','',{enabled:true})).status).toBe(200)
  try {
    await expect.poll(async()=> (await detail()).comments.some(c=>c.body.includes('Dispatch has stopped')),{timeout:20000}).toBe(true)
    expect(calls()).toHaveLength(1)
    await page.getByRole('button',{name:en.card.terminal.title}).click()
    const terminal=page.getByRole('dialog',{name:/Terminal/})
    // The readable chat and retained raw transcript intentionally contain the
    // same error. Only the former is visible before expanding the disclosure.
    const agentOutput=terminal.getByRole('region',{name:en.card.terminal.description})
    await expect(agentOutput.getByRole('alert')).toContainText('workspace routing discovery timed out')
    await expect(agentOutput.getByRole('alert')).toBeVisible()
    await expect(terminal.getByRole('status')).toContainText(en.card.terminal.failed)
    const rawSummary=terminal.locator('summary').filter({hasText:en.chat.rawOutput})
    const raw=rawSummary.locator('..')
    await expect(raw).toHaveJSProperty('open',false)
    await expect(raw.locator('pre')).toContainText('workspace routing discovery timed out')
    await expect(raw.locator('pre')).toBeHidden()
    await rawSummary.click()
    await expect(raw.locator('pre')).toBeVisible()
    await rawSummary.click()
    await expect(raw.locator('pre')).toBeHidden()
    const diagnosticsSummary=terminal.locator('summary').filter({hasText:en.card.terminal.diagnostics})
    const diagnostics=diagnosticsSummary.locator('..')
    await expect(diagnostics).toHaveJSProperty('open',false)
    await expect(diagnostics.locator('pre')).toContainText('failed to refresh available models')
    await expect(diagnostics.locator('pre')).toBeHidden()
    await diagnosticsSummary.click()
    await expect(diagnostics).toHaveJSProperty('open',true)
    await expect(diagnostics.locator('pre')).toBeVisible()
    await expect(terminal).not.toContainText('thread.started')
    await page.keyboard.press('Escape')
    await expect(terminal).toHaveCount(0)
    let patches=0
    const countPatch=(req:import('@playwright/test').Request)=>{if(req.method()==='PATCH'&&req.url().endsWith('/api/v1/cards/'+card.id))patches++}
    page.on('request',countPatch)
    await saveDescription(page,'Fixture network outage edited',card.id)
    await expect.poll(()=>calls().length,{timeout:20000}).toBe(2)
    await expect.poll(async()=>!(await detail()).claim_active).toBe(true)
    // More than one scheduler refresh, not merely an immediate state check.
    await page.waitForTimeout(11000)
    expect(calls()).toHaveLength(2)
    expect(patches).toBe(1)
    expect((await detail()).description).toBe('Fixture network outage edited')
    const events=await json<{events:{type:string;card_id:number;payload:{description_change_id?:number}}[]}>(await request.get('/api/v1/boards/'+board.id+'/events?after=0&limit=200'))
    expect(events.events.filter(e=>e.card_id===card.id&&e.type==='card.updated'&&e.payload.description_change_id)).toHaveLength(1)
    // Fail after a formal thread was started: no immediate retry may create
    // another thread. A later human edit should resume that same native ID.
    await saveDescription(page,'Fixture formal outage',card.id)
    await expect.poll(()=>calls().length,{timeout:20000}).toBe(3)
    await expect.poll(async()=>!(await detail()).claim_active).toBe(true)
    await page.getByRole('button',{name:en.card.terminal.title}).click()
    await expect(terminal.getByRole('status')).toContainText(en.card.terminal.failed)
    await page.keyboard.press('Escape')
    await page.waitForTimeout(1000)
    expect(calls()).toHaveLength(3)
    await saveDescription(page,'Fixture recovery report',card.id)
    const trigger=page.getByRole('button',{name:en.card.terminal.title})
    await expect(trigger).toHaveAttribute('data-running','true',{timeout:20000})
    await expect(trigger.locator('svg g')).toHaveCSS('animation-name','terminal-scroll')
    await expect(trigger.locator('.terminal-caret').first()).toHaveCSS('animation-name','terminal-blink')
    await expect(page.locator('[data-slot=dialog-overlay]').first()).toHaveCSS('background-color','rgba(64, 64, 64, 0.16)')
    await page.getByRole('button',{name:en.card.terminal.title}).click()
    const commandSummary=agentOutput.locator('summary').filter({hasText:en.chat.ran+' fixture running check'})
    const command=commandSummary.locator('..')
    await expect(commandSummary).toBeVisible({timeout:20000})
    await expect(command).toHaveJSProperty('open',false)
    await expect(command.locator('pre')).toBeHidden()
    await expect(terminal.getByRole('status')).toContainText(en.card.terminal.running)
    await commandSummary.click()
    await expect(command).toHaveJSProperty('open',true)
    writeFileSync(join(root,'command-read'),'')
    await expect(command.locator('pre')).toContainText('检查中')
    await expect(command.locator('pre')).toBeVisible()
    await expect(terminal.getByRole('status')).toContainText(en.card.terminal.running)
    writeFileSync(join(root,'output-read'),'')
    await expect(command.locator('pre')).toContainText('检查中…完成')
    await expect(command.locator('pre')).toBeVisible()
    await expect(terminal.getByRole('combobox')).not.toContainText(/#\d+/)
    await page.keyboard.press('Escape')
    await expect.poll(async()=> (await detail()).column_id,{timeout:25000}).toBe(review.id)
    expect(calls().map(c=>c.stage)).toEqual(['execution','execution','execution','execution'])
    const persistent=calls().filter(c=>!c.ephemeral)
    expect(persistent).toHaveLength(4)
    expect(new Set(persistent.map(call=>call.id)).size).toBe(1)
    expect((await detail()).comments.filter(c=>c.body==='Fixture implementation plan')).toHaveLength(0)
    expect(persistent[0]!.id).toBe(persistent[1]!.id)
    await expect(trigger).toHaveAttribute('data-running','false')
    await expect(trigger.locator('svg g')).toHaveCSS('animation-name','none')
    await expect(page.getByText('Fixture verified report').first()).toBeVisible()
    expect((await detail()).comments.some(c=>c.body.includes('<!-- slate-delivery:solution -->\nValidated fixture JSON schema'))).toBe(true)
    await expect(page.getByText(en.card.timeline.title)).toBeVisible()
    await page.getByRole('button',{name:en.card.terminal.title}).click()
    await expect(agentOutput.getByText(/Fixture AI progress/)).toBeVisible()
    await expect(agentOutput.getByText(/Fixture verified report/)).toBeVisible()
    await expect(terminal).not.toContainText('thread.started')
    await expect(terminal).not.toContainText('"outcome"')
    await expect(commandSummary).toBeVisible()
    await expect(command).toHaveJSProperty('open',false)
    await expect(command.locator('pre')).toBeHidden()
    await commandSummary.click()
    await expect(command.locator('pre')).toContainText('检查中…完成')
    await expect(command.locator('pre')).toBeVisible()
    for (const call of calls()) {
      expect(call.effort).toBe('model_reasoning_effort="medium"')
    }
    await expect(terminal.getByRole('status')).toContainText(en.card.terminal.finished)
    page.off('request',countPatch)
  } finally {
    expect((await mutate('PUT','',{enabled:false})).status).toBe(200)
  }
})

test('human delivery review: returns with reason, then approves verified report',async({page,request})=>{
  const board=await json<{id:number;columns:{id:number}[]}>(await request.post('/api/v1/boards',{data:{name:'Delivery browser E2E',slug:'E2EDELIV',template:'dev',locale:'en'}}))
  const card=await json<{id:number}>(await request.post('/api/v1/boards/'+board.id+'/cards',{data:{title:'Review actual report',description:'Verify the report',column_id:board.columns[4]!.id}}))
  await json(await request.post('/api/v1/cards/'+card.id+'/comments',{data:{body:'## Actual result\nVerified report body\n## Test evidence\nThree checks passed'}}))
  await page.goto('/review')
  await page.getByText('Review actual report', {exact:true}).click()
  const backdrop = page.locator('[data-slot="dialog-overlay"]')
  await expect(backdrop).toHaveAttribute('data-undimmed','true')
  await expect(backdrop).toHaveCSS('background-color','rgba(64, 64, 64, 0.16)')
  await page.emulateMedia({ colorScheme: 'dark' })
  await expect(backdrop).toHaveCSS('background-color','rgba(12, 12, 12, 0.32)')
  await expect(backdrop).toHaveCSS('backdrop-filter','none')
  await expect(page.getByText('Verified report body').first()).toBeVisible()
  await page.getByRole('button',{name:en.delivery.return,exact:true}).click()
  const returnDialog=page.getByRole('dialog',{name:en.delivery.return,exact:true})
  await expect(returnDialog.getByRole('button',{name:en.delivery.return,exact:true})).toBeDisabled()
  await returnDialog.getByRole('textbox',{name:en.delivery.reason}).fill('Missing a final check')
  await returnDialog.getByRole('button',{name:en.delivery.return,exact:true}).click()
  const detail=()=>request.get('/api/v1/cards/'+card.id).then(r=>json<{column_id:number;version:number;done:boolean}>(r))
  await expect.poll(async()=> (await detail()).column_id).toBe(board.columns[2]!.id)
  await expect(page.getByText('Missing a final check').first()).toBeVisible()
  // A new result has been reviewed; move back via the real REST endpoint.
  const move=await request.post('/api/v1/cards/'+card.id+'/move',{data:{column_id:board.columns[4]!.id}})
  expect(move.ok(),await move.text()).toBeTruthy()
  await json(await request.post('/api/v1/cards/'+card.id+'/comments',{data:{body:'## Actual result\nFinal report\n<!-- slate-delivery:solution -->\nDeduplicate by primary key\n## Test evidence\nAll checks passed'}}))
  await expect(page.getByText('Final report').first()).toBeVisible()
  const solution = page.getByRole('heading',{name:en.delivery.solution})
  await expect(solution).toBeVisible()
  await expect(solution.locator('..')).toContainText('Deduplicate by primary key')
  await page.getByRole('button',{name:en.delivery.reviewAction,exact:true}).focus()
  await page.keyboard.press('Meta+Enter')
  const approveDialog=page.getByRole('dialog',{name:en.delivery.approve,exact:true})
  await expect(approveDialog).toBeVisible()
  await page.keyboard.press('Meta+Enter')
  await expect(approveDialog).toHaveCount(0)
  await expect(page.getByText(en.delivery.accepted,{exact:true})).toBeVisible()
  expect((await detail()).column_id).toBe(board.columns[4]!.id)
  await page.reload()
  await expect(page.getByText(en.delivery.accepted,{exact:true}).first()).toBeVisible()

  await page.goto('/review')
  await expect(page.getByText(en.review.pendingCards, {exact:false})).toBeVisible()
  await expect(page.getByText('Review actual report', {exact:true})).toHaveCount(0)
  const manual=await json<{id:number;key:string;version:number}>(await request.post('/api/v1/boards/'+board.id+'/cards',{data:{title:'Manual-only dedicated branch',human_only:true,column_id:board.columns[3]!.id}}))
  const linked=await json<{version:number}>(await request.patch('/api/v1/cards/'+manual.id,{data:{branch:'slate/'+manual.key.toLowerCase()+'-desktop',version:manual.version}}))
  await page.goto('/b/'+board.id+'?card='+manual.id)
  await expect(page.getByText(en.delivery.manualMergeHint)).toBeVisible()
  await expect(page.getByRole('button',{name:en.delivery.reviewAction,exact:true})).toBeDisabled()
  const rejected=await request.post('/api/v1/cards/'+manual.id+'/delivery-review',{data:{decision:'approve',version:linked.version}})
  expect(rejected.ok()).toBe(false)
  expect((await json<{column_id:number;done:boolean}>(await request.get('/api/v1/cards/'+manual.id))).done).toBe(false)
})

test('schedule manual run verifies success and failure independently without changing next occurrence',async({page,request})=>{
  type Schedule={id:number;name:string;next_run:string;enabled:boolean}
  const plans=await json<Schedule[]>(await request.get('/api/v1/schedules'))
  const plan=plans.find(p=>p.name==='Fixture scheduled report')!
  expect(plan).toBeTruthy()
  const actual=()=>request.get('/api/v1/schedules').then(r=>json<Schedule[]>(r)).then(rows=>rows.find(p=>p.id===plan.id))
  await page.goto('/schedules')
  const run=page.getByRole('button',{name:en.schedules.manual+' '+plan.name})
  await run.click()
  const modal=page.getByRole('dialog')
  await expect(modal.getByText(en.schedules.state_success,{exact:true}).first()).toBeVisible()
  await expect(modal.getByText('Fixture daily report',{exact:true}).first()).toBeVisible()
  expect((await actual())?.next_run).toBe(plan.next_run)
  await page.keyboard.press('Escape')
  await expect(modal).toHaveCount(0)
  const {writeFileSync}=await import('node:fs')
  writeFileSync(join(root,'schedule-project','report.json'),JSON.stringify({ready:false,report:'Failed fixture report'}))
  await expect(run).toBeEnabled()
  await run.click()
  await expect(modal.getByText(en.schedules.state_failed,{exact:true}).first()).toBeVisible()
  expect((await actual())?.next_run).toBe(plan.next_run)
  expect((await actual())?.enabled).toBe(true)
})

test('native chat scrolls through all skills and edits the selected name inline', async ({ page }) => {
  const skills = Array.from({length: 24}, (_, i) => ({name: 'review-' + i, description: 'Review code', source: 'agents'}))
  await page.route('**/*?action=skills', route => route.fulfill({json: skills}))
  await page.goto('/chat')
  const input = page.getByRole('textbox', {name: en.chat.prompt})
  await input.fill('Please /')
  const menu = page.getByRole('listbox', {name: en.chat.localSkills})
  await expect(menu.getByRole('option')).toHaveCount(skills.length)
  for (let i = 0; i < 16; i++) await input.press('ArrowDown')
  const active = menu.getByRole('option', {selected:true})
  await expect(active).toContainText('review-16')
  await expect(active).toBeInViewport({ratio: 0.99})
  await input.press('Enter')
  await expect(input).toHaveValue('Please /review-16 ')
  await expect(page.getByText('/review-16', {exact:true})).toBeVisible()
  await input.fill('Please /review-1')
  await expect(menu.getByRole('option', {name:/review-16/})).toBeVisible()
  await input.press('Escape')
})

test('native chat persists a conversation and resumes the same thread after reload',async({page,request})=>{
  const board=await json<{id:number}>(await request.post('/api/v1/boards',{data:{name:'Chat project',slug:'CHATPROJ',template:'dev',locale:'en'}}))
  await page.goto('/chat?board='+board.id)
  const grip=page.getByRole('separator',{name:en.chat.history})
  const box=(await grip.boundingBox())!
  await page.mouse.move(box.x+4,box.y+100)
  await page.mouse.down()
  await page.mouse.move(box.x+64,box.y+100,{steps:5})
  await page.mouse.up()
  await expect(grip).toHaveAttribute('aria-valuenow','300')
  await page.reload()
  await expect(grip).toHaveAttribute('aria-valuenow','300')
  const prompt=page.getByRole('textbox',{name:en.chat.prompt})
  const send=page.getByRole('button',{name:en.chat.send})
  async function selectChatModel() {
    await expect(send).toBeEnabled()
    await send.click()
    await page.getByRole('combobox',{name:en.chat.tool,exact:true}).click()
    await page.getByRole('option',{name:'Codex',exact:true}).click()
    await page.getByRole('button',{name:'fixture-model',exact:true}).click()
    await page.keyboard.press('Escape')
    await expect(send).toBeEnabled()
  }
  await prompt.fill('Fixture native conversation')
  const saved = page.waitForResponse(response => response.request().method() === 'PUT' &&
    new URL(response.url()).searchParams.get('action') === 'profile')
  await selectChatModel()
  expect((await saved).ok()).toBe(true)
  await page.reload()
  await expect(page.getByRole('button',{name:en.chat.model,exact:true})).toHaveText('fixture-model')
  await prompt.fill('Fixture native conversation')
  await prompt.fill('Fixture expired login')
  await send.click()
  const error = page.getByRole('alert').filter({hasText:'expired credentials'})
  await expect(error).toContainText(en.chat.hint_auth)
  await expect(prompt).toHaveValue('Fixture expired login')
  await page.context().grantPermissions(['clipboard-read','clipboard-write'])
  await error.getByRole('button', {name:en.common.copy}).click()
  expect(await page.evaluate(() => navigator.clipboard.readText())).toBe(
    'Codex · fixture-model (Codex app-server turn failed) — 401 Unauthorized: expired credentials ' + en.chat.hint_auth)
  await prompt.fill('Fixture native conversation')
  const originals = await prompt.evaluate(async el => {
    const canvas = document.createElement('canvas')
    canvas.width = 3200
    canvas.height = 1600
    const ctx = canvas.getContext('2d')!
    const pixels = ctx.createImageData(600, 600)
    for (let i = 0; i < pixels.data.length; i += 65536) crypto.getRandomValues(pixels.data.subarray(i, i + 65536))
    ctx.putImageData(pixels, 0, 0)
    const encode = (type: string) => new Promise<Blob>(resolve => canvas.toBlob(b => resolve(b!), type))
    const blob = await encode('image/png')
    if (blob.size <= 1048576) throw new Error('Expected a PNG larger than 1 MiB')
    canvas.width = 64
    canvas.height = 64
    const jpg = await encode('image/jpeg')
    const webp = await encode('image/webp')
    const data = new DataTransfer()
    data.items.add(new File([blob], 'shot.png', { type: 'image/png' }))
    data.items.add(new File(['private-file-test'], 'notes.txt', { type: 'text/plain' }))
    data.items.add(new File([jpg], 'photo.jpg', { type: 'image/jpeg' }))
    data.items.add(new File([webp], 'photo.webp', { type: 'image/webp' }))
    el.dispatchEvent(new ClipboardEvent('paste', { clipboardData: data, bubbles: true, cancelable: true }))
    return Promise.all([blob, jpg, webp].map(async image => {
      const digest = await crypto.subtle.digest('SHA-256', await image.arrayBuffer())
      return Array.from(new Uint8Array(digest), b => b.toString(16).padStart(2, '0')).join('')
    }))
  })
  await expect(page.getByText('shot.png', {exact:true})).toBeVisible()
  await expect(page.getByText('notes.txt', {exact:true})).toBeVisible()
  await send.click()
  await expect(page.getByText('Fixture native chat answer',{exact:true}).first()).toBeVisible()
  await expect(page.getByText('Fixture native chat answer',{exact:true}).first()).toHaveCSS('font-size','15px')
  await expect(page.getByText('Fixture native chat answer',{exact:true}).first()).toHaveCSS('font-weight','450')
  await expect(page.getByText('Fixture native chat answer',{exact:true}).first()).toHaveCSS('line-height','24px')
  await expect(prompt).toHaveCSS('font-size','15px')
  await expect(page).toHaveURL(/session=[0-9a-f]{32}/)
  const attachment = JSON.parse(readFileSync(join(root, 'attachment.json'), 'utf8'))
  expect(attachment.hashes).toEqual(originals)
  expect(attachment.extensions).toEqual(['.png', '.jpg', '.webp'])
  expect(attachment.valid).toBe(true)
  expect(existsSync(attachment.path)).toBe(false)
  const session=new URL(page.url()).searchParams.get('session')
  await page.reload()
  await expect(page.getByText('Fixture native chat answer',{exact:true}).first()).toBeVisible()
  await prompt.fill('Fixture continue conversation')
  await expect(send).toBeEnabled()
  await send.click()
  await expect(page.locator('strong').filter({hasText:'正在读取项目文件'})).toBeVisible()
  await expect(page.locator('strong').filter({hasText:'正在读取项目文件'})).toHaveCSS('font-size','15px')
  const toolOutput = page.locator('details').filter({hasText:'native stdout 中文'})
  await expect(toolOutput.locator('pre')).toBeHidden()
  await toolOutput.locator('summary').click()
  await expect(toolOutput.locator('pre')).toBeVisible()
  await expect(page.getByRole('button', {name: en.chat.stop,exact:true})).toBeVisible()
  writeFileSync(join(root, 'stream-read'), 'ok')
  await expect(page.getByText('Fixture continue conversation',{exact:true})).toBeVisible()
  await expect(page.getByText('Fixture native chat answer',{exact:true})).toHaveCount(2)
  expect(new URL(page.url()).searchParams.get('session')).toBe(session)
  await page.reload()
  await expect(toolOutput).toHaveCount(1)
  await expect(toolOutput.locator('pre')).toBeHidden()
  await prompt.fill('Fixture steer')
  await send.click()
  await expect(page.getByText('Waiting for direction')).toBeVisible()
  await prompt.fill('first guidance')
  await page.getByRole('button',{name:en.chat.steer,exact:true}).click()
  await expect(page.getByText('First direction applied')).toBeVisible()
  await prompt.fill('second guidance')
  await prompt.press('Enter')
  await expect(page.getByText('Both directions applied')).toBeVisible()
  await expect(send).toBeVisible()
  expect(new URL(page.url()).searchParams.get('session')).toBe(session)
})

test('first project chat creates in To do and returns to the live board', async ({page,request})=>{
  const board=await json<{id:number;columns:{id:number}[]}>(await request.post('/api/v1/boards',{data:{name:'First project',slug:'STARTCHAT',template:'dev',locale:'en'}}))
  await page.addInitScript(()=>{
    if (location.pathname === '/chat') history.replaceState({usr:{newSession:true,starter:{host:'codex',model:'fixture-model',effort:''}},key:'start',idx:0},'')
  })
  await page.goto('/chat?board='+board.id+'&task=1')
  await expect(page.getByText(en.setup.compose)).toBeVisible()
  await page.getByRole('textbox',{name:en.chat.prompt}).fill('Fixture first card')
  await page.getByRole('button',{name:en.chat.send}).click()
  await expect(page).toHaveURL(new RegExp('/b/'+board.id+'$'))
  await expect(page.getByText(en.setup.track)).toBeVisible()
  await expect(page.getByText('First guided task',{exact:true})).toBeVisible()
  const snapshot=await json<{cards:{column_id:number}[]}>(await request.get('/api/v1/boards/'+board.id+'/snapshot'))
  expect(snapshot.cards.map(card=>card.column_id)).toEqual([board.columns[1].id])
})

test('update timeout unblocks the real dialog and stops further restart probes',async({page})=>{
  // Do not install a real release on a test runner. This isolates the external
  // release/update endpoint while exercising the production browser state machine.
  let checks=0
  let applied=false
  await page.route('**/api/v1/update',route=>{
    if(route.request().method()==='POST') {
      applied=true
      return route.fulfill({json:{version:'v9.0.0',restarting:true}})
    }
    if(applied)checks++
    return route.fulfill({json:{current:'v0.0.1',latest:'v9.0.0',notes:'Fixture release',url:'https://example.invalid/release',has_update:true,can_apply:true,check_state:'ok'}})
  })
  await page.clock.install()
  await page.goto('/')
  const update=page.getByRole('dialog',{name:en.update.title.replace('{{version}}','v9.0.0')})
  await update.getByRole('button',{name:en.update.now}).click()
  await expect(update.getByText(/Restarting Slate/)).toBeVisible()
  await page.clock.runFor(1100)
  await expect.poll(()=>checks).toBeGreaterThan(0)
  await page.clock.fastForward(60_000)
  await expect(update.getByText('Updated to v9.0.0. Restart Slate, then refresh the page.')).toBeVisible()
  const previous=checks
  await page.clock.fastForward(65_000)
  expect(checks).toBe(previous)
  await page.keyboard.press('Escape')
  await expect(update).toHaveCount(0)
})

test('task drawer slides back faster on close button, backdrop and Escape', async ({page, request}) => {
  const board = await json<{id:number}>(await request.post('/api/v1/boards', {data:{name:'Drawer motion',slug:'DRAWER',template:'dev',locale:'en'}}))
  const card = await json<{id:number}>(await request.post('/api/v1/boards/'+board.id+'/cards', {data:{title:'Drawer motion test'}}))
  await page.setViewportSize({width:1440,height:900})
  await page.emulateMedia({reducedMotion:'no-preference'})
  for (const via of ['button','backdrop','escape']) {
    await page.goto('/b/'+board.id+'?card='+card.id)
    const drawer = page.locator('[data-slot="dialog-content"]').first()
    await expect(drawer).toHaveCSS('animation-duration','0.2s')
    await drawer.evaluate(async el => {
      await Promise.all(el.getAnimations().map(animation => animation.finished))
      el.addEventListener('animationend', event => {
        if (event.target !== el || el.getAttribute('data-state') !== 'closed') return
        const animation = event as AnimationEvent
        document.body.dataset.drawerExit = JSON.stringify({
          duration: animation.elapsedTime,
          right: el.getBoundingClientRect().left >= innerWidth - 1,
        })
      })
    })
    if (via === 'button') await drawer.getByRole('button',{name:en.common.close,exact:true}).click()
    else if (via === 'escape') await page.keyboard.press('Escape')
    else await page.locator('[data-slot="dialog-overlay"]').click({position:{x:20,y:250}})
    await expect(drawer).toHaveCount(0)
    await expect(page.locator('body')).toHaveAttribute('data-drawer-exit',JSON.stringify({duration:0.15,right:true}))
    await expect(page.locator('[data-slot="dialog-overlay"]')).toHaveCount(0)
  }
})

test('desktop project verification settings survive reload and can be cleared', async ({page,request}) => {
  const board = await json<{id:number}>(await request.post('/api/v1/boards', {data:{
    name:'Verification',slug:'VERIFY',project_path:join(root,'project'),template:'dev',locale:'en',
  }}))
  await page.goto('/b/'+board.id+'/settings')
  const form = page.locator('form').filter({hasText:en.verification.title})
  const script = form.getByLabel(en.verification.path)
  const save = form.getByRole('button',{name:en.common.save})
  await script.fill('../other.sh')
  await save.click()
  await expect(form.getByRole('alert')).toBeVisible()
  await script.fill('scripts/verify.sh')
  await form.getByRole('combobox').selectOption('always')
  await form.getByRole('spinbutton').fill('90')
  await save.click()
  await expect(form.getByRole('status')).toBeVisible()
  await page.reload()
  await expect(script).toHaveValue('scripts/verify.sh')
  await expect(form.getByRole('combobox')).toHaveValue('always')
  await expect(form.getByRole('spinbutton')).toHaveValue('90')
  await script.fill('')
  await save.click()
  await expect(form.getByRole('status')).toBeVisible()
  await page.reload()
  await expect(script).toBeEnabled()
  await expect(script).toHaveValue('')
})

test('task drawer remembers resizing and delegates title gestures to Wails', async ({page,request}) => {
  const board = await json<{id:number}>(await request.post('/api/v1/boards',{data:{name:'Resize',slug:'RESIZE',template:'dev',locale:'en'}}))
  const card = await json<{id:number}>(await request.post('/api/v1/boards/'+board.id+'/cards',{data:{title:'Resize card'}}))
  await page.setViewportSize({width:1440,height:900})
  await page.goto('/b/'+board.id+'?card='+card.id)
  const drawer = page.locator('[data-slot="dialog-content"]').first()
  const edge = drawer.getByRole('separator',{name:en.card.title,exact:true})
  await expect(edge).toBeVisible()
  await page.evaluate(()=>{
    document.documentElement.setAttribute('data-slate-mac','')
    window._wails = {invoke: message => {document.body.dataset.gesture = message}}
  })
  const title = drawer.locator('[data-slot="dialog-title"]').first()
  await title.dblclick()
  await expect(page.locator('body')).toHaveAttribute('data-gesture','wails:drag:doubleclick')
  await title.hover()
  await page.mouse.down()
  await page.mouse.move(900,100)
  await page.mouse.up()
  await expect(page.locator('body')).toHaveAttribute('data-gesture','wails:drag')
  const original = await drawer.evaluate(el=>el.offsetWidth)
  await edge.hover()
  await page.mouse.down()
  await page.mouse.move(1440-680+5,400,{steps:12})
  await page.mouse.up()
  await expect(drawer).toHaveCSS('width','680px')
  expect(await page.evaluate(() => localStorage.getItem('slate.card.drawerWidth'))).toBe('680')
  await page.reload()
  await expect(drawer).toHaveCSS('width','680px')
  await expect(drawer.locator('aside').first()).toHaveCSS('border-left-width','0px')
  await edge.press('ArrowLeft')
  await expect(drawer).toHaveCSS('width','696px')
  await page.setViewportSize({width:600,height:900})
  await expect(drawer).toHaveCSS('width','600px')
  await page.setViewportSize({width:1440,height:900})
  await expect(drawer).toHaveCSS('width','696px')
  await edge.dblclick()
  await expect(drawer).toHaveCSS('width',original+'px')
  expect(await drawer.evaluate(el=>getComputedStyle(el,'::-webkit-scrollbar').width)).toBe('6px')
})

// Freeze the real return animation at its first frame, then step through it
// at 60 Hz. A running Animation alone does not guarantee a visible transition.
async function checkCollapse(page: Page, id: string, close: () => Promise<void>) {
  const panel = page.locator('#'+id)
  await panel.evaluate(async el => {
    await Promise.all(el.getAnimations().map(a=>a.finished))
    const observer = new MutationObserver(() => {
      const animation = el.getAnimations().find(a=>a.id==='collapse')
      if (!animation) return
      observer.disconnect()
      animation.pause()
      animation.currentTime = 0
    })
    observer.observe(el, {attributes:true, attributeFilter:['inert']})
  })
  await close()
  await expect.poll(()=>panel.evaluate(el=>el.getAnimations()[0]?.playState)).toBe('paused')
  const frames: number[] = []
  for (let frame=0; frame<16; frame++) {
    const fraction=await panel.evaluate(async (el, frame) => {
      const animation=el.getAnimations()[0]
      animation.currentTime = frame * 1000 / 60
      await new Promise(requestAnimationFrame)
      const clip=getComputedStyle(el).clipPath
      const values=clip.split(' round')[0].match(/[\d.]+(?=px)/g)?.map(Number) ?? []
      const right=values[1]??values[0]
      const left=values[3]??right
      return 1-(left+right)/el.clientWidth
    },frame)
    frames.push(fraction)
    if (process.env.SLATE_FRAMES) await page.screenshot({path:join(process.env.SLATE_FRAMES,id+'-'+String(frame).padStart(2,'0')+'.png')})
  }
  expect(frames[0]).toBeCloseTo(1)
  expect(frames[8]).toBeGreaterThan(.25)
  expect(frames[8]).toBeLessThan(.75)
  expect(frames[15]).toBeLessThan(.12)
  expect(frames.every((value,i)=>!i || value<frames[i-1])).toBe(true)
  await panel.evaluate(el=>el.getAnimations()[0].play())
  await expect(panel).toBeHidden()
}

test('quick chat expands inline below the toolbar and keeps the current route', async ({page,request}) => {
  await page.addInitScript({content:readFileSync(join(root,'connection.js'),'utf8')})
  const board=await json<{id:number}>(await request.post('/api/v1/boards',{data:{name:'Quick project',slug:'QUICKCHAT',template:'dev',locale:'en'}}))
  await page.goto('/b/'+board.id)
  const trigger=page.getByRole('button',{name:en.chat.boardShortcut})
  await trigger.click()
  const chat=page.getByRole('region',{name:en.chat.boardShortcut})
  await expect(chat.getByRole('textbox',{name:en.chat.prompt})).toBeFocused()
  await expect(chat.getByText('Quick project').first()).toBeVisible()
  await expect(page.getByRole('dialog')).toHaveCount(0)
  await expect(page).toHaveURL(new RegExp('/b/'+board.id+'$'))
  const toolbar=(await page.locator('.board-toolbar').boundingBox())!
  const panel=(await chat.boundingBox())!
  expect(panel.y).toBeCloseTo(toolbar.y+toolbar.height,0)
  expect(panel.width).toBeCloseTo(toolbar.width,0)
  const prompt=chat.getByRole('textbox',{name:en.chat.prompt})
  await prompt.fill('Draft for this project')
  await checkCollapse(page,'board-chat',()=>page.keyboard.press('Escape'))
  await expect(trigger).toBeFocused()
  await trigger.click()
  await expect(prompt).toHaveValue('Draft for this project')
  await expect(prompt).toBeFocused()
  await prompt.fill('Fixture quick background')
  const send=chat.getByRole('button',{name:en.chat.send})
  if ((await chat.getByRole('button',{name:en.chat.model,exact:true}).textContent())?.trim() === en.chat.chooseModel) {
    await send.click()
    await page.getByRole('combobox',{name:en.chat.tool,exact:true}).click()
    await page.getByRole('option',{name:'Codex',exact:true}).click()
    await page.getByRole('button',{name:'fixture-model',exact:true}).click()
    await page.keyboard.press('Escape')
  }
  await send.click()
  await expect(chat.getByText('Background turn started')).toBeVisible()
  await page.locator('[data-reveal="board-chat"]').click()
  await expect(chat).toBeHidden()
  // Hold the initial (stale) history response until the native turn completes.
  let stale = false
  let releaseSnapshot!: () => void
  const pendingSnapshot = new Promise<void>(resolve=>{ releaseSnapshot=resolve })
  await page.route(url=>url.searchParams.get('action')==='history',async route=>{
    const response=await route.fetch()
    stale=true
    await pendingSnapshot
    await route.fulfill({response})
  },{times:1})
  await page.getByRole('link',{name:en.nav.chat,exact:true}).click()
  await expect.poll(()=>stale).toBe(true)
  writeFileSync(join(root,'quick-continue'),'ok')
  const session=page.getByRole('button',{name:/Fixture quick background/})
  await expect(session).toBeVisible({timeout:15000})
  releaseSnapshot()
  await page.unrouteAll({behavior:"wait"})
  await session.click()
  await expect(page.getByText('Fixture native chat answer',{exact:true})).toBeVisible()
})

test('Git Graph auto-loads and finds older commits with highlighted literal matches', async ({page,request}) => {
  await page.addInitScript({content:readFileSync(join(root,'connection.js'),'utf8')})
  const repo=join(root,'history')
  execFileSync('git',['init','-q','-b','main',repo])
  const history=Array.from({length:405},(_,i)=>{
    const text=i===1||i===404 ? 'Fix [ui].' : 'Record '+i
    return 'commit refs/heads/main\ncommitter Tester <test@example.org> '+(1700000000+i)+' +0000\ndata '+text.length+'\n'+text+'\n\n'
  }).join('')
  execFileSync('git',['-C',repo,'fast-import','--quiet'],{input:history})
  const board=await json<{id:number}>(await request.post('/api/v1/boards',{data:{name:'History',slug:'HISTORY',template:'dev',locale:'en',project_path:repo}}))
  await page.goto('/b/'+board.id)
  const graph=page.getByRole('link',{name:'Git Graph · History'})
  const origin=(await graph.boundingBox())!
  await graph.click()
  await expect(page).toHaveURL(new RegExp('/b/'+board.id+'/git$'))
  const rows=page.locator('#project-graph tbody tr')
  await expect(rows).toHaveCount(200)
  await rows.last().scrollIntoViewIfNeeded()
  await expect(rows).toHaveCount(400)
  await page.keyboard.press('Control+f')
  const find=page.getByRole('textbox',{name:en.gitGraph.find})
  await expect(find).toBeFocused()
  await find.fill('[UI].')
  await expect(page.getByText('1 / 2',{exact:true})).toBeVisible()
  await find.press('Enter')
  await expect(rows).toHaveCount(405)
  const current=page.locator('tr[aria-current=true] mark')
  await expect(current).toHaveText('[ui].')
  await expect(current).toBeInViewport()
  await find.press('Shift+Enter')
  await expect(rows.first()).toHaveAttribute('aria-current','true')
  await find.fill('main')
  await expect(page.locator('[data-ref] mark')).toHaveText('main')
  await find.press('Escape')
  await expect(find).toBeHidden()
  await expect(page.locator('mark')).toHaveCount(0)
  const back=page.getByRole('button',{name:en.common.back,exact:true})
  expect(await back.boundingBox()).toEqual(origin)
  await checkCollapse(page,'project-graph',()=>back.click())
  await expect(page).toHaveURL(new RegExp('/b/'+board.id+'$'))
  await expect(page.locator('#project-graph')).toHaveCount(0)
})

test('Git Graph close button stays aligned below the sm breakpoint', async ({ page, request }) => {
  await page.addInitScript({ content: readFileSync(join(root, 'connection.js'), 'utf8') })
  await page.setViewportSize({ width: 600, height: 800 })
  const board = await json<{id:number}>(await request.post('/api/v1/boards', {
    data: { name: 'Narrow', slug: 'NARROW', template: 'dev', locale: 'en', project_path: join(root, 'project') },
  }))
  await page.goto('/b/' + board.id)
  const graph = page.getByRole('link', { name: 'Git Graph · Narrow' })
  await expect(graph).toBeVisible()
  const origin = await graph.boundingBox()
  await graph.click()
  const back = page.getByRole('button', { name: en.common.back, exact: true })
  await expect(back).toBeVisible()
  await expect.poll(() => back.boundingBox()).toEqual(origin)
})

test('project switches sync across desktop views without enabling global dispatch', async ({ page, request }) => {
  const board = await json<{id:number}>(await request.post('/api/v1/boards', {data:{
    name:'Project switch',slug:'SWITCH',project_path:join(root,'project'),template:'dev',locale:'en',
  }}))
  await page.goto('/')
  const project = page.getByRole('switch', {name: `Project switch · ${en.agents.methods.desktop}`, exact:true})
  await expect(project).toBeChecked()
  await project.click()
  await expect(project).not.toBeChecked()
  await page.goto('/agents')
  await expect(project).toBeEnabled()
  await expect(project).not.toBeChecked()
  await project.click()
  await expect(project).toBeChecked()
  await page.goto('/b/'+board.id+'/settings')
  await page.getByRole('tab', {name: en.settings.tabs.team}).click()
  const team = page.getByRole('tabpanel').getByRole('switch', {name:en.agents.methods.desktop})
  await expect(team).toBeChecked()
  await team.click()
  await expect(team).not.toBeChecked()
  await page.goto('/')
  await expect(project).toBeEnabled()
  await expect(project).not.toBeChecked()
  await expect(page.locator('#app-sidebar').getByRole('switch', {name:en.agents.methods.desktop})).not.toBeChecked()
})

test('collapsed dark macOS title bar matches the chat history pane', async ({ page }) => {
  await page.addInitScript(() => localStorage.setItem('slate.theme', 'dark'))
  await page.goto('/chat')
  await expect(page.locator('.chat-history')).toBeVisible()
  await page.evaluate(() => document.documentElement.setAttribute('data-slate-mac',''))
  const toggle = page.locator('.app-header [aria-controls="app-sidebar"]')
  if (await toggle.getAttribute('aria-expanded') === 'true') await toggle.click()
  await expect(page.locator('.app-header')).toHaveCSS('background-color', 'rgb(26, 27, 27)')
  await expect(page.locator('.chat-history')).toHaveCSS('background-color', 'rgb(26, 27, 27)')
})

test('chat composer stays below the message area and restores independent input drafts after reload', async ({page,request}) => {
  await page.addInitScript({content:readFileSync(join(root,'connection.js'),'utf8')})
  await page.route(url=>url.searchParams.get('action')==='skills',route=>route.fulfill({json:[{name:'design-review',description:'Review design',source:'agents'}]}))
  const first=await json<{id:number}>(await request.post('/api/v1/boards',{data:{name:'Draft A',slug:'DRAFTA',template:'dev',locale:'en'}}))
  const second=await json<{id:number}>(await request.post('/api/v1/boards',{data:{name:'Draft B',slug:'DRAFTB',template:'dev',locale:'en'}}))
  const openQuick=async (id:number)=>{
    await page.goto('/b/'+id)
    await page.getByRole('button',{name:en.chat.boardShortcut}).click()
    const panel=page.getByRole('region',{name:en.chat.boardShortcut})
    await expect(panel.getByRole('textbox',{name:en.chat.prompt})).toBeVisible()
    return panel
  }
  let panel=await openQuick(first.id)
  let prompt=panel.getByRole('textbox',{name:en.chat.prompt})
  const form=panel.locator('form').filter({has:page.getByRole('textbox',{name:en.chat.prompt})})
  await expect(form).toBeVisible()
  const panelBox=(await panel.boundingBox())!
  const formBox=(await form.boundingBox())!
  expect(panelBox.y+panelBox.height-formBox.y-formBox.height).toBeLessThan(65)
  await prompt.fill('/des')
  await expect(panel.getByRole('option',{name:/design-review/})).toBeVisible()
  const option=(await panel.getByRole('option',{name:/design-review/}).boundingBox())!
  expect(option.y).toBeGreaterThanOrEqual(panelBox.y)
  expect(option.y+option.height).toBeLessThan(formBox.y)
  await prompt.fill('Project A')
  panel=await openQuick(second.id)
  prompt=panel.getByRole('textbox',{name:en.chat.prompt})
  await expect(prompt).toHaveValue('')
  await prompt.fill('Project B')
  panel=await openQuick(first.id)
  await expect(panel.getByRole('textbox',{name:en.chat.prompt})).toHaveValue('Project A')
  await page.goto('/chat?board='+first.id)
  const global=page.getByRole('textbox',{name:en.chat.prompt})
  await expect(global).toHaveValue('')
  const globalForm=page.locator('form').filter({has:global})
  const globalBox=(await globalForm.boundingBox())!
  expect(page.viewportSize()!.height-globalBox.y-globalBox.height).toBeLessThan(100)
  await global.fill('Global chat draft')
  await page.goto('/chat?board='+second.id)
  await expect(global).toHaveValue('Global chat draft')
  await page.reload()
  await expect(global).toHaveValue('Global chat draft')
  await global.fill('')
  await page.reload()
  await expect(global).toHaveValue('')
  panel=await openQuick(second.id)
  await expect(panel.getByRole('textbox',{name:en.chat.prompt})).toHaveValue('Project B')
})

test('scrolling a long skill prompt keeps one visible text layer and the skill highlight aligned', async ({page,request}) => {
  await page.addInitScript({content:readFileSync(join(root,'connection.js'),'utf8')})
  await page.route(url=>url.searchParams.get('action')==='skills',route=>route.fulfill({json:[{name:'ask',description:'Ask a question',source:'agents'}]}))
  const board=await json<{id:number}>(await request.post('/api/v1/boards',{data:{name:'Scroll skill',slug:'SKILLSCR',template:'dev',locale:'en'}}))
  await page.goto('/chat?board='+board.id)
  const prompt=page.getByRole('textbox',{name:en.chat.prompt})
  await prompt.fill('/as')
  await page.getByRole('option',{name:/ask/}).click()
  const text='/ask 原型图参考\n'+Array.from({length:32},(_,i)=>'第'+i+'行 mixed URL https://example.invalid/long/path/for/wrapping').join('\n')
  await prompt.fill(text)
  const parent=prompt.locator('..')
  const token=parent.locator('[aria-hidden=true] span').filter({hasText:'/ask'})
  await expect(token).toHaveCount(1)
  // The native textarea is the only layer that draws glyphs, irrespective of scroll.
  await expect(token).toHaveCSS('color','rgba(0, 0, 0, 0)')
  expect(await prompt.evaluate(el=>getComputedStyle(el).color)).not.toBe('rgba(0, 0, 0, 0)')
  const offsets=async()=>prompt.evaluate(el=>{
    const area=el as HTMLTextAreaElement
    const track=area.parentElement!.querySelector('[aria-hidden=true] > div') as HTMLElement
    const matrix=new DOMMatrix(getComputedStyle(track).transform)
    return {textarea:area.scrollTop, mirror:matrix.m42, viewport:area.clientHeight, clip:track.parentElement!.clientHeight}
  })
  await prompt.evaluate(el=>{(el as HTMLTextAreaElement).scrollTop=100})
  await expect.poll(async()=>{const p=await offsets();return p.textarea>0 && Math.abs(p.mirror+p.textarea)<1 && p.clip===p.viewport}).toBe(true)
  await prompt.evaluate(el=>{(el as HTMLTextAreaElement).scrollTop=el.scrollHeight})
  await expect.poll(async()=>{const p=await offsets();return p.textarea>100 && Math.abs(p.mirror+p.textarea)<1}).toBe(true)
  await prompt.evaluate(el=>{(el as HTMLTextAreaElement).scrollTop=0})
  await expect.poll(async()=>{const p=await offsets();return p.textarea===0 && Math.abs(p.mirror)<1}).toBe(true)
  await expect(prompt).toHaveValue(text)
})
