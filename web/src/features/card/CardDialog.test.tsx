import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest'
import { Route, Routes } from 'react-router-dom'
import i18n from '@/i18n'
import { en } from '@/i18n/locales/en'
import { ja } from '@/i18n/locales/ja'
import { zhCN } from '@/i18n/locales/zh-CN'
import { zhTW } from '@/i18n/locales/zh-TW'
import { installFakeApi, type FakeCall } from '@/test/fakeApi'
import { makeCard, makeSnapshot } from '@/test/factories'
import { renderApp } from '@/test/renderApp'
import { installFakeEventSource } from '@/test/fakeEventSource'
import BoardPage from '@/features/board/BoardPage'
import { CARD_TAGS_MAX } from '@/lib/limits'
import { formatDate, formatDateTime } from '@/lib/format'
import type { CardDetail, Comment, Engineer, Tag, TagInput } from '@/lib/api/types'

const baseDetail = {
  ...makeCard({ id: 1, title: '详情卡', version: 2, tag_ids: [1], tags: ['bug'] }),
  column_instruction: 'do work',
  dependencies: [],
  comments: [] as Comment[],
  started_at: '2026-11-01T10:00:00Z' as string | null,
  finished_at: null as string | null,
  claim_active: true,
  claimed_by: 'codex',
  claim_expires_at: '2026-11-18T12:00:00Z',
}

// 看板页里的任务弹窗是懒加载的：先把它的模块加载好，第一个测试就不用在 findBy 的限时里等模块首次编译。
beforeAll(async () => {
  await import('@/features/card/CardDialog')
}, 30000)

afterEach(() => {
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

/** 取第一次 PATCH 请求的请求体 */
function patchBody(calls: FakeCall[]): unknown {
  return calls.find((c) => c.method === 'PATCH')?.body
}

function openBoardWithCard(detail: typeof baseDetail & Pick<CardDetail, 'engineer_lease_usage'>, events: object[] = [], library: Tag[] = [], engineers: Engineer[] = [], unreadCount = 0) {
  installFakeEventSource()
  let current = { ...detail }
  // 假服务端要记得已读状态：标记已读之后，再取的快照里这张任务就没有未读了，和真服务端一致
  let unread = unreadCount
  const api = installFakeApi({
    'GET /api/v1/boards/:id/snapshot': () => ({
      body: makeSnapshot({ tags: library, engineers, cards: [makeCard({ id: 1, unread_count: unread })] }),
    }),
    'POST /api/v1/cards/:id/read': () => {
      unread = 0
      return { body: {} }
    },
    'GET /api/v1/cards/:id': () => ({ body: current }),
    'PATCH /api/v1/cards/:id': (call: FakeCall) => {
      current = {
        ...current,
        ...(call.body as object),
        version: current.version + 1,
        dependencies: current.dependencies ?? [],
        comments: current.comments ?? [],
        tag_ids: (call.body as { tag_ids?: number[] }).tag_ids ?? current.tag_ids ?? [],
        waits_on: (call.body as { waits_on?: number[] }).waits_on ?? current.waits_on ?? [],
      }
      return { body: current }
    },
    'PATCH /api/v1/boards/:id': (call: FakeCall) => ({
      body: { id: 1, tags: (call.body as { tags: TagInput[] }).tags.map((tag, i) => ({ ...tag, id: tag.id ?? 100 + i })) },
    }),
    'POST /api/v1/cards/:id/release': { body: {} },
    'GET /api/v1/boards/:id/activity': { events, has_more: false, latest: 0, actors: [] },
  })
  renderApp(
    <Routes>
      <Route path="/b/:boardId" element={<BoardPage />} />
    </Routes>,
    { route: '/b/1?card=1' },
  )
  return api
}

function openCardReferences(commentBody = 'Comment #25, `#38`, [link #44](https://example.com) and \\#55.', commentId = 1) {
  const root = {
    ...baseDetail,
    title: 'First card',
    description: 'Read #14 and #99.',
    comments: [{
      id: commentId,
      board_id: 1,
      card_id: 1,
      author_kind: 'human',
      author: 'human',
      body: commentBody,
      created_at: '2026-11-18T10:00:00Z',
      updated_at: '2026-11-18T10:00:00Z',
    }],
  }
  const second = { ...baseDetail, id: 22, number: 14, key: 'TST-14', title: 'Second card', description: 'Read #25.', tag_ids: [7], due_at: '2026-12-01T00:00:00Z' }
  const third = { ...baseDetail, id: 33, number: 25, key: 'TST-25', title: 'Third card', description: '' }
  const api = installFakeApi({
    'GET /api/v1/boards/:id/snapshot': makeSnapshot({
      tags: [{ id: 7, text: 'Urgent', color: 'red-3' }],
      cards: [root, second, third],
    }),
    'GET /api/v1/cards/1': root,
    'GET /api/v1/cards/22': second,
    'GET /api/v1/cards/33': third,
    'GET /api/v1/boards/:id/activity': { events: [], has_more: false, latest: 0, actors: [] },
  })
  renderApp(
    <Routes>
      <Route path="/b/:boardId" element={<BoardPage />} />
    </Routes>,
    { route: '/b/1?card=1' },
  )
  return api
}

describe('CardDialog', () => {
  it.each(['approve', 'return'] as const)('%s 成功后切到原列下一张，即使已经审核', async decision => {
    installFakeEventSource()
    const first = { ...baseDetail, column_id: 3, done: true, pending_acceptance: true, claim_active: false, claimed_by: '' }
    const other = { ...makeCard({ id: 2 }), column_id: 2 }
    const second = { ...first, id: 3, key: 'TST-3', number: 3, position: 4096, title: 'Already approved', pending_acceptance: false, delivery_approved: true }
    const result = { ...first, column_id: decision === 'return' ? 1 : 3, pending_acceptance: false, done: decision === 'approve', delivery_approved: decision === 'approve' }
    let submitted = false
    installFakeApi({
      'GET /api/v1/boards/:id/snapshot': () => ({ body: makeSnapshot({ cards: [submitted ? result : first, other, second] }) }),
      'GET /api/v1/cards/1': () => ({ body: submitted ? result : first }),
      'GET /api/v1/cards/3': second,
      'POST /api/v1/cards/1/delivery-review': () => {
        submitted = true
        return { body: result }
      },
      'GET /api/v1/boards/:id/activity': { events: [], has_more: false, latest: 0, actors: [] },
    })
    renderApp(<Routes><Route path="/b/:boardId" element={<BoardPage />} /></Routes>, { route: '/b/1?card=1' })
    const user = userEvent.setup()
    const trigger = await screen.findByRole('button', { name: decision === 'approve' ? en.delivery.reviewAction : en.delivery.return })
    const dialog = screen.getByRole('dialog')
    const keys = { key: 'Enter', metaKey: decision === 'approve', ctrlKey: decision === 'return', shiftKey: decision === 'return' }
    fireEvent.keyDown(within(dialog).getByRole('textbox', { name: en.card.field.title }), keys)
    expect(screen.getAllByRole('dialog')).toHaveLength(1)
    expect(trigger.getAttribute('aria-keyshortcuts')).toContain(decision === 'approve' ? 'Meta+Enter' : 'Control+Shift+Enter')
    fireEvent.keyDown(dialog, keys)
    const label = decision === 'approve' ? en.delivery.approve : en.delivery.return
    const confirm = within(await screen.findByRole('dialog', { name: label }))
    const reason = confirm.getByRole('textbox', { name: en.delivery.reason })
    if (decision === 'return') {
      await user.type(reason, 'Fix tests')
      fireEvent.keyDown(reason, { key: 'Enter', metaKey: true })
      expect(submitted).toBe(false)
      await user.click(confirm.getByRole('button', { name: label }))
    } else {
      fireEvent.keyDown(reason, { ...keys, repeat: true })
      fireEvent.keyDown(reason, { ...keys, isComposing: true })
      expect(submitted).toBe(false)
      fireEvent.keyDown(reason, keys)
    }
    await screen.findByDisplayValue(second.title)
    expect(screen.getByRole('button', { name: en.card.nextCard })).toBeDisabled()
  })

  it('按同列位置切换相邻任务，首尾禁用，不跨列', async () => {
    installFakeEventSource()
    const previous = { ...baseDetail, id: 3, key: 'TST-3', position: 10, title: 'Previous task' }
    const other = { ...baseDetail, id: 2, column_id: 2, position: 20 }
    const api = installFakeApi({
      'GET /api/v1/boards/:id/snapshot': makeSnapshot({ cards: [baseDetail, other, previous] }),
      'GET /api/v1/cards/1': baseDetail,
      'GET /api/v1/cards/3': previous,
      'GET /api/v1/boards/:id/activity': { events: [], has_more: false, latest: 0, actors: [] },
    })
    renderApp(<Routes><Route path="/b/:boardId" element={<BoardPage />} /></Routes>, { route: '/b/1?card=1' })
    const next = () => screen.findByRole('button', { name: en.card.nextCard })
    const prev = () => screen.findByRole('button', { name: en.card.previousCard })
    expect(await next()).toBeDisabled()
    const dialog = screen.getByRole('dialog')
    expect(within(dialog).getByText('2 / 2')).toBeInTheDocument()
    await waitFor(() => expect(api.count('GET /api/v1/cards/3')).toBe(1))
    expect(api.count('GET /api/v1/cards/2')).toBe(0)
    expect(api.count('POST /api/v1/cards/3/read')).toBe(0)
    const title = within(dialog).getByRole('textbox', { name: en.card.field.title })
    fireEvent.keyDown(title, { key: 'ArrowLeft' })
    fireEvent.keyDown(dialog, { key: 'ArrowLeft', altKey: true })
    fireEvent.keyDown(dialog, { key: 'ArrowLeft', isComposing: true })
    expect(await next()).toBeDisabled()
    fireEvent.keyDown(dialog, { key: 'ArrowLeft' })
    await waitFor(() => expect(screen.getByRole('button', { name: en.card.previousCard })).toBeDisabled())
    expect(screen.getByRole('dialog')).toBe(dialog)
    expect(within(dialog).getByText('1 / 2')).toBeInTheDocument()
    fireEvent.keyDown(dialog, { key: 'ArrowRight' })
    await waitFor(() => expect(screen.getByRole('button', { name: en.card.nextCard })).toBeDisabled())
    await userEvent.click(await prev())
    await waitFor(() => expect(screen.getByRole('button', { name: en.card.previousCard })).toBeDisabled())
    await userEvent.click(await next())
    await waitFor(() => expect(screen.getByRole('button', { name: en.card.nextCard })).toBeDisabled())
  })

  it('终端刷新 Agent 输出，并按引用打开的任务隔离记录', async () => {
    const bridge = '/desktop-transcript'
    const user = userEvent.setup()
    installFakeEventSource()
    const api = openCardReferences()
    let state = 'running'
    api.set(`GET ${bridge}`, ({ query }: FakeCall) => {
      expect(query.get('board_id')).toBe('1')
      const second = query.get('card_id') === '22'
      if (second) return { body: {
        runs: [{ id: 72, phase: 'development', host: 'codex', state, truncated: false }],
        run_id: 72,
        text: 'second card output',
      } }
      const previous = query.get('run_id') === '70'
      return { body: {
        runs: [
          { id: 71, phase: 'development', host: 'codex', state, truncated: false },
          { id: 70, phase: 'plan', host: 'codex', state: 'finished', truncated: false },
        ],
        run_id: previous ? 70 : 71,
        text: previous ? '## previous plan\n\n**verified** and `code`' : state === 'running' ? '<b>first card output</b>' : 'first card finished',
        diagnostics: previous ? undefined : 'Network diagnostic',
      } }
    })
    await within(await screen.findByRole('dialog')).findByText('First card')
    expect(screen.queryByRole('button', { name: en.card.terminal.title })).not.toBeInTheDocument()
    act(() => {
      vi.stubGlobal('slateDesktopDispatch', bridge)
      window.dispatchEvent(new Event('slate-desktop-dispatch'))
    })
    const openTerminal = () => user.click(screen.getByRole('button', { name: en.card.terminal.title }))
    await openTerminal()
    const terminal = () => within(screen.getByRole('dialog', { name: /Terminal/ }))
    const raw = await terminal().findByText('<b>first card output</b>')
    expect(raw.querySelector('b')).toBeNull()
    const diagnostics = terminal().getByText(en.card.terminal.diagnostics)
    expect(diagnostics.closest('details')).not.toHaveAttribute('open')
    await user.click(diagnostics)
    expect(diagnostics.closest('details')).toHaveAttribute('open')
    expect(terminal().getByText('Network diagnostic')).toBeVisible()
    state = 'finished'
    await terminal().findByText('first card finished', {}, { timeout: 4000 })
    expect(terminal().getByRole('status')).toHaveTextContent(en.card.terminal.finished)
    await user.selectOptions(terminal().getByRole('combobox'), '70')
    await terminal().findByRole('heading', { name: 'previous plan' })
    expect(terminal().getByText('verified').tagName).toBe('STRONG')
    expect(terminal().getByText('code').tagName).toBe('CODE')
    await user.keyboard('{Escape}')
    expect(screen.queryByRole('dialog', { name: /Terminal/ })).not.toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: '#14' }))
    await within(screen.getByRole('dialog')).findByText('Second card')
    await openTerminal()
    await terminal().findByText('second card output')
    expect(terminal().queryByText('first card finished')).not.toBeInTheDocument()
    expect(terminal().getByRole('combobox')).not.toHaveTextContent(/#\d+/)
  })

  it('依赖弹层保持打开，首个保存未返回时仍可勾选第二项', async () => {
    const api = openCardReferences()
    let current = { ...baseDetail, waits_on: [] as number[] }
    api.set('GET /api/v1/cards/1', () => ({ body: current }))
    api.set('PATCH /api/v1/cards/1', (call: FakeCall) => {
      const input = call.body as { version: number; waits_on: number[] }
      if (input.version !== current.version) return { status: 409, body: { reason: 'ErrCardVersionConflict' } }
      current = { ...current, waits_on: input.waits_on, version: current.version + 1 }
      return { body: current }
    })
    const originalFetch = vi.mocked(fetch).getMockImplementation()!
    let finishFirst!: () => void
    const firstResponse = new Promise<void>((resolve) => { finishFirst = resolve })
    let firstPatch = true
    vi.mocked(fetch).mockImplementation(async (...args) => {
      if (args[1]?.method === 'PATCH' && firstPatch) {
        firstPatch = false
        await firstResponse
      }
      return originalFetch(...args)
    })
    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: en.card.field.deps }))
    const search = await screen.findByRole('textbox', { name: en.card.depSearch })
    const list = () => within(screen.getByRole('list', { name: en.card.depAdd }))
    try {
      await user.click(list().getByLabelText('#14 Second card'))
      expect(screen.getByRole('textbox', { name: en.card.depSearch })).toBe(search)
      const second = list().getByLabelText('#25 Third card')
      await user.click(second)
      expect(second).toHaveAttribute('aria-checked', 'true')
    } finally {
      finishFirst()
    }
    await waitFor(() => expect(current.waits_on).toEqual([22, 33]))
    expect(api.calls.filter((call) => call.method === 'PATCH').map((call) => call.body)).toEqual([
      { version: 2, waits_on: [22] },
      { version: 3, waits_on: [22, 33] },
    ])
  })

  it('归档立即关闭详情，撤销不发送请求', async () => {
    const api = openBoardWithCard(baseDetail)
    const archiveRoute = 'POST /api/v1/cards/:id/archive'
    const archived = { ...baseDetail, archived_at: '2026-11-23T03:00:00Z', claim_active: false }
    api.set(archiveRoute, () => {
      api.set('GET /api/v1/cards/:id', archived)
      return { body: archived }
    })
    const user = userEvent.setup()
    const dialog = await screen.findByRole('dialog')
    const more = await within(dialog).findByRole('button', { name: en.common.more })
    await user.click(more)
    await user.click(within(dialog).getByRole('button', { name: en.card.archive.action }))

    await waitFor(() => expect(dialog).not.toBeInTheDocument())
    expect(screen.getByText(en.card.archiveToast)).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: en.editor.undo }))
    expect(screen.queryByText(en.card.archiveToast)).toBeNull()
    expect(api.count(archiveRoute)).toBe(0)
    api.expectNoUnmatched()
  })

  it('评论里的编号打开同板任务，Markdown 链接、代码和转义保留', async () => {
    const api = openCardReferences()
    const user = userEvent.setup()
    const dialog = await screen.findByRole('dialog')
    expect(await within(dialog).findByRole('link', { name: 'link #44' })).toHaveAttribute('href', 'https://example.com')
    expect(within(dialog).queryByRole('button', { name: /^#(38|44|55)$/ })).toBeNull()
    const reference = await within(dialog).findByRole('button', { name: '#25' })
    expect(reference).toHaveAccessibleDescription('Third card')
    reference.focus()
    await user.keyboard('{Enter}')
    expect(await within(dialog).findByDisplayValue('Third card')).toBeInTheDocument()
    expect(api.count('GET /api/v1/cards/25')).toBe(0)
    await user.keyboard('{Escape}')
    expect(await within(dialog).findByDisplayValue('First card')).toBeInTheDocument()
  })

  it('同号评论显示为普通文本，任务卡引用仍可悬浮和点击', async () => {
    const api = openCardReferences([
      '评论 #25 已确认。',
      '任务卡 #14 下的评论 ID 25。',
      '另见 #25。',
      '`评论 #25`',
    ].join('\n\n'), 25)
    const user = userEvent.setup()
    const dialog = await screen.findByRole('dialog')
    const legacy = await within(dialog).findByText('评论 ID 25 已确认。')
    expect(within(dialog).getByText('评论 #25', { selector: 'code' })).toBeInTheDocument()
    await user.hover(legacy)
    expect(screen.queryByRole('tooltip')).toBeNull()
    await user.click(legacy)
    expect(within(dialog).getByDisplayValue('First card')).toBeInTheDocument()
    expect(api.count('GET /api/v1/cards/33')).toBe(0)

    const crossCard = within(dialog).getByText(/下的评论 ID 25/)
    expect(within(crossCard).getAllByRole('button')).toEqual([within(crossCard).getByRole('button', { name: '#14' })])
    const reference = within(dialog).getByRole('button', { name: '#25' })
    await user.hover(reference)
    expect(screen.getByRole('tooltip')).toHaveTextContent('Third card')
    await user.click(reference)
    expect(await within(dialog).findByDisplayValue('Third card')).toBeInTheDocument()
  })

  it('旧同板任务键显示为可预览的编号，普通文本、代码和链接保持原样', async () => {
    openCardReferences([
      '旧写法TST-14，现有引用 #25。',
      'OTHER-14 TST-98 ref/TST-14 TST-14.md',
      '`TST-14` [TST-14](https://example.com/TST-14) https://example.com/TST-14',
      '```text',
      'TST-14',
      '```',
    ].join('\n'))
    const user = userEvent.setup()
    const dialog = await screen.findByRole('dialog')
    const comment = await within(dialog).findByText(/OTHER-14 TST-98 ref\/TST-14 TST-14\.md/)
    const reference = within(comment).getByRole('button', { name: '#14' })
    expect(within(comment).getByRole('button', { name: '#25' })).toBeInTheDocument()
    expect(within(comment).getByRole('link', { name: 'TST-14' })).toHaveAttribute('href', 'https://example.com/TST-14')
    expect(within(comment).getByRole('link', { name: 'https://example.com/TST-14' })).toBeInTheDocument()
    expect(dialog.querySelector('pre code')).toHaveTextContent('TST-14')
    expect([...dialog.querySelectorAll('p code')].some((node) => node.textContent === 'TST-14')).toBe(true)
    await user.hover(reference)
    expect(screen.getByRole('tooltip')).toHaveTextContent('Second card')
    await user.click(reference)
    expect(await within(dialog).findByDisplayValue('Second card')).toBeInTheDocument()
  })

  it('描述和评论在鼠标悬浮时只对存在的同板任务显示磁贴预览', async () => {
    openCardReferences()
    const user = userEvent.setup()
    const dialog = await screen.findByRole('dialog')
    const description = await within(dialog).findByRole('button', { name: '#14' })
    await user.hover(description)
    // 悬浮显示的是和看板上一样的任务磁贴：编号、标题、标签、截止时间
    const preview = screen.getByRole('tooltip')
    expect(preview).toHaveTextContent('14')
    expect(preview).toHaveTextContent('Second card')
    expect(preview).toHaveTextContent('Urgent')
    expect(preview).toHaveTextContent(formatDate('2026-12-01T00:00:00Z', 'en'))
    await user.hover(within(dialog).getByDisplayValue('First card'))
    expect(screen.queryByRole('tooltip')).toBeNull()
    await user.hover(within(dialog).getByRole('button', { name: '#99' }))
    expect(screen.queryByRole('tooltip')).toBeNull()
    const comment = within(dialog).getByRole('button', { name: '#25' })
    await user.hover(comment)
    expect(screen.getByRole('tooltip')).toHaveTextContent('Third card')
    await user.click(comment)
    expect(await within(dialog).findByDisplayValue('Third card')).toBeInTheDocument()
    expect(screen.queryByRole('tooltip')).toBeNull()
  })

  it('引用用同板卡号找 ID，关闭按钮和 Escape 每次返回一层', async () => {
    const api = openCardReferences()
    const user = userEvent.setup()
    const dialog = await screen.findByRole('dialog')
    await user.click(await within(dialog).findByRole('button', { name: '#14' }))
    expect(await within(dialog).findByDisplayValue('Second card')).toBeInTheDocument()
    await user.click(within(dialog).getByRole('button', { name: '#25' }))
    expect(await within(dialog).findByDisplayValue('Third card')).toBeInTheDocument()
    expect(screen.getAllByRole('dialog')).toHaveLength(1)
    await user.keyboard('{Escape}')
    expect(await within(dialog).findByDisplayValue('Second card')).toBeInTheDocument()
    await user.click(within(dialog).getByRole('button', { name: en.common.close }))
    expect(await within(dialog).findByDisplayValue('First card')).toBeInTheDocument()
    await user.keyboard('{Escape}')
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(api.count('GET /api/v1/cards/14')).toBe(0)
    api.expectNoUnmatched()
  })

  it('点击遮罩关掉整叠详情，找不到引用时留在原卡', async () => {
    openCardReferences()
    const user = userEvent.setup()
    const dialog = await screen.findByRole('dialog')
    await user.click(await within(dialog).findByRole('button', { name: '#99' }))
    expect(await screen.findByText(en.card.notFound)).toBeInTheDocument()
    expect(within(dialog).getByDisplayValue('First card')).toBeInTheDocument()
    await user.click(within(dialog).getByRole('button', { name: '#14' }))
    expect(await within(dialog).findByDisplayValue('Second card')).toBeInTheDocument()
    const overlay = document.querySelector('[data-slot="dialog-overlay"]')
    expect(overlay).not.toBeNull()
    await user.click(overlay as HTMLElement)
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  })

  it('?card= 打开后修改标题带 version', async () => {
    const api = openBoardWithCard(baseDetail)
    const user = userEvent.setup()
    const dialog = await screen.findByRole('dialog')
    const title = await within(dialog).findByLabelText(en.card.field.title)
    await user.clear(title)
    await user.type(title, '新标题')
    await user.tab()
    await waitFor(() => expect(api.count('PATCH /api/v1/cards/:id')).toBe(1))
    expect(api.calls.find((c) => c.method === 'PATCH')?.body).toMatchObject({ title: '新标题', version: 2 })
    api.expectNoUnmatched()
  })

  it('版本冲突时不丢输入框内容（仍可编辑）', async () => {
    installFakeEventSource()
    const api = installFakeApi({
      'GET /api/v1/boards/:id/snapshot': makeSnapshot({ cards: [makeCard({ id: 1 })] }),
      'GET /api/v1/cards/:id': baseDetail,
      'PATCH /api/v1/cards/:id': () => ({
        status: 409,
        body: { reason: 'ErrCardVersionConflict', msg: '冲突' },
      }),
    })
    const user = userEvent.setup()
    renderApp(
      <Routes>
        <Route path="/b/:boardId" element={<BoardPage />} />
      </Routes>,
      { route: '/b/1?card=1' },
    )
    const dialog = await screen.findByRole('dialog')
    const title = await within(dialog).findByLabelText(en.card.field.title)
    await user.clear(title)
    await user.type(title, '保留')
    await user.tab()
    await waitFor(() => expect(api.count('PATCH /api/v1/cards/:id')).toBe(1))
    expect(title).toHaveValue('保留')
  })

  it('标签按编号提交；输入已有标签的文字不重复新建', async () => {
    const library = [{ id: 1, text: 'bug', color: 'red-2' }]
    const api = openBoardWithCard({ ...baseDetail, tag_ids: [], tags: [] }, [], library)
    const user = userEvent.setup()
    const dialog = await screen.findByRole('dialog')
    await within(dialog).findByLabelText(en.card.field.title)
    await user.click(within(dialog).getByRole('button', { name: en.card.field.tags }))
    const input = await screen.findByLabelText(en.card.field.tags)
    await user.type(input, 'alpha{Enter}')
    await waitFor(() => expect(api.count('PATCH /api/v1/cards/:id')).toBe(1))
    const cardPatch = api.calls.find((c) => c.method === 'PATCH' && c.path.includes('/cards/'))
    expect((cardPatch?.body as { tag_ids?: number[] } | undefined)?.tag_ids).toEqual([101])
    await user.type(input, 'BUG{Enter}')
    await waitFor(() => expect(api.count('PATCH /api/v1/cards/:id')).toBe(2))
    expect(api.count('PATCH /api/v1/boards/:id')).toBe(1)
  })

  it('标签达到上限时内联提示', async () => {
    const library = Array.from({ length: CARD_TAGS_MAX }, (_, i) => ({ id: i + 1, text: `t${i}`, color: '' }))
    const full = library.map((tag) => tag.id)
    openBoardWithCard({ ...baseDetail, tag_ids: full, tags: library.map((tag) => tag.text) }, [], library)
    const user = userEvent.setup()
    const dialog = await screen.findByRole('dialog')
    await within(dialog).findByLabelText(en.card.field.title)
    await user.click(within(dialog).getByRole('button', { name: en.card.field.tags }))
    const input = await screen.findByRole('textbox', { name: en.card.field.tags })
    await user.type(input, 'overflow{Enter}')
    expect(await screen.findByText(en.card.tagLimit.replace('{{max}}', String(CARD_TAGS_MAX)))).toBeInTheDocument()
  })

  it('设了标签后单独占一行：小标题加大号标签，属性按钮一排里不再有标签按钮；没有标签时才是一排里的按钮', async () => {
    const library = [{ id: 1, text: 'bug', color: 'red-2' }]
    openBoardWithCard({ ...baseDetail, tag_ids: [1], tags: ['bug'] }, [], library)
    const dialog = await screen.findByRole('dialog')
    await within(dialog).findByLabelText(en.card.field.title)
    const section = within(dialog).getByRole('region', { name: en.card.field.tags })
    expect(within(section).getByText('bug')).toHaveStyle({ backgroundColor: '#c9372c' })
    expect(within(section).getByRole('button', { name: en.card.field.tags })).toBeInTheDocument()
    expect(within(dialog).getAllByRole('button', { name: en.card.field.tags })).toHaveLength(1)
  })

  it('优先级按钮：显示当前值，点开选另一档就提交，选同一档不提交', async () => {
    const api = openBoardWithCard({ ...baseDetail, priority: 2 })
    const user = userEvent.setup()
    const dialog = await screen.findByRole('dialog')
    await within(dialog).findByLabelText(en.card.field.title)
    await user.click(within(dialog).getByRole('button', { name: `${en.card.field.priority}: ${en.board.priority.medium}` }))
    await user.click(await screen.findByRole('radio', { name: en.board.priority.medium }))
    expect(api.count('PATCH /api/v1/cards/:id')).toBe(0)
    await user.click(within(dialog).getByRole('button', { name: `${en.card.field.priority}: ${en.board.priority.medium}` }))
    await user.click(await screen.findByRole('radio', { name: en.board.priority.high }))
    await waitFor(() => expect(api.count('PATCH /api/v1/cards/:id')).toBe(1))
    expect((patchBody(api.calls) as { priority: number }).priority).toBe(3)
  })

  it('日期按钮：勾选并填写后点保存才提交；取消或没改不提交；取消勾选并保存提交空串', async () => {
    const api = openBoardWithCard({ ...baseDetail, due_at: null, started_at: null })
    const user = userEvent.setup()
    const dialog = await screen.findByRole('dialog')
    await within(dialog).findByLabelText(en.card.field.title)
    const open = () => user.click(within(dialog).getByRole('button', { name: en.card.field.dates }))
    await open()
    await user.click(await screen.findByRole('button', { name: en.common.cancel }))
    expect(api.count('PATCH /api/v1/cards/:id')).toBe(0)

    await open()
    await user.click(await screen.findByRole('checkbox', { name: en.card.field.due }))
    const date = screen.getByLabelText(en.card.field.due, { selector: 'input[type="date"]' })
    fireEvent.change(date, { target: { value: '2026-12-01' } })
    fireEvent.change(screen.getByLabelText(en.card.dueTime), { target: { value: '09:30' } })
    expect(api.count('PATCH /api/v1/cards/:id')).toBe(0)
    await user.click(screen.getByRole('button', { name: en.common.save }))
    await waitFor(() => expect(api.count('PATCH /api/v1/cards/:id')).toBe(1))
    expect(patchBody(api.calls)).toMatchObject({ due_at: new Date('2026-12-01T09:30').toISOString() })
    expect(patchBody(api.calls)).not.toHaveProperty('started_at')
  })

  it('日期弹窗：开始日期可以单独设置，截止早于开始时不能保存', async () => {
    const api = openBoardWithCard({ ...baseDetail, due_at: null, started_at: null })
    const user = userEvent.setup()
    const dialog = await screen.findByRole('dialog')
    await within(dialog).findByLabelText(en.card.field.title)
    await user.click(within(dialog).getByRole('button', { name: en.card.field.dates }))
    await user.click(await screen.findByRole('checkbox', { name: en.card.field.startDate }))
    await user.click(screen.getByRole('checkbox', { name: en.card.field.due }))
    fireEvent.change(screen.getByLabelText(en.card.field.startDate, { selector: 'input[type="date"]' }), { target: { value: '2026-12-10' } })
    fireEvent.change(screen.getByLabelText(en.card.field.due, { selector: 'input[type="date"]' }), { target: { value: '2026-12-01' } })
    const popover = document.querySelector('[data-slot="popover-content"]') as HTMLElement
    expect(await within(popover).findByRole('alert')).toHaveTextContent(en.card.datesOrder)
    expect(screen.getByRole('button', { name: en.common.save })).toBeDisabled()
    await user.click(screen.getByRole('checkbox', { name: en.card.field.due }))
    expect(within(popover).queryByRole('alert')).toBeNull()
    await user.click(screen.getByRole('button', { name: en.common.save }))
    await waitFor(() => expect(api.count('PATCH /api/v1/cards/:id')).toBe(1))
    expect(patchBody(api.calls)).toMatchObject({ started_at: new Date('2026-12-10T00:00').toISOString() })
    expect(patchBody(api.calls)).not.toHaveProperty('due_at')
  })

  it('设了日期以后，「日期」按钮挪到标签区下面显示具体日期，用等宽字体；弹窗里取消勾选再保存会清除', async () => {
    const dueAt = new Date('2026-12-01T09:30').toISOString()
    const api = openBoardWithCard({ ...baseDetail, due_at: dueAt, started_at: null })
    const user = userEvent.setup()
    const dialog = await screen.findByRole('dialog')
    await within(dialog).findByLabelText(en.card.field.title)
    expect(within(dialog).queryByRole('button', { name: en.card.field.dates })).toBeNull()
    const button = await within(dialog).findByRole('button', { name: formatDateTime(dueAt, 'en') })
    expect(button.querySelector('span')).toHaveClass('font-mono')
    await user.click(button)
    expect(await screen.findByLabelText(en.card.field.due, { selector: 'input[type="date"]' })).toHaveValue('2026-12-01')
    expect(screen.getByLabelText(en.card.dueTime)).toHaveValue('09:30')
    await user.click(screen.getByRole('checkbox', { name: en.card.field.due }))
    await user.click(screen.getByRole('button', { name: en.common.save }))
    await waitFor(() => expect(api.count('PATCH /api/v1/cards/:id')).toBe(1))
    expect(patchBody(api.calls)).toMatchObject({ due_at: '' })
  })

  it('桌面任务会话在连续保存描述后仍只有一个入口', async () => {
    vi.stubGlobal('slateDesktopChat', '/desktop-chat')
    const api = openBoardWithCard({ ...baseDetail, description: 'Initial description' })
    const user = userEvent.setup()
    const dialog = await screen.findByRole('dialog')
    for (let i = 0; i < 3; i++) {
      await user.click(await within(dialog).findByRole('button', { name: en.card.descEdit }))
      const editor = await within(dialog).findByRole('textbox', { name: en.card.field.description })
      await act(async () => { editor.dispatchEvent(new InputEvent('beforeinput', { inputType: 'insertText', data: ' update', cancelable: true, bubbles: true })) })
      fireEvent.focusOut(editor)
      await waitFor(() => expect(api.count('PATCH /api/v1/cards/:id')).toBe(i + 1))
      expect(within(dialog).getAllByRole('button', { name: en.chat.taskSessions })).toHaveLength(1)
    }
  })

  it('描述编辑时按 Esc 只放弃修改，不关掉整个弹窗', async () => {
    openBoardWithCard({ ...baseDetail, description: '旧描述' })
    const user = userEvent.setup()
    const dialog = await screen.findByRole('dialog')
    await user.click(await within(dialog).findByText('旧描述'))
    const editor = await within(dialog).findByRole('textbox', { name: en.card.field.description })
    fireEvent.keyDown(editor, { key: 'Escape', code: 'Escape' })
    await waitFor(() => expect(within(dialog).queryByRole('textbox', { name: en.card.field.description })).toBeNull())
    expect(screen.getByRole('dialog')).toBeInTheDocument()
    await user.keyboard('{Escape}')
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  })

  it('仅人工按钮是开关：点一下提交取反的值', async () => {
    const api = openBoardWithCard({ ...baseDetail, human_only: false })
    const user = userEvent.setup()
    const dialog = await screen.findByRole('dialog')
    await within(dialog).findByLabelText(en.card.field.title)
    const chip = within(dialog).getByRole('button', { name: en.card.field.humanOnly })
    expect(chip).toHaveAttribute('aria-pressed', 'false')
    await user.click(chip)
    await waitFor(() => expect(api.count('PATCH /api/v1/cards/:id')).toBe(1))
    expect((patchBody(api.calls) as { human_only: boolean }).human_only).toBe(true)
  })

  it('显示开始时间、无完成时间，领取可释放', async () => {
    const api = openBoardWithCard(baseDetail)
    const dialog = await screen.findByRole('dialog')
    await within(dialog).findByLabelText(en.card.field.title)
    expect(within(dialog).getByText(en.card.field.started)).toBeInTheDocument()
    expect(within(dialog).queryByText(en.card.field.finished)).toBeNull()
    await userEvent.click(within(dialog).getByRole('button', { name: en.card.claim.release }))
    await waitFor(() => expect(api.count('POST /api/v1/cards/:id/release')).toBe(1))
  })

  it('同行澄清可请求停止但不乐观伪装成已释放的普通空闲卡', async () => {
    const api=openBoardWithCard({...baseDetail,claim_active:false,claimed_by:'',peer_lane:{phase:'dev'}})
    const dialog=await screen.findByRole('dialog')
    expect(await within(dialog).findByText(/Developer clarification/)).toBeInTheDocument()
    await userEvent.click(within(dialog).getByRole('button',{name:en.card.claim.release}))
    await waitFor(()=>expect(api.count('POST /api/v1/cards/:id/release')).toBe(1))
  })

  it('底部隐藏更新时间，并按本地日期显示今天、昨天和更早的时间', async () => {
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(new Date(2026, 0, 1, 13, 38))
    await i18n.changeLanguage('zh-CN')
    const created = new Date(2025, 11, 30, 23, 59).toISOString()
    const started = new Date(2025, 11, 31, 23, 59).toISOString()
    const finished = new Date(2026, 0, 1, 13, 37).toISOString()
    openBoardWithCard({
      ...baseDetail,
      updated_at: new Date(2026, 0, 1, 13, 38).toISOString(),
      created_at: created,
      started_at: started,
      finished_at: finished,
    })
    const dialog = within(await screen.findByRole('dialog'))
    await dialog.findByLabelText(zhCN.card.field.title)
    const today = await dialog.findByText('今天 13:37', { selector: 'time' })
    expect(today).toHaveAttribute('datetime', finished)
    expect(today).toHaveAttribute('title', formatDateTime(finished, 'zh-CN'))
    expect(dialog.getByText('昨天 23:59', { selector: 'time' })).toHaveAttribute('datetime', started)
    expect(dialog.getByText(formatDateTime(created, 'zh-CN'), { selector: 'time' })).toBeInTheDocument()
    expect(dialog.queryByText(zhCN.card.field.updated)).not.toBeInTheDocument()
  })

  it('底部展示每位工程师累计租约用时，且提示旧数据不完整', async () => {
    await i18n.changeLanguage('en')
    openBoardWithCard({ ...baseDetail, engineer_lease_usage: {
      engineers: [
        { engineer_id: 31, name: 'Alpha', seconds: 3660, active: false },
        { engineer_id: 32, name: 'Beta', seconds: 35, active: true },
      ],
      partial: true,
    } })
    const dialog = within(await screen.findByRole('dialog'))
    for (const [lang, messages] of [['en', en], ['zh-CN', zhCN], ['zh-TW', zhTW], ['ja', ja]] as const) {
      await act(async () => { await i18n.changeLanguage(lang) })
      const heading = await dialog.findByText(messages.card.field.leaseUsage)
      const group = heading.parentElement!
      const unit = (n: number, value: 'hour' | 'minute' | 'second') =>
        new Intl.NumberFormat(lang, { style: 'unit', unit: value, unitDisplay: 'short' }).format(n)
      expect(group).toHaveTextContent('Alpha' + unit(1, 'hour') + ' ' + unit(1, 'minute'))
      expect(group).toHaveTextContent('Beta' + unit(35, 'second') + '(' + messages.card.field.leaseActive + ')')
      expect(group).toHaveTextContent(messages.card.field.leasePartial)
      expect(group.previousElementSibling).toHaveTextContent(messages.card.field.started)
    }
    await act(async () => { await i18n.changeLanguage('en') })
  })

  it('领取横幅只给租约时间使用等宽字体，保留日语词序', async () => {
    await i18n.changeLanguage('ja')
    openBoardWithCard(baseDetail)
    const dialog = await screen.findByRole('dialog')
    await within(dialog).findByRole('button', { name: ja.card.claim.release })
    const formatted = formatDateTime(baseDetail.claim_expires_at, 'ja')
    const expiry = within(dialog).getByText(formatted, { selector: '.font-mono' })
    expect(expiry.parentElement).toHaveTextContent(`codex が作業中（${formatted} まで）`)
    expect(expiry.parentElement).not.toHaveClass('font-mono')
  })

  it('桌面调度的评论和移动事件显示工程师名字，不出现身份名', async () => {
    const at = '2026-11-18T10:00:00Z'
    const actor = 'desktop-5xfr3jfu5z2sitwvgckxdkj3n6-3'
    const comment = { board_id: 1, card_id: 1, created_at: at, updated_at: at }
    openBoardWithCard({
      ...baseDetail,
      comments: [{ ...comment, id: 1, author_kind: 'agent', author: actor, body: '桌面写的评论' }],
    } as typeof baseDetail, [{
      id: 9, board_id: 1, card_id: 1, type: 'card.moved', actor_kind: 'agent', actor,
      payload: { from: '待办', to: '进行中' }, created_at: '2026-11-18T11:00:00Z',
    }], [], [{ id: 3, name: 'Atlas' } as Engineer])
    const dialog = within(await screen.findByRole('dialog'))
    await dialog.findByText('桌面写的评论')
    const moved = await dialog.findByText(/moved the task from/)
    expect(moved.parentElement).toHaveTextContent('Atlas moved the task')
    expect(dialog.getAllByText('Atlas').length).toBeGreaterThanOrEqual(2)
    expect(dialog.queryByText(actor)).toBeNull()
    expect(dialog.queryByText(/desktop-/)).toBeNull()
  })

  it('评论里人写的显示为「我」，不出现原始的 human；agent 显示自己的名字加 Agent', async () => {
    const at = '2026-11-18T10:00:00Z'
    const comment = { board_id: 1, card_id: 1, created_at: at, updated_at: at }
    openBoardWithCard({
      ...baseDetail,
      comments: [
        { ...comment, id: 1, author_kind: 'human', author: 'human', body: '人写的评论' },
        { ...comment, id: 2, author_kind: 'agent', author: 'codex', body: 'agent 写的评论' },
        { ...comment, id: 3, author_kind: 'system', author: 'system', body: '系统写的评论' },
      ],
    } as typeof baseDetail)
    const dialog = await screen.findByRole('dialog')
    await within(dialog).findByText('人写的评论')
    expect(within(dialog).getByText(en.card.comment.human)).toBeInTheDocument()
    expect(within(dialog).queryByText('human')).toBeNull()
    expect(within(dialog).getByText('codex')).toBeInTheDocument()
    expect(within(dialog).getByText(en.card.comment.agent)).toBeInTheDocument()
    expect(within(dialog).getByText(en.card.comment.system)).toBeInTheDocument()
    expect(within(dialog).queryByText('system')).toBeNull()
  })

  it('评论未满一分钟时显示刚刚，满一分钟后恢复为相对时间', async () => {
    vi.useFakeTimers({ toFake: ['Date'] })
    const now = new Date(2026, 0, 1, 13, 38).getTime()
    vi.setSystemTime(now)
    await i18n.changeLanguage('zh-CN')
    const recent = new Date(now - 59_000).toISOString()
    const older = new Date(now - 60_000).toISOString()
    openBoardWithCard({
      ...baseDetail,
      comments: [
        { id: 1, board_id: 1, card_id: 1, author_kind: 'human', author: 'human', body: '59 秒', created_at: recent, updated_at: recent },
        { id: 2, board_id: 1, card_id: 1, author_kind: 'human', author: 'human', body: '60 秒', created_at: older, updated_at: older },
      ],
    }, [
      { id: 9, board_id: 1, card_id: 1, type: 'card.moved', actor_kind: 'agent', actor: 'codex', payload: { from: 'Alpha', to: 'Beta' }, created_at: recent },
    ])
    const dialog = within(await screen.findByRole('dialog'))
    const timeFor = (body: HTMLElement) => body.closest('li')?.querySelector('time')
    const recentTime = timeFor(await dialog.findByText('59 秒', { selector: 'p' }))
    expect(recentTime).toHaveTextContent('刚刚')
    expect(recentTime).toHaveAttribute('datetime', recent)
    expect(recentTime).toHaveAttribute('title', formatDateTime(recent, 'zh-CN'))
    expect(timeFor(dialog.getByText('60 秒', { selector: 'p' }))).toHaveTextContent('1分钟前')
    expect(timeFor(await dialog.findByText(/Alpha/))).toHaveTextContent('59秒钟前')
    vi.setSystemTime(now + 1000)
    await waitFor(() => expect(recentTime).toHaveTextContent('1分钟前'))
  })

  it('弹窗内同时有属性区、描述与评论', async () => {
    openBoardWithCard(baseDetail)
    const dialog = await screen.findByRole('dialog')
    await within(dialog).findByLabelText(en.card.field.title)
    expect(within(dialog).getByText(en.card.field.priority)).toBeInTheDocument()
    expect(within(dialog).getByRole('button', { name: en.card.descEdit })).toBeInTheDocument()
    expect(within(dialog).getByText(en.card.timeline.title)).toBeInTheDocument()
  })

  it('「评论和活动」把评论和这个任务的事件按时间排在一起，可收起详情', async () => {
    const at = '2026-11-18T10:00:00Z'
    const later = '2026-11-18T11:00:00Z'
    const api = openBoardWithCard(
      {
        ...baseDetail,
        comments: [{ id: 1, board_id: 1, card_id: 1, author_kind: 'human', author: 'human', body: '一条评论', created_at: at, updated_at: at }],
      } as typeof baseDetail,
      [{ id: 9, board_id: 1, card_id: 1, type: 'card.moved', actor_kind: 'agent', actor: 'codex', payload: { from: 'Alpha', to: 'Beta' }, created_at: later }],
    )
    const dialog = await screen.findByRole('dialog')
    expect(await within(dialog).findByText('一条评论')).toBeInTheDocument()
    expect(await within(dialog).findByText(/Alpha/)).toBeInTheDocument()
    const call = api.calls.find((c) => c.path.endsWith('/activity'))
    expect(call?.query.get('card_id')).toBe('1')
    expect(call?.query.get('types')).toContain('card.moved')

    await userEvent.click(within(dialog).getByRole('button', { name: en.card.timeline.hideDetails }))
    expect(within(dialog).queryByText(/Alpha/)).toBeNull()
    expect(within(dialog).getByText('一条评论')).toBeInTheDocument()
    expect(within(dialog).getByRole('button', { name: en.card.timeline.showDetails })).toBeInTheDocument()
  })

  it('卡片活动显示桌面领取事件中的工程师名', async () => {
    openBoardWithCard(baseDetail, [{
      id: 9, board_id: 1, card_id: 1, type: 'card.claimed', actor_kind: 'agent',
      actor: 'desktop-5xfr3jfu5z2sitwvgckxdkj3n6', payload: { engineer_id: 1, engineer_name: 'Atlas' },
      created_at: '2026-11-18T11:00:00Z',
    }])
    const dialog = within(await screen.findByRole('dialog'))
    const action = await dialog.findByText(en.activity.event.cardClaimed)
    expect(action.parentElement).toHaveTextContent('Atlas claimed the task')
  })

  // 打开有未读评论的任务时，已读请求和时间线的活动请求几乎同时发出：
  // 已读请求对同一张任务只能发一次，乐观清零也不能把正在加载的活动中止，否则时间线里的领取事件会悄悄缺失。
  it('打开有未读评论的任务：只发一次已读请求，活动里的领取事件照常显示', async () => {
    const readRoute = 'POST /api/v1/cards/:id/read'
    const api = openBoardWithCard(baseDetail, [{
      id: 9, board_id: 1, card_id: 1, type: 'card.claimed', actor_kind: 'agent',
      actor: 'Atlas', payload: { engineer_id: 1, engineer_name: 'Atlas' },
      created_at: '2026-11-18T11:00:00Z',
    }], [], [], 3)
    const dialog = within(await screen.findByRole('dialog'))
    expect(await dialog.findByText(en.activity.event.cardClaimed)).toBeInTheDocument()
    await waitFor(() => expect(api.count(readRoute)).toBeGreaterThan(0))
    // 多留一点时间，让可能的重复请求有机会发出来
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 50))
    })
    expect(api.count(readRoute)).toBe(1)
  })

  it('「评论和活动」里改了描述的那条带「查看变更」，点开在任务弹窗上叠一层左右对比', async () => {
    const api = openBoardWithCard(baseDetail, [
      {
        id: 9,
        board_id: 1,
        card_id: 1,
        type: 'card.updated',
        actor_kind: 'human',
        actor: 'human',
        payload: { key: 'SLATE-1', title: '详情卡', fields: ['description'], description_change_id: 4 },
        created_at: '2026-11-18T11:00:00Z',
      },
    ])
    api.set('GET /api/v1/cards/:id/changes/:id', {
      id: 4,
      board_id: 1,
      card_id: 1,
      field: 'description',
      old_value: '旧内容',
      new_value: '新内容',
      actor_kind: 'human',
      actor: 'human',
      created_at: '2026-11-18T11:00:00Z',
      previous_at: '2026-11-18T08:00:00Z',
    })
    const dialog = await screen.findByRole('dialog')
    await userEvent.click(await within(dialog).findByRole('button', { name: en.activity.change.link }))
    const diff = await screen.findByRole('dialog', { name: en.activity.change.title })
    expect(await within(diff).findByText(formatDateTime('2026-11-18T08:00:00Z', 'en'))).toBeInTheDocument()
    expect(api.calls.filter((c) => c.path === '/api/v1/cards/1/changes/4')).toHaveLength(1)

    // Esc 只关掉最上面的对比弹窗，任务弹窗还在
    await userEvent.keyboard('{Escape}')
    await waitFor(() => expect(screen.queryByRole('dialog', { name: en.activity.change.title })).toBeNull())
    expect(screen.getByRole('dialog')).toBeInTheDocument()
  })

  // 打开一个详情请求会失败的任务，用来检查弹窗对不同失败原因的提示
  function openBoardWithBrokenDetail(detail: () => { status?: number; body?: unknown }) {
    installFakeEventSource()
    installFakeApi({
      'GET /api/v1/boards/:id/snapshot': makeSnapshot({ cards: [makeCard({ id: 1 })] }),
      'GET /api/v1/cards/:id': detail,
    })
    renderApp(
      <Routes>
        <Route path="/b/:boardId" element={<BoardPage />} />
      </Routes>,
      { route: '/b/1?card=1' },
    )
  }

  it('服务端说任务不存在（404）时提示任务已被删除', async () => {
    openBoardWithBrokenDetail(() => ({ status: 404, body: { reason: 'ErrCardNotFound', msg: '没有' } }))
    const dialog = await screen.findByRole('dialog')
    expect(await within(dialog).findByText(en.card.notFound)).toBeInTheDocument()
  })

  it('断网时如实提示连不上服务器，不说任务已被删除', async () => {
    openBoardWithBrokenDetail(() => {
      throw new TypeError('Failed to fetch')
    })
    const dialog = await screen.findByRole('dialog')
    expect(await within(dialog).findByText(en.errors.ErrNetwork)).toBeInTheDocument()
    expect(within(dialog).queryByText(en.card.notFound)).toBeNull()
  })

  it('服务器出错（500）时也不说任务已被删除', async () => {
    openBoardWithBrokenDetail(() => ({ status: 500, body: { reason: 'ErrInternal', msg: '服务器出错了' } }))
    const dialog = await screen.findByRole('dialog')
    expect(await within(dialog).findByText(en.errors.ErrInternal)).toBeInTheDocument()
    expect(within(dialog).queryByText(en.card.notFound)).toBeNull()
  })
})
