import { expect, test, type APIRequestContext, type Page } from '@playwright/test'
import { en } from '../src/i18n/locales/en'

interface BoardDetail {
  id: number
  columns: { id: number; name: string; is_done: boolean }[]
}

interface CardRow {
  id: number
  column_id: number
  title: string
  position: number
}

interface EventPage {
  events: { type: string; card_id?: number }[]
}

/** 生成 2～10 位的看板标识，满足服务端的 slug 长度校验 */
function e2eSlug(): string {
  return `KE${Math.floor(Math.random() * 1_000_000)
    .toString()
    .padStart(6, '0')}`
}

/** 用 REST 建一块看板，返回前两个未完成列；服务由 e2e-board-server.mjs 启动，库在临时目录里 */
async function seedBoard(request: APIRequestContext) {
  const board = await request.post('/api/v1/boards', {
    data: { name: 'Keyboard E2E', slug: e2eSlug(), locale: 'en' },
  })
  expect(board.ok(), await board.text()).toBeTruthy()
  const detail = (await board.json()) as BoardDetail
  const open = detail.columns.filter((column) => !column.is_done)
  expect(open.length).toBeGreaterThanOrEqual(2)
  return { boardId: detail.id, colA: open[0]!.id, colB: open[1]!.id, done: detail.columns.find(c => c.is_done)!.id }
}

/** 在指定列创建一张任务卡 */
async function createCard(request: APIRequestContext, boardId: number, columnId: number, title: string) {
  const res = await request.post(`/api/v1/boards/${boardId}/cards`, { data: { title, column_id: columnId } })
  expect(res.ok()).toBeTruthy()
}

/**
 * 按一个键，再等界面稳定：dnd-kit 的键盘移动要等测量和重排完成才生效，
 * 紧接着按下一个键会被丢掉，真人操作的间隔足够长，测试要模拟这个间隔。
 */
async function press(page: Page, key: string) {
  await page.keyboard.press(key)
  await page.evaluate(() => new Promise<void>((done) => requestAnimationFrame(() => requestAnimationFrame(() => done()))))
  await page.waitForTimeout(150)
}

/** 读取看板快照里的全部任务，按列和位置排好 */
async function snapshotCards(request: APIRequestContext, boardId: number): Promise<CardRow[]> {
  const snap = await request.get(`/api/v1/boards/${boardId}/snapshot`)
  const cards = ((await snap.json()) as { cards: CardRow[] }).cards
  return cards.sort((a, b) => a.column_id - b.column_id || a.position - b.position)
}

/** 取某张任务在快照里的当前状态 */
async function cardNamed(request: APIRequestContext, boardId: number, title: string): Promise<CardRow> {
  const hit = (await snapshotCards(request, boardId)).find((card) => card.title === title)
  expect(hit, title).toBeTruthy()
  return hit!
}

/** 统计某张任务产生的指定类型事件个数 */
async function eventCount(request: APIRequestContext, boardId: number, cardId: number, type: string): Promise<number> {
  const res = await request.get(`/api/v1/boards/${boardId}/events?after=0&limit=200`)
  return ((await res.json()) as EventPage).events.filter((e) => e.type === type && e.card_id === cardId).length
}

/** 建 First、Second、Probe、Last 四张在左列、Right One、Right Two 两张在右列，并搜索 Probe。 */
async function seedSearchedBoard(page: Page, request: APIRequestContext) {
  const { boardId, colA, colB } = await seedBoard(request)
  for (const title of ['First', 'Second', 'Probe', 'Last']) await createCard(request, boardId, colA, title)
  for (const title of ['Right One', 'Right Two']) await createCard(request, boardId, colB, title)
  await page.goto(`/b/${boardId}`)
  const search = page.getByPlaceholder(en.search.placeholder)
  const searched = page.waitForResponse(
    (r) => r.url().includes('/cards?') && r.request().method() === 'GET' && r.ok(),
  )
  await search.fill('Probe')
  await searched
  await expect(page.getByRole('link', { name: /First/ })).toHaveCount(0)
  return { boardId, colA, colB, search }
}

/** 聚焦搜索结果里的 Probe，按一次空格拾起，等整块看板恢复且浮层就绪。 */
async function pickUpProbe(page: Page, search: ReturnType<Page['getByPlaceholder']>) {
  const probe = page.getByRole('link', { name: /Probe/ })
  await probe.focus()
  await press(page, 'Space')
  await expect(search).toHaveValue('')
  await expect(page.getByRole('link', { name: /First/ })).toBeVisible()
  await expect(probe).toHaveClass(/opacity-35/)
  await page.waitForFunction(() => document.body.querySelector('.shadow-float') !== null)
}

test.describe('搜索后用键盘拖动任务', () => {
  // 页面打开会查一次更新，服务端会去访问 GitHub；有新版本时弹窗会遮住看板并抢走焦点，让用例随机超时。
  // 这里固定回答"没有更新"，用例不再依赖外网和最新版本号。
  test.beforeEach(async ({ page }) => {
    await page.route('**/api/v1/update', (route) =>
      route.fulfill({
        json: { current: '0.0.1', latest: '', notes: '', url: '', has_update: false, can_apply: false },
      }),
    )
  })

  test('无搜索时键盘右移能跨列', async ({ page, request }) => {
    const { boardId, colA, colB } = await seedBoard(request)
    await createCard(request, boardId, colA, 'Solo')
    await createCard(request, boardId, colB, 'Target')
    await page.goto(`/b/${boardId}`)
    await page.getByRole('link', { name: /Solo/ }).focus()
    await press(page, 'Space')
    await press(page, 'ArrowRight')
    await press(page, 'Space')
    await expect.poll(async () => (await cardNamed(request, boardId, 'Solo')).column_id).toBe(colB)
  })

  test('搜索后空格、右方向键、空格：跨列落下并写入 card.moved，刷新后位置一致', async ({ page, request }) => {
    const { boardId, colB, search } = await seedSearchedBoard(page, request)
    const probeId = (await cardNamed(request, boardId, 'Probe')).id
    await pickUpProbe(page, search)
    await press(page, 'ArrowRight')
    await press(page, 'Space')
    await expect.poll(async () => (await cardNamed(request, boardId, 'Probe')).column_id).toBe(colB)
    expect(await eventCount(request, boardId, probeId, 'card.moved')).toBe(1)
    await page.reload()
    await expect(page.getByRole('link', { name: /Probe/ })).toBeVisible()
    expect((await cardNamed(request, boardId, 'Probe')).column_id).toBe(colB)
  })

  test('搜索后空格拾起再空格放下，没有方向键输入时位置不变且不写事件', async ({ page, request }) => {
    const { boardId, colA, search } = await seedSearchedBoard(page, request)
    const before = await snapshotCards(request, boardId)
    const probeId = (await cardNamed(request, boardId, 'Probe')).id
    await pickUpProbe(page, search)
    await press(page, 'Space')
    await expect(page.getByRole('link', { name: /Probe/ })).not.toHaveClass(/opacity-35/)
    const after = await snapshotCards(request, boardId)
    expect(after.map((c) => [c.title, c.column_id])).toEqual(before.map((c) => [c.title, c.column_id]))
    expect((await cardNamed(request, boardId, 'Probe')).column_id).toBe(colA)
    expect(await eventCount(request, boardId, probeId, 'card.reordered')).toBe(0)
    expect(await eventCount(request, boardId, probeId, 'card.moved')).toBe(0)
  })

  test('搜索后空格拾起，下方向键，空格：在原列内下移一位', async ({ page, request }) => {
    const { boardId, colA, search } = await seedSearchedBoard(page, request)
    await pickUpProbe(page, search)
    await press(page, 'ArrowDown')
    await press(page, 'Space')
    await expect
      .poll(async () => (await snapshotCards(request, boardId)).filter((c) => c.column_id === colA).map((c) => c.title))
      .toEqual(['First', 'Second', 'Last', 'Probe'])
  })

  test('右列任务按左方向键：落到左列，不在原列里乱排序', async ({ page, request }) => {
    const { boardId, colA, colB } = await seedBoard(request)
    await createCard(request, boardId, colA, 'Left One')
    for (const title of ['First', 'Second', 'Probe', 'Last']) await createCard(request, boardId, colB, title)
    await page.goto(`/b/${boardId}`)
    const probeId = (await cardNamed(request, boardId, 'Probe')).id
    await page.getByRole('link', { name: /Probe/ }).focus()
    await press(page, 'Space')
    await press(page, 'ArrowLeft')
    await press(page, 'Space')
    await expect.poll(async () => (await cardNamed(request, boardId, 'Probe')).column_id).toBe(colA)
    expect(await eventCount(request, boardId, probeId, 'card.moved')).toBe(1)
    expect(await eventCount(request, boardId, probeId, 'card.reordered')).toBe(0)
    const rest = (await snapshotCards(request, boardId)).filter((c) => c.column_id === colB).map((c) => c.title)
    expect(rest).toEqual(['First', 'Second', 'Last'])
  })

  test('最左列任务按左方向键：没有相邻列，位置不变且不写事件', async ({ page, request }) => {
    const { boardId, colA } = await seedBoard(request)
    for (const title of ['First', 'Second', 'Probe', 'Last']) await createCard(request, boardId, colA, title)
    await page.goto(`/b/${boardId}`)
    const probeId = (await cardNamed(request, boardId, 'Probe')).id
    await page.getByRole('link', { name: /Probe/ }).focus()
    await press(page, 'Space')
    await press(page, 'ArrowLeft')
    await press(page, 'Space')
    await expect(page.getByRole('link', { name: /Probe/ })).not.toHaveClass(/opacity-35/)
    const titles = (await snapshotCards(request, boardId)).filter((c) => c.column_id === colA).map((c) => c.title)
    expect(titles).toEqual(['First', 'Second', 'Probe', 'Last'])
    expect(await eventCount(request, boardId, probeId, 'card.reordered')).toBe(0)
    expect(await eventCount(request, boardId, probeId, 'card.moved')).toBe(0)
  })

  test('先右移再左移：任务回到原列，右列不留下它', async ({ page, request }) => {
    const { boardId, colA, colB } = await seedBoard(request)
    for (const title of ['First', 'Second', 'Probe', 'Last']) await createCard(request, boardId, colA, title)
    for (const title of ['Right One', 'Right Two']) await createCard(request, boardId, colB, title)
    await page.goto(`/b/${boardId}`)
    await page.getByRole('link', { name: /Probe/ }).focus()
    await press(page, 'Space')
    await press(page, 'ArrowRight')
    await press(page, 'ArrowLeft')
    await press(page, 'Space')
    await expect(page.getByRole('link', { name: /Probe/ })).not.toHaveClass(/opacity-35/)
    await expect.poll(async () => (await cardNamed(request, boardId, 'Probe')).column_id).toBe(colA)
    const cards = await snapshotCards(request, boardId)
    expect(cards.filter((c) => c.column_id === colB).map((c) => c.title)).toEqual(['Right One', 'Right Two'])
    expect(cards.filter((c) => c.column_id === colA).map((c) => c.title).sort()).toEqual(['First', 'Last', 'Probe', 'Second'])
  })

  test('右移进空列：任务落在右列，原列顺序不变', async ({ page, request }) => {
    const { boardId, colA, colB } = await seedBoard(request)
    for (const title of ['First', 'Second', 'Probe', 'Last']) await createCard(request, boardId, colA, title)
    await page.goto(`/b/${boardId}`)
    await page.getByRole('link', { name: /Probe/ }).focus()
    await press(page, 'Space')
    await press(page, 'ArrowRight')
    await press(page, 'Space')
    await expect.poll(async () => (await cardNamed(request, boardId, 'Probe')).column_id).toBe(colB)
    const titles = (await snapshotCards(request, boardId)).filter((c) => c.column_id === colA).map((c) => c.title)
    expect(titles).toEqual(['First', 'Second', 'Last'])
  })
})

// 在真实服务上保留确认人与原始依据，验证刷新后仍能撤销。
test('decision lifecycle', async ({page, request}, testInfo) => {
  const { boardId, colA } = await seedBoard(request)
  const card = await (await request.post(`/api/v1/boards/${boardId}/cards`, {data:{ title:'Draft settings', column_id:colA }})).json()
  const c = await (await request.post(`/api/v1/cards/${card.id}/comments`, {data:{body:'Preserve existing preferences'}})).json()
  await page.route('**/api/v1/update*', route => route.fulfill({ json: { has_update: false } }))
  await page.goto(`/b/${boardId}?card=${card.id}`)
  await page.getByText('Decisions · 0').click()
  await page.getByLabel('Source comment').selectOption(String(c.id))
  await page.getByLabel('Required changes').fill('Update the preferences guide')
  await page.getByRole('button',{name:'Confirm decision'}).click()
  await expect(page.getByRole('button',{name:'Resolve decision'})).toBeVisible()
  await page.reload()
  await page.getByRole('button',{name:'Resolve decision'}).click()
  await page.getByLabel('Evidence or reason for revocation').fill('Replaced by a separate guide')
  await page.screenshot({animations:'disabled',path:testInfo.outputPath('decision.png')})
  await page.getByRole('button',{name:'Revoke',exact:true}).click()
  await expect(page.getByText(/^Revoked ·/)).toBeVisible()
})

test('短标题保持一行，长标题在看板、详情和调整宽度后完整展示', async ({page,request}) => {
  await page.route('**/api/v1/update', route => route.fulfill({json:{has_update:false}}))
  const {boardId,colA}=await seedBoard(request)
  const title='验证长标题排版'.repeat(23)
  await createCard(request,boardId,colA,title)
  await page.goto(`/b/${boardId}`)
  const tile=page.getByRole('link',{name:/验证长标题排版/})
  const text=tile.getByText(title,{exact:true})
  await expect(text).toBeVisible()
  expect(await text.evaluate(el=>el.clientHeight / parseFloat(getComputedStyle(el).lineHeight))).toBeGreaterThan(3)
  await tile.click()
  const field=page.locator('#card-title')
  await expect(field).toHaveValue(title)
  for (const width of [1250,850]) {
    await page.setViewportSize({width,height:800})
    await expect.poll(()=>field.evaluate(el=>el.scrollHeight-el.clientHeight)).toBeLessThanOrEqual(1)
  }
  await field.fill('短标题')
  await expect.poll(()=>field.evaluate(el=>{
    const style=getComputedStyle(el)
    return Math.round((el.clientHeight-parseFloat(style.paddingTop)-parseFloat(style.paddingBottom))/parseFloat(style.lineHeight))
  })).toBe(1)
})

test('Markdown 图片在任务内预览，关闭预览保留原任务', async ({page,request}) => {
  await page.route('**/api/v1/update', route => route.fulfill({json:{has_update:false}}))
  const src='/api/v1/attachments/0123456789abcdef0123456789abcdef'
  await page.route('**'+src, route => route.fulfill({
    contentType:'image/svg+xml',
    body:'<svg xmlns="http://www.w3.org/2000/svg" width="320" height="180"><rect width="320" height="180" fill="blue"/></svg>',
  }))
  const {boardId,colA}=await seedBoard(request)
  const res=await request.post(`/api/v1/boards/${boardId}/cards`,{data:{
    column_id:colA,title:'Preview test',description:`![Example](${src})\n\n![Second](${src})`,
  }})
  expect(res.ok()).toBeTruthy()
  const {id}=await res.json()
  await page.goto(`/b/${boardId}?card=${id}`)
  const thumb=page.getByRole('button',{name:'Example'})
  await expect.poll(async () => {
    const box = await page.locator('[data-slot=dialog-content]').first().boundingBox()
    return box && [Math.round(box.x + box.width), box.y, box.height]
  }).toEqual([page.viewportSize()!.width, 0, page.viewportSize()!.height])
  const modal=page.getByRole('dialog',{name:'Example'})
  for (const method of ['escape','backdrop','close']) {
    await thumb.click()
    await expect(modal.getByRole('img')).toBeVisible()
    expect(page.context().pages()).toHaveLength(1)
    if(method==='escape') await page.keyboard.press('Escape')
    else if(method==='backdrop') await page.locator('[data-slot="image-overlay"]').click({position:{x:10,y:10}})
    else await modal.getByRole('button',{name:en.common.close}).click()
    await expect(modal, method).toHaveCount(0)
    await expect(thumb, method + ' should preserve the card at ' + page.url()).toBeVisible()
    await expect(page.locator('#card-title')).toHaveValue('Preview test')
  }
  await thumb.click()
  const zoom = modal.getByRole('button',{ name:en.delivery.resetZoom })
  await modal.getByRole('button',{name:en.delivery.zoomIn}).click()
  await expect(zoom).toHaveText('125%')
  await page.keyboard.press('ArrowRight')
  const second = page.getByRole('dialog', {name:'Second'})
  await expect(second.getByRole('img')).toBeVisible()
  await expect(second.getByRole('button',{name:en.delivery.resetZoom})).toHaveText('100%')
  await page.keyboard.press('ArrowLeft')
  await modal.getByRole('button',{name:en.delivery.nextImage}).click()
  await second.getByRole('button',{name:en.delivery.prevImage}).click()
  const box = await modal.getByRole('img').boundingBox()
  const x = box!.x + box!.width/2, y = box!.y + box!.height/2
  await page.mouse.move(x,y)
  await page.mouse.down()
  await page.mouse.move(x+40,y+25,{steps:4})
  await page.mouse.up()
  await expect.poll(async()=> (await modal.getByRole('img').boundingBox())!.x).toBeCloseTo(box!.x+40,0)
  await zoom.click()
  const session = await page.context().newCDPSession(page)
  await session.send('Emulation.setTouchEmulationEnabled', {enabled:true,maxTouchPoints:2})
  const fingers = (dx:number) => [{x:x-dx,y,id:1},{x:x+dx,y,id:2}]
  await session.send('Input.dispatchTouchEvent',{type:'touchStart',touchPoints:fingers(40)})
  await session.send('Input.dispatchTouchEvent',{type:'touchMove',touchPoints:fingers(80)})
  await session.send('Input.dispatchTouchEvent',{type:'touchEnd',touchPoints:[]})
  await expect(zoom).toHaveText('200%')
  await modal.getByRole('button',{name:en.delivery.zoomOut}).click()
  await expect(zoom).toHaveText('160%')
  await page.keyboard.press('Escape')
  await expect(page.locator('#card-title')).toHaveValue('Preview test')
})

test('项目拖动在侧栏和项目主页同步，刷新保留且不触发跳转', async ({ page, request }) => {
  const names = ['Order Alpha', 'Order Beta', 'Order Gamma']
  for (const name of names) {
    const result = await request.post('/api/v1/boards', { data: { name, slug: e2eSlug(), locale: 'en' } })
    expect(result.ok()).toBeTruthy()
  }
  await page.goto('/')
  const sidebar = page.locator('#app-sidebar a').filter({ hasText: /^Order / })
  const grid = page.locator('main h2').filter({ hasText: /^Order / })
  await expect(sidebar).toHaveText(names)
  await sidebar.last().dragTo(sidebar.first())
  await expect(grid).toHaveText(['Order Gamma', 'Order Alpha', 'Order Beta'])
  await page.reload()
  await expect(sidebar).toHaveText(['Order Gamma', 'Order Alpha', 'Order Beta'])
  // Earlier scenarios create enough projects to put the last row below the fold.
  // Scroll before pressing so both cards stay under the pointer during the drag.
  const cards = page.locator('main a').filter({ has: page.locator('h2', { hasText: /^Order / }) })
  await cards.last().scrollIntoViewIfNeeded()
  await expect(cards.first()).toBeInViewport()
  await cards.first().dragTo(cards.last())
  await expect(sidebar).toHaveText(names)
  await expect(page).toHaveURL(/\/$/)
})

test('拖动中窗口失焦会取消，恢复后可继续拖动',async({page,request})=>{
  const {boardId,colA}=await seedBoard(request)
  await createCard(request,boardId,colA,'Recover drag')
  await page.goto('/b/'+boardId)
  const link=page.locator('a[data-card-id]').filter({hasText:'Recover drag'})
  await expect(link).toBeVisible()
  const overlay=page.locator('.cursor-grabbing[aria-hidden=true]')
  for (const event of ['blur','pointercancel']) {
    const box=(await link.boundingBox())!
    await page.mouse.move(box.x+30,box.y+20)
    await page.mouse.down()
    await page.mouse.move(box.x+60,box.y+40,{steps:4})
    await expect(overlay).toBeVisible()
    await page.evaluate(event=>{
      if(event==='blur')window.dispatchEvent(new Event('blur'))
      else document.dispatchEvent(new PointerEvent('pointercancel'))
    },event)
    await expect(overlay).toHaveCount(0)
    await expect(link).toBeVisible()
    await page.mouse.up()
  }
})

test('桌面侧栏切换复用设置，关闭二级弹窗后仍能用 Esc 返回工作区', async ({page}) => {
  await page.route('**/api/v1/update*', route => route.fulfill({json:{has_update:false}}))
  await page.addInitScript(() => {
    window.slateNativeShell = true
    window.mygo = {
      on(name, callback) {
        const receive = (event: Event) => callback((event as CustomEvent).detail)
        window.addEventListener(name, receive)
        return () => window.removeEventListener(name, receive)
      },
      async call(_method, snapshot) {
        document.documentElement.dataset.nativeReady = String((snapshot as { ready: boolean }).ready)
      },
    }
  })
  const send = (kind: string, value: string) => page.evaluate(detail => {
    window.dispatchEvent(new CustomEvent('slate:native-action', {detail}))
  }, {kind, value})
  await page.goto('/')
  await expect(page.locator('html')).toHaveAttribute('data-native-ready', 'true')
  const panel = page.getByRole('dialog', {name:en.nav.settings})
  const general = panel.getByRole('tab', {name:en.preferences.general})
  await expect(page.locator('[data-slate-native-settings]')).toHaveCount(1)
  await expect(panel).toHaveCount(0)
  for (let i = 0; i < 2; i++) {
    await send('navigate', '/agents')
    await expect(page.getByRole('heading', {name:en.agents.title, exact:true})).toBeVisible()
    await send('navigate', '/chat')
    await expect(page.getByRole('heading', {name:en.chat.title})).toBeVisible()
    await send('settings', 'general')
    await expect(general).toBeFocused()
    await page.keyboard.press('Shift+Tab')
    await expect(panel.getByRole('button', {name:en.common.close})).toBeFocused()
    await page.keyboard.press('Tab')
    await expect(general).toBeFocused()
    await panel.getByRole('tab', {name:en.preferences.skills}).click()
    await panel.getByRole('button', {name:en.app.skills.new}).click()
    await expect(page.getByRole('dialog', {name:en.app.skills.new})).toBeVisible()
    await page.keyboard.press('Escape')
    await expect(page.locator('[data-slot=dialog-overlay]')).toHaveCount(1)
    await expect(panel).toBeVisible()
    await page.keyboard.press('Escape')
    await expect(panel).toHaveCount(0)
    await expect(page.locator('#main')).toBeFocused()
  }
})

test('Wails 3 反复打开设置并按 Esc，保留侧栏焦点且不累积面板或权限请求', async ({ page }) => {
  let reads = 0
  await page.route('**/api/v1/update*', route => route.fulfill({ json: { has_update: false } }))
  await page.route('**/test/network', route => {
    reads++
    return route.fulfill({ json: reads % 2 === 0 })
  })
  await page.goto('/')
  const button = page.locator('#app-sidebar').getByRole('button', { name: en.nav.settings, exact: true })
  await expect(button).toBeVisible()
  // The Wails webview can inject the desktop bridge after React's first render.
  await page.evaluate(() => {
    window.slateDesktopServer = { port: 7070, openPath: '', accessPath: '/test/network' }
    window.dispatchEvent(new Event('slate-desktop-server'))
  })
  const sheet = page.locator('[data-slate-native-settings]')
  await expect(sheet).toHaveCount(1)
  const dialog = page.getByRole('dialog', { name: en.nav.settings })
  for (let i = 1; i <= 30; i++) {
    await button.click()
    await expect(dialog).toBeVisible()
    const toggle = dialog.getByRole('switch', { name: en.preferences.allowNetwork })
    await expect(toggle).toBeEnabled()
    await expect(toggle).toBeChecked({ checked: i % 2 === 0 })
    await page.keyboard.press('Escape')
    await expect(button).toBeFocused()
    await expect(dialog).toHaveCount(0)
    expect(reads).toBe(i)
  }
  await expect(sheet).toHaveCount(1)
  await expect(page.locator('[data-slot=dialog-overlay]')).toHaveCount(1)
})

test('交付列排序刷新后仍生效，详情只切换同列任务且侧栏保持展开', async ({ page, request }) => {
  await page.route('**/api/v1/update', route => route.fulfill({ json: { has_update: false } }))
  const { boardId, colA, done } = await seedBoard(request)
  await createCard(request, boardId, done, 'Delivery A')
  await createCard(request, boardId, colA, 'Other status')
  await createCard(request, boardId, done, 'Delivery B')
  const deliveries = async () => (await snapshotCards(request, boardId)).filter(c => c.column_id === done)
  const [first, second] = await deliveries()
  await page.goto(`/b/${boardId}`)
  await page.getByRole('button', { name: /^Expand .*2 tasks/ }).click()
  const tile = (id: number) => page.locator(`[data-card-id="${id}"]`)
  await tile(first!.id).focus()
  await press(page, 'Space')
  await press(page, 'ArrowDown')
  await press(page, 'Space')
  await expect.poll(async () => (await deliveries())[0]?.id).toBe(second!.id)
  await page.reload()
  const sidebar = page.locator('#app-sidebar')
  await expect(sidebar).toBeVisible()
  const bounds = await sidebar.boundingBox()
  await tile(second!.id).click()
  const prev = page.getByRole('button', { name: en.card.previousCard })
  const next = page.getByRole('button', { name: en.card.nextCard })
  await expect(prev).toBeDisabled()
  await expect(sidebar).toHaveCSS('transform', 'none')
  expect(await sidebar.boundingBox()).toEqual(bounds)
  const dialog = page.getByRole('dialog')
  const width = () => dialog.evaluate(node => node.clientWidth)
  const deliveryWidth = await width()
  await page.keyboard.press('ArrowRight')
  await expect(page).toHaveURL(new RegExp('card=' + first!.id + '$'))
  await expect(next).toBeDisabled()
  await page.keyboard.press('ArrowLeft')
  await expect(page).toHaveURL(new RegExp('card=' + second!.id + '$'))
  await expect(prev).toBeDisabled()
  await page.keyboard.press('Escape')
  await page.getByRole('link', { name: /Other status/ }).click()
  await expect(next).toBeDisabled()
  expect(await width()).toBe(deliveryWidth)
})

// 真实请求验证等待秒数，独立服务没有桌面调度器，仅模拟本机 Git 预检结果。
test('review queue preflight', async ({ page, request }, info) => {
  const { boardId } = await seedBoard(request)
  const board = await (await request.get(`/api/v1/boards/${boardId}`)).json() as BoardDetail
  const review = board.columns.filter(c => !c.is_done).at(-1)!
  await createCard(request, boardId, review.id, 'Update validation rules')
  await page.route('**/api/v1/update*', route => route.fulfill({ json: { has_update: false } }))
  await page.route(`**/boards/${boardId}/dispatch-status`, async route => {
    const report = await (await route.fetch()).json()
    expect(report.queue[0].wait_seconds).toBeGreaterThanOrEqual(0)
    report.desktop = 'online'
    report.queue[0].risk = { state: 'conflict', target: 'ab3210', shared_paths: ['docs/changes.md'] }
    await route.fulfill({ json: report })
  })
  await page.goto(`/b/${boardId}`)
  await page.getByRole('button', { name: en.common.more, exact: true }).first().click()
  await page.getByRole('menuitem', { name: en.dispatchPanel.title }).click()
  const panel = page.getByRole('dialog', { name: en.dispatchPanel.title })
  await expect(panel.getByText(/Waiting for review/)).toBeVisible()
  await expect(panel.getByText(/Merge conflict/)).toBeVisible()
  await panel.evaluate(node => Promise.all(node.getAnimations().map(a => a.finished)))
  await panel.screenshot({ path: info.outputPath('queue.png') })
})

// 真实建卡与交接后，从原卡跳到后续卡，验证双向关联无需改动原卡。
test('delivery scope and follow-up navigation', async ({ page, request }) => {
  const { boardId } = await seedBoard(request)
  const board = await (await request.get(`/api/v1/boards/${boardId}`)).json() as BoardDetail
  const review = board.columns.filter(c => !c.is_done).at(-1)!
  const endpoint = `/api/v1/boards/${boardId}/cards`
  const origin = await (await request.post(endpoint, { data: { title: 'Save draft', column_id: review.id } })).json()
  const result = await request.post(`/api/v1/cards/${origin.id}/finish`, { data: {
    summary: 'Draft saved', delivery_scope: { kind: 'limited', unverified: [{ item: 'Offline synchronization', owner: 'Client team' }] },
  } })
  expect(result.ok(), await result.text()).toBeTruthy()
  const follow = await request.post(endpoint, { data: { title: 'Offline sync', delivery_scope: { follow_up_of: [origin.id] } } })
  expect(follow.ok(), await follow.text()).toBeTruthy()
  // 隔离在线版本提示，避免更新弹窗抢占验收抽屉和卡片的焦点。
  await page.route('**/api/v1/update*', route => route.fulfill({ json: { has_update: false } }))
  // 从未筛选的项目概览进入原卡，确认未验项有可定位的归属。
  await page.goto(`/b/${boardId}`)
  await page.getByRole('button', { name: en.common.more, exact: true }).first().click()
  await page.getByRole('menuitem', { name: en.overview.title }).click()
  const overview = page.getByRole('dialog', { name: en.overview.title })
  await expect(overview.getByText('Offline synchronization · Client team')).toBeVisible()
  await expect(overview.getByRole('link', { name: /Offline sync$/ })).toBeVisible()
  // 等抽屉滑入完成，避免指针在运动中落到下层看板。
  await overview.evaluate(node => Promise.all(node.getAnimations().map(a => a.finished)))
  await overview.getByRole('link', { name: /Save draft/ }).click()
  await expect(page).toHaveURL(new RegExp('card=' + origin.id + '$'))
  const dialog = page.getByRole('dialog')
  await expect(dialog.getByText(en.scope.limited)).toBeVisible()
  await expect(dialog.getByText('Client team')).toBeVisible()
  const section = dialog.locator('section').filter({ hasText: 'Offline synchronization' })
  await expect(section.getByText('0 / 1')).toBeVisible()
  await section.getByText('#2').click()
  await expect(dialog.getByText(en.scope.follow_up_of)).toBeVisible()
})

// 使用真实接口验证旧卡默认值、类型选择及刷新后的持久化。
test('evidence type selection', async ({ page, request }, testInfo) => {
  const { boardId, colA } = await seedBoard(request)
  const response = await request.post(`/api/v1/boards/${boardId}/cards`, { data: { title: 'Check saved settings', column_id: colA } })
  const card = await response.json()
  expect(card.evidence_type).toBe('auto')
  await page.route('**/api/v1/update*', route => route.fulfill({ json: { has_update: false } }))
  await page.goto(`/b/${boardId}?card=${card.id}`)
  await page.getByRole('button', { name: 'Evidence · Automatic' }).click()
  const saved = page.waitForResponse(r => r.url().endsWith('/cards/' + card.id) && r.request().method() !== 'GET')
  await page.getByRole('radio', { name: /^Backend/ }).click()
  expect((await saved).ok()).toBeTruthy()
  await page.reload()
  await page.getByRole('button', { name: 'Evidence · Backend' }).click()
  await expect(page.getByRole('radio', { checked: true })).toHaveText(/Backend/)
  await page.screenshot({ animations: 'disabled', path: testInfo.outputPath('evidence.png') })
})

// 真实空闲服务尚无心跳；检查独立的领取资格与列表跳转。
test('dispatch status panel', async ({ page, request }, info) => {
  const { boardId, colB } = await seedBoard(request)
  const endpoint = `/api/v1/boards/${boardId}/cards`
  const origin = await (await request.post(endpoint, { data: { title: 'Save draft', column_id: colB } })).json()
  await request.post(endpoint, { data: { title: 'Review wording', column_id: colB, human_only: true } })
  await request.post(endpoint, { data: { title: 'Notify team', column_id: colB, waits_on: [origin.id] } })
  await page.route('**/api/v1/update*', route => route.fulfill({ json: { has_update: false } }))
  await page.goto(`/b/${boardId}`)
  await page.getByRole('button', { name: en.common.more, exact: true }).first().click()
  await page.getByRole('menuitem', { name: en.dispatchPanel.title }).click()
  const panel = page.getByRole('dialog', { name: en.dispatchPanel.title })
  await expect(panel.getByText('1 / 3')).toBeVisible()
  await expect(panel.getByText(en.dispatchPanel.human)).toBeVisible()
  await expect(panel.getByText(en.dispatchPanel.waiting)).toBeVisible()
  await panel.evaluate(node => Promise.all(node.getAnimations().map(a => a.finished)))
  await panel.screenshot({ path: info.outputPath('dispatch.png') })
  await panel.getByRole('link', { name: /Save draft/ }).click()
  await expect(page).toHaveURL(new RegExp('card=' + origin.id + '$'))
})

// 使用真实新旧交付记录检查全缺失、部分缺失和详情，不从空数据推断无风险。
test('missing delivery scope remains unknown', async ({ page, request }, testInfo) => {
  const { boardId } = await seedBoard(request)
  const board = await (await request.get(`/api/v1/boards/${boardId}`)).json() as BoardDetail
  const review = board.columns.filter(c => !c.is_done).at(-1)!
  await page.route('**/api/v1/update*', route => route.fulfill({ json: { has_update: false } }))
  for (const full of [false, true]) {
    const card = await (await request.post(`/api/v1/boards/${boardId}/cards`, { data: {
      title: full ? 'New task' : 'Legacy task', column_id: review.id,
    } })).json()
    const result = await request.post(`/api/v1/cards/${card.id}/finish`, { data: {
      summary: 'Saved', delivery_scope: full ? { kind: 'full' } : undefined,
    } })
    expect(result.ok(), await result.text()).toBeTruthy()
    await page.goto(`/b/${boardId}?card=${card.id}`)
    await expect(page.getByText(full ? en.overview.clear : en.overview.missing)).toBeVisible()
    await page.goto(`/b/${boardId}`)
    await page.getByRole('button', { name: en.common.more, exact: true }).first().click()
    await page.getByRole('menuitem', { name: en.overview.title }).click()
    const dialog = page.getByRole('dialog', { name: en.overview.title })
    await expect(dialog.getByText(full ? en.overview.partial : en.overview.missing)).toBeVisible()
    await expect(dialog.getByText(en.overview.clear)).toHaveCount(0)
    await dialog.screenshot({ animations: 'disabled', path: testInfo.outputPath(full ? 'partial.png' : 'missing.png') })
  }
})

// 退回按实际移列计数，查看分类后可以直接打开原卡。
test('review returns by round', async ({ page, request }, info) => {
  const { boardId } = await seedBoard(request)
  const board = await (await request.get(`/api/v1/boards/${boardId}`)).json() as BoardDetail
  const active = board.columns.filter(c => !c.is_done)
  const card = await (await request.post(`/api/v1/boards/${boardId}/cards`, { data: { title: 'Check draft', column_id: active.at(-1)!.id } })).json()
  const move = await request.post(`/api/v1/cards/${card.id}/move`, { data: { column_id: active.at(-2)!.id, return_reason: 'defect' } })
  expect(move.ok(), await move.text()).toBeTruthy()
  await page.route('**/api/v1/update*', route => route.fulfill({ json: { has_update: false } }))
  await page.goto(`/b/${boardId}`)
  await page.getByRole('button', { name: en.common.more, exact: true }).first().click()
  await page.getByRole('menuitem', { name: en.overview.title }).click()
  const panel = page.getByRole('dialog', { name: en.overview.title })
  await panel.getByText('Business defect · 1').click()
  const link = panel.getByRole('link', { name: /Check draft/ })
  await expect(link).toBeVisible()
  await panel.evaluate(node => Promise.all(node.getAnimations().map(a => a.finished)))
  await panel.screenshot({ path: info.outputPath('returns.png') })
  await link.click()
  await expect(page).toHaveURL(new RegExp('card=' + card.id + '$'))
})

test('task dock pushes the board, allows switching cards and controls, and restores layout', async ({page, request}, testInfo) => {
  await page.route('**/api/v1/update', route => route.fulfill({json:{current:'0.0.1',latest:'',notes:'',url:'',has_update:false,can_apply:false}}))
  await page.setViewportSize({width:1440,height:900})
  const {boardId,colA,colB}=await seedBoard(request)
  await createCard(request,boardId,colA,'Dock first')
  await createCard(request,boardId,colA,'Dock second')
  await createCard(request,boardId,colB,'Dock right')
  await page.goto('/b/'+boardId)
  const board=page.locator('.board-pane')
  const dock=page.locator('[data-card-dock]')
  const first=page.getByRole('link',{name:/Dock first/})
  await expect(first).toBeVisible()
  const full=await board.evaluate(el=>el.clientWidth)
  await page.screenshot({path:testInfo.outputPath('before.png')})
  await first.click()
  await expect(dock.getByRole('textbox',{name:en.card.field.title})).toHaveValue('Dock first')
  await expect.poll(async()=>board.evaluate(el=>el.clientWidth)).toBeLessThan(full-400)
  await expect.poll(async()=>board.evaluate(el=>el.clientWidth)).toBeGreaterThanOrEqual(280)
  await expect(page.locator('[data-slot="dialog-overlay"]')).toHaveCount(0)
  await expect(dock).toHaveAttribute('data-state','open')
  await dock.evaluate(async el=>{await Promise.all(el.getAnimations().map(a=>a.finished))})
  await page.screenshot({path:testInfo.outputPath('docked.png')})
  await expect.poll(async()=>Math.abs(await board.evaluate(el=>el.getBoundingClientRect().right-el.nextElementSibling!.getBoundingClientRect().left))).toBeLessThanOrEqual(1)
  await page.getByRole('link',{name:/Dock second/}).click()
  await expect(dock.getByRole('textbox',{name:en.card.field.title})).toHaveValue('Dock second')
  const search=page.getByPlaceholder(en.search.placeholder)
  await search.fill('Dock right')
  await expect(search).toBeFocused()
  await expect(dock.getByRole('textbox',{name:en.card.field.title})).toHaveValue('Dock second')
  await search.fill('')
  await page.getByRole('button',{name:en.board.viewList}).click()
  await expect(dock).toBeVisible()
  await page.getByRole('button',{name:en.board.viewBoard}).click()
  await expect(dock).toBeVisible()
  const resize=dock.getByRole('separator')
  const before=await dock.evaluate(el=>el.clientWidth)
  await resize.press('ArrowRight')
  await expect.poll(async()=>dock.evaluate(el=>el.clientWidth)).toBe(before-16)
  await resize.dblclick()
  await expect.poll(async()=>dock.evaluate(el=>el.clientWidth)).toBe(before)
  await dock.getByRole('button',{name:en.common.close,exact:true}).click()
  await expect(dock).toHaveCount(0)
  await expect.poll(async()=>board.evaluate(el=>el.clientWidth)).toBe(full)
  await first.click()
  await expect(dock).toBeVisible()
  await page.setViewportSize({width:390,height:844})
  await expect.poll(async()=>Math.abs(await dock.evaluate(el=>el.offsetWidth-el.parentElement!.clientWidth))).toBeLessThanOrEqual(1)
  await expect(resize).toBeHidden()
  await page.getByRole('button',{name:en.nav.collapseSidebar}).click()
  await page.screenshot({path:testInfo.outputPath('mobile.png')})
  await dock.getByRole('button',{name:en.common.close,exact:true}).click()
  await expect(dock).toHaveCount(0)
  await expect(first).toBeVisible()
})
