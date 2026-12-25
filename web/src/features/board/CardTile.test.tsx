import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { Route, Routes, useLocation } from 'react-router-dom'
import { en } from '@/i18n/locales/en'
import { SEARCH_LIMIT } from '@/lib/limits'
import { installFakeApi, type FakeCall, type FakeHandler } from '@/test/fakeApi'
import { makeCard, makeSnapshot } from '@/test/factories'
import { renderApp } from '@/test/renderApp'
import { installFakeEventSource } from '@/test/fakeEventSource'
import BoardPage from './BoardPage'
import { TileBody } from './CardTile'

it.each([
  [{ done: true }, true],
  [{ done: true, delivery_approved: true }, false],
  [{ done: true, archived_at: '2026-12-15T00:00:00Z' }, false],
  [{ done: false, pending_acceptance: true }, true],
  [{ done: false }, false],
] as const)('审核标签按交付状态显示 %j', (state, visible) => {
  renderApp(<TileBody card={makeCard({ id: 1, ...state })} />)
  expect(!!screen.queryByText(en.delivery.reviewAction)).toBe(visible)
})

const alpha = makeCard({ id: 1, title: 'Alpha', column_id: 1 })
const snapshot = makeSnapshot({
  name: '测试看板',
  cards: [alpha, makeCard({ id: 2, title: 'Beta', column_id: 2 })],
})

/** 把当前地址写到页面上，测试靠它判断有没有在应用内跳转 */
function LocationProbe() {
  const { pathname, search } = useLocation()
  return <output data-testid="location">{pathname + search}</output>
}

/** 弹窗要读任务详情，给一份最小的 */
const cardDetail = (cardId: number) => ({ ...makeCard({ id: cardId, title: cardId === 1 ? 'Alpha' : 'Beta' }), dependencies: [], comments: [] })

// 渲染看板和地址探针；弹窗打开时要读任务详情，所以一并给假接口
const renderBoard = (route = '/b/1', extraRoutes: Record<string, FakeHandler> = {}) => {
  installFakeApi({
    'GET /api/v1/boards/:id/snapshot': snapshot,
    'GET /api/v1/cards/:id': (call: FakeCall) => ({ body: cardDetail(Number(call.path.split('/').pop())) }),
    ...extraRoutes,
  })
  return renderApp(
    <Routes>
      <Route
        path="/b/:boardId"
        element={
          <>
            <BoardPage />
            <LocationProbe />
          </>
        }
      />
    </Routes>,
    { route },
  )
}

/** 记下点击的默认行为是否已取消；拖拽时在捕获阶段记录，避免 jsdom 触发未实现的整页跳转。 */
function recordClickDefaults(capture = false) {
  const seen: boolean[] = []
  const onClick = (e: MouseEvent) => {
    seen.push(e.defaultPrevented)
    e.preventDefault()
  }
  document.addEventListener('click', onClick, capture)
  return { seen, stop: () => document.removeEventListener('click', onClick, capture) }
}

describe('CardTile 是指向任务的链接', () => {
  beforeEach(() => installFakeEventSource())
  afterEach(() => localStorage.clear())

  it('仅待审核临时展开交付列，隐藏已审核和普通任务，关闭后恢复', async () => {
    renderBoard('/b/1', {
      'GET /api/v1/boards/:id/snapshot': makeSnapshot({ cards: [
        alpha,
        makeCard({ id: 10, column_id: 3, position: 1, done: true, title: 'Awaiting later review' }),
        makeCard({ id: 2, column_id: 3, done: true, title: 'Awaiting acceptance' }),
        makeCard({ id: 3, column_id: 3, done: true, delivery_approved: true, title: 'Accepted delivery' }),
      ] }),
    })
    await userEvent.click(await screen.findByRole('button', { name: en.filter.button }))
    const toggle = await screen.findByRole('button', { name: en.card.reviewOnly })
    expect(screen.queryByText('Awaiting acceptance')).toBeNull()
    await userEvent.click(toggle)
    expect(toggle).toHaveAttribute('aria-pressed', 'true')
    expect(screen.getByText('Awaiting acceptance')).toBeVisible()
    expect(screen.getAllByText(/^Awaiting /).map(node => node.textContent)).toEqual([
      'Awaiting acceptance', 'Awaiting later review',
    ])
    expect(screen.queryByText('Accepted delivery')).toBeNull()
    expect(screen.queryByText('Alpha')).toBeNull()
    await userEvent.click(toggle)
    expect(screen.getByText('Alpha')).toBeVisible()
    expect(screen.queryByText('Awaiting acceptance')).toBeNull()
  })

  it('长按筛选仅显示待审核，再次长按清空且不弹出菜单', async () => {
    renderBoard()
    const button = await screen.findByRole('button', { name: en.filter.button })
    vi.useFakeTimers()
    try {
      const hold = () => {
        fireEvent.pointerDown(button, { button: 0, isPrimary: true })
        act(() => vi.advanceTimersByTime(550))
        fireEvent.pointerUp(button)
        fireEvent.click(button, { detail: 1 })
        expect(button).toHaveAttribute('aria-expanded', 'false')
      }
      hold()
      expect(screen.queryByText('Alpha')).toBeNull()
      hold()
      expect(screen.getByText('Alpha')).toBeInTheDocument()
    } finally {
      vi.useRealTimers()
    }
  })

  it('每张磁贴是 ?card= 链接：沿用地址里的其他参数，且不会被浏览器原生拖走', async () => {
    renderBoard('/b/1?x=1')
    const link = await screen.findByRole('link', { name: '#1 Alpha' })
    expect(link).toHaveAttribute('href', '/b/1?x=1&card=1')
    expect(link).toHaveAttribute('draggable', 'false')
    expect(screen.getByRole('link', { name: '#2 Beta' })).toHaveAttribute('href', '/b/1?x=1&card=2')
  })

  it('编号和领取者同列靠左，未读角标放在该行最右', async () => {
    renderBoard('/b/1', {
      'GET /api/v1/boards/:id/snapshot': makeSnapshot({
        cards: [makeCard({ id: 1, title: 'Alpha', column_id: 1, claim_active: true, claimed_by: 'Orion', unread_count: 4 })],
      }),
    })

    const unread = await screen.findByLabelText('4 unread updates')
    const number = screen.getByText('#1')
    const holder = screen.getByText('Held by Orion')
    expect(number.parentElement).toContainElement(holder)
    expect(number.parentElement?.parentElement?.lastElementChild).toBe(unread)
  })

  it('同行澄清显示独立状态，不冒充普通领取者', async () => {
    renderBoard('/b/1', {'GET /api/v1/boards/:id/snapshot': makeSnapshot({cards: [
      makeCard({id:1,title:'Alpha',column_id:1,claim_active:false,peer_lane:{phase:'dev'}}),
      makeCard({id:2,title:'Beta',column_id:1,claim_active:false,peer_lane:{phase:'review',blocked:'retry exhausted'}}),
      makeCard({id:3,title:'Gamma',column_id:1,claim_active:false,peer_lane:{phase:'review',cancelled:true}}),
    ]})})
    expect(await screen.findByText('Developer clarification')).toBeInTheDocument()
    expect(screen.getByText('Clarification paused')).toHaveAttribute('title','retry exhausted')
    expect(screen.getByText('Stopping clarification')).toBeInTheDocument()
    expect(screen.queryByText(/Held by/)).not.toBeInTheDocument()
  })

  it('本地分支在磁贴上展示只读合并状态及提交', async () => {
    renderBoard('/b/1', {
      'GET /api/v1/boards/:id/snapshot': makeSnapshot({
        cards: [
          { ...alpha, key: 'SLATE-1', branch: 'slate/slate-1-alpha', merged_commits: ['abc123', 'def456'] },
          makeCard({ id: 2, title: 'Beta', key: 'SLATE-2', branch: 'slate/slate-2-beta' }),
          makeCard({ id: 3, title: 'Gamma', key: 'SLATE-3', branch: 'fix/gamma' }),
        ],
      }),
    })
    expect(await screen.findByText(en.card.field.merged)).toHaveAttribute('title', 'Merged · abc123, def456')
    expect(screen.getAllByText(en.card.field.mergePending)).toHaveLength(1)
  })

  it('地址里已有 card 时只替换它', async () => {
    renderBoard('/b/1?card=2')
    const link = await screen.findByRole('link', { name: '#1 Alpha' })
    expect(link).toHaveAttribute('href', '/b/1?card=1')
  })

  it('每张磁贴只有一个 Tab 停靠点，里面没有嵌套的可聚焦元素', async () => {
    renderBoard()
    const link = await screen.findByRole('link', { name: '#1 Alpha' })
    expect(link).toHaveAttribute('tabindex', '0')
    expect(link.querySelectorAll('a, button, input, select, textarea, [tabindex]')).toHaveLength(0)
  })

  it('左键点击在应用内打开弹窗，并拦截浏览器的整页跳转', async () => {
    const clicks = recordClickDefaults()
    const user = userEvent.setup()
    renderBoard()
    await user.click(await screen.findByRole('link', { name: '#1 Alpha' }))
    clicks.stop()
    expect(await screen.findByRole('dialog')).toBeInTheDocument()
    expect(screen.getByTestId('location')).toHaveTextContent('/b/1?card=1')
    expect(clicks.seen).toEqual([true])
  })

  it('Ctrl 或 Cmd 加点击不拦截，交给浏览器在新标签页打开', async () => {
    for (const key of ['Control', 'Meta']) {
      const clicks = recordClickDefaults()
      const user = userEvent.setup()
      const { unmount } = renderBoard()
      const link = await screen.findByRole('link', { name: '#1 Alpha' })
      await user.keyboard(`{${key}>}`)
      await user.click(link)
      await user.keyboard(`{/${key}}`)
      clicks.stop()
      expect(clicks.seen, key).toEqual([false])
      expect(screen.getByTestId('location')).toHaveTextContent(/^\/b\/1$/)
      expect(screen.queryByRole('dialog')).toBeNull()
      unmount()
    }
  })

  it('回车打开任务', async () => {
    const user = userEvent.setup()
    renderBoard()
    const link = await screen.findByRole('link', { name: '#1 Alpha' })
    link.focus()
    await user.keyboard('{Enter}')
    expect(await screen.findByRole('dialog')).toBeInTheDocument()
    expect(screen.getByTestId('location')).toHaveTextContent('/b/1?card=1')
  })

  it('空格拾起磁贴做键盘拖拽，拖拽中按回车也不会打开任务', async () => {
    const user = userEvent.setup()
    renderBoard()
    const link = await screen.findByRole('link', { name: '#1 Alpha' })
    link.focus()
    await user.keyboard(' ')
    expect(screen.getByTestId('location')).toHaveTextContent(/^\/b\/1$/)
    await user.keyboard('{Enter}')
    expect(screen.getByTestId('location')).toHaveTextContent(/^\/b\/1$/)
    expect(screen.queryByRole('dialog')).toBeNull()
    await user.keyboard('{Escape}')
  })

  it('搜索中普通点击仍能打开任务，也不对读屏标成不可用', async () => {
    const user = userEvent.setup()
    renderBoard('/b/1', {
      'GET /api/v1/boards/:id/cards': { cards: [alpha], total: 1, truncated: false },
    })
    await screen.findByText('Beta')
    await user.type(screen.getByPlaceholderText(en.search.placeholder), 'alpha')
    await waitFor(() => expect(screen.queryByText('Beta')).toBeNull(), { timeout: 3000 })
    expect(screen.queryByText(en.board.dragDisabledFilters)).toBeNull()
    const link = screen.getByRole('link', { name: '#1 Alpha' })
    expect(link).not.toHaveAttribute('aria-disabled')
    await user.click(link)
    expect(await screen.findByRole('dialog')).toBeInTheDocument()
    expect(screen.getByTestId('location')).toHaveTextContent('/b/1?card=1')
    expect(screen.getByPlaceholderText(en.search.placeholder)).toHaveValue('alpha')
  })

  it('搜索结果进入键盘拖拽时立即清空搜索，取消后保留完整列表', async () => {
    const user = userEvent.setup()
    renderBoard('/b/1', {
      'GET /api/v1/boards/:id/cards': { cards: [alpha], total: SEARCH_LIMIT + 1, truncated: true },
    })
    await screen.findByText('Beta')
    const input = screen.getByPlaceholderText(en.search.placeholder)
    await user.type(input, 'alpha')
    await waitFor(() => expect(screen.queryByText('Beta')).toBeNull())
    const truncated = en.search.truncated.replace('{{limit}}', String(SEARCH_LIMIT))
    expect(await screen.findByText(truncated)).toBeInTheDocument()
    const link = screen.getByRole('link', { name: '#1 Alpha' })
    link.focus()
    await user.keyboard(' ')
    expect(input).toHaveValue('')
    expect(screen.getByText('Beta')).toBeInTheDocument()
    expect(screen.queryByText(truncated)).toBeNull()
    await user.keyboard('{Escape}')
    expect(input).toHaveValue('')
    expect(screen.getByRole('link', { name: '#1 Alpha' })).toBeInTheDocument()
    expect(screen.getByRole('link', { name: '#2 Beta' })).toBeInTheDocument()
  })

  it('鼠标移动达到拖拽阈值才清空搜索，取消拖拽时仍显示完整列表', async () => {
    const user = userEvent.setup()
    renderBoard('/b/1', {
      'GET /api/v1/boards/:id/cards': { cards: [alpha], total: 1, truncated: false },
    })
    await screen.findByText('Beta')
    const input = screen.getByPlaceholderText(en.search.placeholder)
    await user.type(input, 'alpha')
    await waitFor(() => expect(screen.queryByText('Beta')).toBeNull())
    const link = screen.getByRole('link', { name: '#1 Alpha' })

    await user.pointer({ keys: '[MouseLeft>]', target: link, coords: { clientX: 10, clientY: 10 } })
    expect(input).toHaveValue('alpha')
    await user.pointer({ target: link, coords: { clientX: 13, clientY: 10 } })
    expect(input).toHaveValue('alpha')
    await user.pointer({ target: link, coords: { clientX: 20, clientY: 10 } })
    expect(input).toHaveValue('')
    expect(screen.getByRole('link', { name: '#2 Beta' })).toBeInTheDocument()

    const clicks = recordClickDefaults(true)
    try {
      await user.keyboard('{Escape}')
      await user.pointer({ keys: '[/MouseLeft]', target: link })
      expect(clicks.seen).toEqual([true])
    } finally {
      clicks.stop()
    }
    expect(input).toHaveValue('')
    expect(screen.getByRole('link', { name: '#1 Alpha' })).toBeInTheDocument()
    expect(screen.getByRole('link', { name: '#2 Beta' })).toBeInTheDocument()
    expect(screen.queryByRole('dialog')).toBeNull()
  })

  it('关键字仍在防抖时拾起任务，不会在清空后再发出旧查询', async () => {
    const search = vi.fn(() => ({ body: { cards: [alpha], total: 1, truncated: false } }))
    renderBoard('/b/1', { 'GET /api/v1/boards/:id/cards': search })
    const link = await screen.findByRole('link', { name: '#1 Alpha' })
    const input = screen.getByPlaceholderText(en.search.placeholder)
    vi.useFakeTimers()
    try {
      fireEvent.change(input, { target: { value: 'alpha' } })
      link.focus()
      fireEvent.keyDown(link, { key: ' ', code: 'Space' })
      expect(input).toHaveValue('')
      await act(async () => { await vi.advanceTimersByTimeAsync(350) })
      expect(search).not.toHaveBeenCalled()
      fireEvent.keyDown(document, { key: 'Escape', code: 'Escape' })
      expect(screen.getByRole('link', { name: '#2 Beta' })).toBeInTheDocument()
    } finally {
      vi.useRealTimers()
    }
  })

  it('搜索请求尚未返回时拾起任务，迟到的结果不会再次隐藏任务', async () => {
    const user = userEvent.setup()
    renderBoard('/b/1', {
      'GET /api/v1/boards/:id/cards': { cards: [alpha], total: 1, truncated: true },
    })
    const fetch = globalThis.fetch
    let finishSearch!: () => void
    const searchPending = new Promise<void>((resolve) => { finishSearch = resolve })
    let searchSignal: AbortSignal | null | undefined
    let responseDelivered: Promise<Response> | undefined
    vi.stubGlobal('fetch', (input: RequestInfo | URL, init?: RequestInit) => {
      const response = fetch(input, init)
      if (new URL(String(input), 'http://localhost').pathname === '/api/v1/boards/1/cards') {
        searchSignal = init?.signal
        // 假服务忽略取消信号，模拟已经在返回途中的旧查询结果。
        responseDelivered = searchPending.then(() => response)
        return responseDelivered
      }
      return response
    })

    try {
      const link = await screen.findByRole('link', { name: '#1 Alpha' })
      const input = screen.getByPlaceholderText(en.search.placeholder)
      await user.type(input, 'alpha')
      await waitFor(() => expect(searchSignal).toBeDefined())

      link.focus()
      await user.keyboard(' ')
      expect(input).toHaveValue('')
      expect(searchSignal?.aborted).toBe(true)
      await user.keyboard('{Escape}')
      await act(async () => {
        finishSearch()
        await responseDelivered
      })

      expect(input).toHaveValue('')
      expect(screen.getByRole('link', { name: '#1 Alpha' })).toBeInTheDocument()
      expect(screen.getByRole('link', { name: '#2 Beta' })).toBeInTheDocument()
      expect(link.querySelector('mark')).toBeNull()
    } finally {
      finishSearch()
      vi.stubGlobal('fetch', fetch)
    }
  })
})

describe('看板搜索高亮', () => {
  afterEach(() => localStorage.clear())

  it('只标记匹配的正向文字，清空搜索后恢复', async () => {
    const hit = makeCard({ id: 126, title: '搜索 Alpha 与 A.B 预览 open A0B' })
    const user = userEvent.setup()
    renderBoard('/b/1', {
      'GET /api/v1/boards/:id/snapshot': makeSnapshot({ cards: [hit, makeCard({ id: 2, title: 'Beta' })] }),
      'GET /api/v1/boards/:id/cards': { cards: [hit], total: 1, truncated: false },
    })
    const tile = await screen.findByRole('link', { name: `#126 ${hit.title}` })
    const input = screen.getByPlaceholderText(en.search.placeholder)
    expect(tile.querySelector('mark')).toBeNull()

    await user.type(input, '"搜索 alpha" a.b title:预览 is:open -hidden')
    await waitFor(() => expect([...tile.querySelectorAll('mark')].map((item) => item.textContent)).toEqual([
      '搜索 Alpha', 'A.B', '预览',
    ]))
    expect(screen.queryByRole('link', { name: '#2 Beta' })).toBeNull()

    await user.clear(input)
    expect(tile.querySelector('mark')).toBeNull()
    expect(await screen.findByRole('link', { name: '#2 Beta' })).toBeInTheDocument()
  })

  it('按字段标记编号与标签，切换列表视图时沿用同一结果', async () => {
    const tag = { id: 9, text: '浏览器测试', color: 'green-3' }
    const hit = makeCard({ id: 126, title: '检查浏览器测试', tag_ids: [9], tags: [tag.text] })
    const user = userEvent.setup()
    renderBoard('/b/1', {
      'GET /api/v1/boards/:id/snapshot': makeSnapshot({ cards: [hit], tags: [tag] }),
      'GET /api/v1/boards/:id/cards': { cards: [hit], total: 1, truncated: false },
    })
    const tile = await screen.findByRole('link', { name: `#126 ${hit.title}` })
    await user.type(screen.getByPlaceholderText(en.search.placeholder), 'key:slate-126 tag:浏览器测试')
    await waitFor(() => expect([...tile.querySelectorAll('mark')].map((item) => item.textContent)).toEqual(['#126', tag.text]))

    await user.click(screen.getByRole('button', { name: en.board.viewList }))
    const table = await screen.findByRole('table', { name: en.list.caption })
    expect([...table.querySelectorAll('mark')].map((item) => item.textContent)).toEqual(['#126', tag.text])
    expect(within(table).getByRole('link', { name: hit.title })).toBeInTheDocument()
  })

  it.each(['#164', '164'])('搜索 %s 时只高亮精确编号，并保留文字命中的高亮', async (query) => {
    const tag = { id: 9, text: '版本164', color: 'green-3' }
    const exact = makeCard({ id: 164, title: '目标任务' })
    const text = makeCard({ id: 1640, title: '第164版文档', tag_ids: [9], tags: [tag.text] })
    const unrelated = makeCard({ id: 1164, title: '无关任务' })
    const user = userEvent.setup()
    renderBoard('/b/1', {
      'GET /api/v1/boards/:id/snapshot': makeSnapshot({ cards: [exact, text, unrelated], tags: [tag] }),
      'GET /api/v1/boards/:id/cards': { cards: [exact, text], total: 2, truncated: false },
    })
    const exactTile = await screen.findByRole('link', { name: '#164 目标任务' })
    const textTile = screen.getByRole('link', { name: '#1640 第164版文档' })
    const input = screen.getByPlaceholderText(en.search.placeholder)
    await user.type(input, query)

    await waitFor(() => expect([...exactTile.querySelectorAll('mark')].map((item) => item.textContent)).toEqual(['#164']))
    expect([...textTile.querySelectorAll('mark')].map((item) => item.textContent)).toEqual(['164', '164'])
    expect(screen.queryByRole('link', { name: '#1164 无关任务' })).toBeNull()

    await user.click(screen.getByRole('button', { name: en.board.viewList }))
    const table = await screen.findByRole('table', { name: en.list.caption })
    expect([...table.querySelectorAll('mark')].map((item) => item.textContent)).toEqual(['#164', '164', '164'])
    expect(within(table).getByText('#1640').closest('mark')).toBeNull()

    await user.clear(input)
    expect(table.querySelector('mark')).toBeNull()
  })
})

describe('CardTile 封面', () => {
  const FIRST = `/api/v1/attachments/${'c'.repeat(32)}`
  const SECOND = `/api/v1/attachments/${'d'.repeat(32)}`

  function renderBoard(description: string) {
    installFakeApi({
      'GET /api/v1/boards/:id/snapshot': makeSnapshot({
        cards: [makeCard({ id: 1, title: 'Alpha', column_id: 1, description })],
      }),
    })
    return renderApp(
      <Routes>
        <Route path="/b/:boardId" element={<BoardPage />} />
      </Routes>,
      { route: '/b/1' },
    )
  }

  it('描述里的第一张图片作为封面放在磁贴顶部，位于标题之前', async () => {
    renderBoard(`说明\n\n![图](${FIRST})\n\n![图二](${SECOND})`)
    const tile = await screen.findByRole('link', { name: /Alpha/ })
    const images = tile.querySelectorAll('img')
    expect(images).toHaveLength(1)
    expect(images[0]).toHaveAttribute('src', FIRST)
    expect(images[0].compareDocumentPosition(screen.getByText('Alpha')) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  })

  it('没有图片的描述不显示封面', async () => {
    renderBoard('只有文字')
    const tile = await screen.findByRole('link', { name: /Alpha/ })
    expect(tile.querySelector('img')).toBeNull()
  })
})

describe('CardTile 领取提示', () => {
  it('「xx 处理中」紧跟在编号后面，同一行，不在标签那一行；领取过期不显示', async () => {
    installFakeApi({
      'GET /api/v1/boards/:id/snapshot': makeSnapshot({
        cards: [
          makeCard({ id: 1, key: 'TST-7', title: 'Alpha', column_id: 1, claimed_by: 'cursor', claim_active: true, human_only: true }),
          makeCard({ id: 2, key: 'TST-8', title: 'Beta', column_id: 1, claimed_by: 'cursor', claim_active: false }),
        ],
      }),
    })
    renderApp(
      <Routes>
        <Route path="/b/:boardId" element={<BoardPage />} />
      </Routes>,
      { route: '/b/1' },
    )
    const tile = await screen.findByRole('link', { name: /Alpha/ })
    const hint = within(tile).getByText(en.board.claimed.replace('{{name}}', 'cursor'))
    const keyEl = within(tile).getByText('#7')
    expect(hint.closest('div')).toBe(keyEl.closest('div'))
    expect(keyEl.compareDocumentPosition(hint) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(screen.getByRole('link', { name: /Beta/ })).not.toHaveTextContent('cursor')
  })
})
