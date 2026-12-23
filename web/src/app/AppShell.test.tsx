import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useLocation } from 'react-router-dom'
import { afterEach, describe, expect, it, vi } from 'vitest'
import i18n from '@/i18n'
import { en } from '@/i18n/locales/en'
import { ja } from '@/i18n/locales/ja'
import { installFakeApi } from '@/test/fakeApi'
import { makeBoard, makeSnapshot } from '@/test/factories'
import { THEME_KEY } from '@/lib/theme-context'
import { renderApp } from '@/test/renderApp'
import { AppRoutes } from './AppRoutes'

// 显示当前地址，用来断言跳转
function LocationProbe() {
  const { pathname, search } = useLocation()
  return (
    <output data-testid="location">
      {pathname}
      {search}
    </output>
  )
}

const connectStub = {
  base_url: 'http://127.0.0.1:7070',
  mcp_url: 'http://127.0.0.1:7070/mcp',
  install_url: 'http://127.0.0.1:7070/install.md',
  skill_url: 'http://127.0.0.1:7070/skills/slate-kanban/SKILL.md',
  loop_prompt: 'loop',
  watch_notes: [],
  hosts: [
    {
      id: 'cursor',
      name: 'Cursor',
      mcp: [{ kind: 'worker', title: '工作', lang: 'sh', code: 'mcp' }],
      skill: [],
      watch: [],
    },
  ],
}

const boards = [makeBoard({ id: 1, name: 'Slate', slug: 'SLATE' }), makeBoard({ id: 2, name: '官网', slug: 'WEB' })]

// 渲染完整应用，假服务端提供看板列表；auth 是访问口令的状态，默认没有启用口令
function setup(route = '/', auth = { required: false, authenticated: true }, projects = boards) {
  const api = installFakeApi({
    'GET /api/v1/boards': projects,
    'GET /api/v1/auth/status': auth,
    'GET /api/v1/connect': connectStub,
  })
  renderApp(
    <>
      <AppRoutes />
      <LocationProbe />
    </>,
    { route },
  )
  return api
}

async function openSettings() {
  await userEvent.click(await screen.findByRole('button', { name: en.nav.settings }))
  return within(await screen.findByRole('dialog', { name: en.nav.settings }))
}

describe('AppShell', () => {
  it('opens the global token usage route from the sidebar', async () => {
    const api = setup('/')
    api.set('GET /api/v1/usage', { from: '2026-11-24', to: '2026-12-23', timezone: 'UTC', total: { runs: 0, known_runs: 0 }, days: [], groups: [] })
    await userEvent.click(await screen.findByRole('link', { name: en.usage.title }))
    expect(await screen.findByRole('heading', { name: en.usage.title })).toBeInTheDocument()
    expect(screen.getByTestId('location')).toHaveTextContent('/usage')
  })
  it('待审核合计所有项目的实际数量，零项隐藏', async () => {
    setup('/', undefined, boards.map((board,i)=>({...board,review_count:i+5})))
    const nav = within(await screen.findByRole('navigation'))
    expect(await nav.findByRole('link', {name: new RegExp(en.nav.review+'.*11')})).toHaveTextContent('11')
  })

  it('没有待审核时只显示菜单文字', async () => {
    setup('/')
    const nav = within(await screen.findByRole('navigation'))
    await nav.findByRole('link', {name:'官网'})
    expect(nav.getByRole('link', {name:en.nav.review})).toHaveTextContent(en.nav.review)
  })

  it('在侧边栏当前项目旁打开项目设置', async () => {
    setup('/b/2')
    const nav = within(await screen.findByRole('navigation'))
    const project = await nav.findByRole('link', { name: '官网' })
    const settings = nav.getByRole('link', { name: en.board.settings })
    expect(project.parentElement).toBe(settings.parentElement)
    await userEvent.click(settings)
    await waitFor(() => expect(screen.getByTestId('location')).toHaveTextContent('/b/2/settings'))
    expect(screen.getByRole('link', { name: en.board.settings })).toHaveAttribute('aria-current', 'page')
  })

  it('从 Agent 页面点击项目旁的加号创建项目，成功后关闭对话框并跳转', async () => {
    const api = setup('/agents')
    const created = makeBoard({ id: 3, name: 'New project', slug: 'NEW' })
    api.set('POST /api/v1/boards', makeSnapshot(created))
    const nav = within(await screen.findByRole('navigation'))
    await userEvent.click(nav.getByRole('button', { name: en.boards.new }))
    const dialog = await screen.findByRole('dialog', { name: en.boards.create.title })
    await userEvent.type(within(dialog).getByLabelText(en.boards.create.name), created.name)
    api.set('GET /api/v1/boards', [...boards, created])
    await userEvent.click(within(dialog).getByRole('button', { name: en.boards.create.submit }))
    await waitFor(() => expect(screen.getByTestId('location')).toHaveTextContent('/b/3'))
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    expect(await nav.findByRole('link', { name: created.name })).toHaveAttribute('aria-current', 'page')
  })

  it('右键项目入口打开新会话', async () => {
    setup('/agents')
    const nav = within(await screen.findByRole('navigation'))
    fireEvent.contextMenu(nav.getByRole('link', { name: en.nav.boards }))
    await userEvent.click(await screen.findByRole('menuitem', { name: en.chat.new }))
    await waitFor(() => expect(screen.getByTestId('location')).toHaveTextContent('/chat'))
  })

  it('新会话使用右键的项目', async () => {
    setup('/b/1')
    const nav = within(await screen.findByRole('navigation'))
    fireEvent.contextMenu(await nav.findByRole('link', {name:'官网'}))
    await userEvent.click(await screen.findByRole('menuitem', {name:en.chat.new}))
    await waitFor(() => expect(screen.getByTestId('location')).toHaveTextContent('/chat?board=2'))
  })

  it('右键未选中的项目可新建会话或打开该项目的设置', async () => {
    setup('/b/1')
    const nav = within(await screen.findByRole('navigation'))
    const project = await nav.findByRole('link', { name: '官网' })
    fireEvent.contextMenu(project)
    const menu = await screen.findByRole('menu')
    expect(within(menu).getByRole('menuitem', { name: en.chat.new })).toBeInTheDocument()
    await userEvent.click(within(menu).getByRole('menuitem', { name: en.board.settings }))
    await waitFor(() => expect(screen.getByTestId('location')).toHaveTextContent('/b/2/settings'))
  })

  describe('桌面窗口拖动', () => {
    afterEach(() => {
      document.documentElement.removeAttribute('data-slate-mac')
      vi.unstubAllGlobals()
    })

    it('macOS 桌面端按住顶栏空白处可以拖动窗口，正文和右键不会拖动', async () => {
      document.documentElement.setAttribute('data-slate-mac', '')
      const invoke = vi.fn()
      vi.stubGlobal('_wails', { invoke })
      setup()
      const header = await screen.findByRole('banner')
      const main = screen.getByRole('main')

      fireEvent.doubleClick(header)
      expect(invoke.mock.calls).toEqual([['wails:drag:doubleclick']])
      invoke.mockClear()
      // 一次普通点击不拖动，按住并移动才将手势交给原生窗口。
      fireEvent.mouseDown(header, { button: 0, buttons: 1 })
      fireEvent.mouseUp(header, { button: 0, buttons: 0 })
      expect(invoke).not.toHaveBeenCalled()

      fireEvent.mouseDown(header, { button: 0, buttons: 1 })
      fireEvent.blur(window)
      fireEvent.mouseMove(header, { buttons: 1 })
      expect(invoke).not.toHaveBeenCalled()

      fireEvent.mouseDown(header, { button: 0, buttons: 1 })
      expect(invoke).not.toHaveBeenCalled()
      fireEvent.mouseMove(main, { buttons: 1 })
      fireEvent.mouseMove(main, { buttons: 1 })
      fireEvent.mouseUp(main, { button: 0 })
      expect(invoke.mock.calls).toEqual([['wails:drag']])

      fireEvent.mouseDown(header, { button: 0, buttons: 1 })
      fireEvent.mouseMove(header, { buttons: 1 })
      fireEvent.mouseUp(header, { button: 0 })
      fireEvent.mouseDown(header, { button: 2, buttons: 2 })
      fireEvent.mouseMove(header, { buttons: 2 })
      fireEvent.mouseUp(header, { button: 2 })
      fireEvent.mouseDown(main, { button: 0, buttons: 1 })
      fireEvent.mouseMove(header, { buttons: 1 })
      fireEvent.mouseUp(header, { button: 0 })
      expect(invoke.mock.calls).toEqual([['wails:drag'], ['wails:drag']])
    })

    it('macOS 桌面端侧栏按钮、项目链接、设置及弹窗仍能正常操作', async () => {
      document.documentElement.setAttribute('data-slate-mac', '')
      const invoke = vi.fn()
      vi.stubGlobal('_wails', { invoke })
      const user = userEvent.setup()
      setup()
      const header = await screen.findByRole('banner')
      const nav = within(await screen.findByRole('navigation'))
      const select = within(header).getByRole('button', { name: en.nav.collapseSidebar })
      fireEvent.doubleClick(select)
      expect(invoke).not.toHaveBeenCalled()
      fireEvent.mouseDown(select, { button: 0, buttons: 1 })
      fireEvent.mouseMove(header, { buttons: 1 })
      fireEvent.mouseUp(header, { button: 0 })
      await user.click(await nav.findByRole('link', { name: 'Slate' }))
      await waitFor(() => expect(screen.getByTestId('location')).toHaveTextContent('/b/1'))
      await user.click(nav.getByRole('link', { name: en.nav.agents }))
      await waitFor(() => expect(screen.getByTestId('location')).toHaveTextContent('/agents?project=slate'))
      await user.click(screen.getByRole('button', { name: en.nav.settings }))
      const dialog = await screen.findByRole('dialog', { name: en.nav.settings })
      fireEvent.mouseDown(dialog, { button: 0, buttons: 1 })
      fireEvent.mouseMove(dialog, { buttons: 1 })
      fireEvent.mouseUp(dialog, { button: 0 })
      await user.keyboard('{Escape}')
      await user.click(nav.getByRole('link', { name: en.nav.boards }))
      await waitFor(() => expect(screen.getByTestId('location')).toHaveTextContent(/^\/$/))
      expect(invoke).not.toHaveBeenCalled()
    })

    it('非 macOS 桌面端即使存在原生消息桥也不处理顶栏拖动', async () => {
      const invoke = vi.fn()
      vi.stubGlobal('_wails', { invoke })
      setup()
      const header = await screen.findByRole('banner')
      expect(fireEvent.mouseDown(header, { button: 0, buttons: 1 })).toBe(true)
      fireEvent.mouseMove(header, { buttons: 1 })
      fireEvent.mouseUp(header, { button: 0 })
      expect(invoke).not.toHaveBeenCalled()
    })

    it('原生消息桥尚未就绪时不拦截顶栏事件', async () => {
      document.documentElement.setAttribute('data-slate-mac', '')
      vi.stubGlobal('_wails', undefined)
      setup()
      expect(fireEvent.mouseDown(await screen.findByRole('banner'), { button: 0 })).toBe(true)
    })
  })

  it('有"跳到正文"链接，正文区域可以被它聚焦', async () => {
    setup()
    expect(await screen.findByRole('link', { name: en.nav.skipToContent })).toHaveAttribute('href', '#main')
    expect(screen.getByRole('main')).toHaveAttribute('id', 'main')
  })

  it('启用了访问口令且已登录时，设置里有退出按钮', async () => {
    setup('/', { required: true, authenticated: true })
    expect(screen.queryByRole('button', { name: en.auth.logout })).toBeNull()
    expect(await (await openSettings()).findByRole('button', { name: en.auth.logout })).toBeInTheDocument()
  })

  it('没有启用访问口令时，设置里没有退出按钮', async () => {
    const api = setup()
    const dialog = await openSettings()
    await waitFor(() => expect(api.count('GET /api/v1/auth/status')).toBe(1))
    expect(dialog.queryByRole('button', { name: en.auth.logout })).toBeNull()
  })

  it('切换语言：界面文字、<html lang>、i18n 当前语言一起变', async () => {
    setup()
    const select = (await openSettings()).getByRole('combobox', { name: en.language.label })
    await userEvent.selectOptions(select, 'ja')
    expect(await screen.findByRole('dialog', { name: ja.nav.settings })).toBeInTheDocument()
    await userEvent.keyboard('{Escape}')
    expect(await screen.findByRole('heading', { name: ja.boards.title })).toBeInTheDocument()
    expect(document.documentElement.lang).toBe('ja')
    expect(i18n.language).toBe('ja')
  })

  it('语言下拉里四种语言都用自己的文字显示', async () => {
    setup()
    const select = (await openSettings()).getByRole('combobox', { name: en.language.label })
    const options = within(select).getAllByRole('option')
    expect(options.map((o) => o.textContent)).toEqual(['简体中文', '繁體中文', 'English', '日本語'])
  })

  it('切换到深色主题：<html> 带上 dark 类', async () => {
    localStorage.setItem(THEME_KEY, 'light')
    setup()
    const themeSelect = (await openSettings()).getByRole('combobox', { name: en.theme.label })
    await userEvent.selectOptions(themeSelect, 'dark')
    await waitFor(() => expect(document.documentElement).toHaveClass('dark'))
  })

  it('侧边栏列出多个项目，可以直接切换项目或回到列表', async () => {
    setup('/b/2')
    const nav = within(await screen.findByRole('navigation'))
    expect(await nav.findByRole('link', { name: '官网' })).toHaveAttribute('aria-current', 'page')
    await userEvent.click(nav.getByRole('link', { name: 'Slate' }))
    await waitFor(() => expect(screen.getByTestId('location')).toHaveTextContent('/b/1'))
    expect(nav.getByRole('link', { name: 'Slate' })).toHaveAttribute('aria-current', 'page')
    await userEvent.click(nav.getByRole('link', { name: en.nav.boards }))
    await waitFor(() => expect(screen.getByTestId('location')).toHaveTextContent(/^\/$/))
    expect(nav.getByRole('link', { name: en.nav.boards })).toHaveAttribute('aria-current', 'page')
  })

  it('标题栏只有侧栏开关，可以收起和恢复导航', async () => {
    setup('/')
    const header = within(await screen.findByRole('banner'))
    const toggle = header.getByRole('button', { name: en.nav.collapseSidebar })
    expect(header.getAllByRole('button')).toEqual([toggle])
    expect(header.queryByRole('link')).toBeNull()
    expect(toggle).toHaveAttribute('aria-expanded', 'true')
    await userEvent.click(toggle)
    expect(toggle).toHaveAttribute('aria-expanded', 'false')
    expect(document.getElementById('app-sidebar')).toHaveAttribute('inert')
    await userEvent.click(header.getByRole('button', { name: en.nav.expandSidebar }))
    expect(toggle).toHaveAttribute('aria-expanded', 'true')
    expect(document.getElementById('app-sidebar')).not.toHaveAttribute('inert')
  })

  it('在 agent 页面时，agent 链接标为当前页', async () => {
    setup('/agents')
    const link = await screen.findByRole('link', { name: en.nav.agents })
    expect(link).toHaveAttribute('aria-current', 'page')
  })

  it('当前接入页链接保留 URL 绑定的看板', async () => {
    setup('/agents?project=slate')
    const link = await screen.findByRole('link', { name: en.nav.agents })
    expect(link).toHaveAttribute('href', '/agents?project=slate')
  })

  it('在看板页时，agent 链接带上当前看板的 project 参数', async () => {
    setup('/b/1')
    await within(screen.getByRole('navigation')).findByRole('link', { name: 'Slate' })
    const link = await screen.findByRole('link', { name: en.nav.agents })
    await waitFor(() => expect(link).toHaveAttribute('href', '/agents?project=slate'))
  })

  it('在首页时，agent 链接不带 project 参数', async () => {
    setup('/')
    const link = await screen.findByRole('link', { name: en.nav.agents })
    expect(link).toHaveAttribute('href', '/agents')
  })

  it('从看板页点 agent 进入带 project 且可切换看板', async () => {
    setup('/b/1')
    const link = await screen.findByRole('link', { name: en.nav.agents })
    await userEvent.click(link)
    await waitFor(() => expect(screen.getByTestId('location')).toHaveTextContent('/agents?project=slate'))
    const select = await screen.findByRole('combobox', { name: en.agents.watch.board })
    expect(select).toBeEnabled()
    await waitFor(() => expect(select).toHaveValue('1'))
  })

  it('地址不存在时显示 404 并能回到列表', async () => {
    setup('/nowhere')
    expect(await screen.findByRole('heading', { name: en.notFound.title })).toBeInTheDocument()
    await userEvent.click(screen.getByRole('link', { name: en.notFound.home }))
    expect(await screen.findByRole('heading', { name: en.boards.title })).toBeInTheDocument()
  })
})
