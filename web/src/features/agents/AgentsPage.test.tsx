import { act, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { en } from '@/i18n/locales/en'
import i18n from '@/i18n'
import { DispatchSidebar } from './DesktopDispatch'
import AgentsPage from '@/features/agents/AgentsPage'
import type { ConnectGuide, Engineer } from '@/lib/api/types'
import { installFakeApi, type FakeCall, type FakeHandler } from '@/test/fakeApi'
import { makeBoard } from '@/test/factories'
import { renderApp } from '@/test/renderApp'
import type { DispatchProfile, DispatchState } from './useDispatchSettings'

afterEach(() => {
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

/** 接入页底部的培养区块会读工程师列表，所以每个用例默认返回空列表 */
function installAgentsApi(routes: Record<string, FakeHandler>) {
  return installFakeApi({ 'GET /api/v1/engineers': [], ...routes })
}

const loopPrompt = '守候 Slate 看板「<看板名>」：调用 get_board 读取返回里的 watch_prompt，照它做。'
const sameName = "官网 $& '改版"
const eventWatchCommand = (host: string, name = host) =>
  `python "slate-watch.py" --url "http://127.0.0.1:7070/mcp" --board "<看板编号>" --name "${name}" --project "<项目目录>" --host ${host}`
const boundPrompt = (id: number) => `守候 Slate 看板「${sameName}」：调用 get_board({"board_id":${id},"delta":false,"include_watch_prompt":true}) 读取返回里的 watch_prompt，照它做。`

const guide: ConnectGuide = {
  base_url: 'http://127.0.0.1:7070',
  mcp_url: 'http://127.0.0.1:7070/mcp',
  install_url: 'http://127.0.0.1:7070/install.md',
  skill_url: 'http://127.0.0.1:7070/skills/slate-kanban/SKILL.md',
  loop_prompt: loopPrompt,
  watch_notes: [],
  hosts: [
    {
      id: 'cursor',
      name: 'Cursor',
      mcp: [
        { kind: 'worker', title: '工作', lang: 'sh', code: 'cursor mcp --name=test' },
        { kind: 'manager', title: '管理', lang: 'sh', code: 'cursor mcp --role=manager' },
      ],
      skill: [{ kind: 'skill', title: 'skill', lang: 'sh', code: 'ln -s skill' }],
      watch: [
        { kind: 'event-watch', title: '启动', lang: 'sh', code: eventWatchCommand('cursor') },
        { kind: 'loop', title: '定时', lang: 'sh', code: `/loop 5m ${loopPrompt}` },
      ],
    },
    {
      id: 'claude-code',
      name: 'Claude Code',
      mcp: [],
      skill: [],
      watch: [
        { kind: 'event-watch', title: '启动', lang: 'sh', code: eventWatchCommand('claude', 'claude-code') },
        { kind: 'watch', title: '前台', lang: 'sh', code: `claude\n/loop 5m ${loopPrompt}` },
      ],
    },
    {
      id: 'codex',
      name: 'Codex',
      mcp: [],
      skill: [],
      watch: [{ kind: 'event-watch', title: '启动', lang: 'sh', code: eventWatchCommand('codex') }],
    },
  ],
}

const boards = [
  makeBoard({ id: 1, name: sameName, slug: 'WEB' }),
  makeBoard({ id: 2, name: sameName, slug: 'SLATE' }),
]

const promptTab = `Method 1 ${en.agents.methods.prompt}`
const manualTab = `Method 2 ${en.agents.methods.manual}`
const desktopTab = `Method 1 ${en.agents.methods.desktop}`

describe('AgentsPage', () => {
  it('双会话实验按项目保存，仅允许真实可用项目启用，不影响全局开关', async () => {
    const user = userEvent.setup()
    const bridge = '/dispatch-dual-session'
    const title = 'Dual-session experimental mode'
    let state: DispatchState = {
      config: { profiles: {}, enabled: false },
      hosts: [], status: {}, engineers: [],
      dual_session_eligible_projects: { 1: true, 2: false },
    }
    const api = installAgentsApi({
      'GET /api/v1/connect': guide,
      'GET /api/v1/boards': [makeBoard({ id: 1, name: 'Web' }), makeBoard({ id: 2, name: 'Slate' })],
      [`GET ${bridge}`]: () => ({ body: state }),
      [`PATCH ${bridge}`]: (call: FakeCall) => {
        expect(call.query.get('dual_session')).toBe('1')
        expect(call.body).toEqual({ enabled: !state.config.dual_session_projects?.[1] })
        state = { ...state, config: { ...state.config, dual_session_projects: { 1: (call.body as { enabled: boolean }).enabled } } }
        return { body: state }
      },
    })
    vi.stubGlobal('slateDesktopDispatch', bridge)
    renderApp(<AgentsPage />, { route: '/agents' })
    const valid = await screen.findByRole('switch', { name: `Web · ${title}` })
    expect(valid).not.toBeChecked()
    expect(valid).toBeEnabled()
    const invalid = screen.getByRole('switch', { name: `Slate · ${title}` })
    expect(invalid).toBeDisabled()
    expect(invalid).not.toBeChecked()
    await user.click(invalid)
    expect(api.count(`PATCH ${bridge}`)).toBe(0)
    await user.click(valid)
    await vi.waitFor(() => expect(valid).toBeChecked())
    expect(screen.getByRole('switch', { name: en.agents.methods.desktop })).not.toBeChecked()
    await user.click(valid)
    await vi.waitFor(() => expect(valid).not.toBeChecked())
    expect(api.count(`PATCH ${bridge}`)).toBe(2)
    expect(api.count(`PUT ${bridge}`)).toBe(0)
  })

  it('旧后端没有明确支持字段不显示实验开关，旧调度仍可切换', async () => {
    const bridge = '/dispatch-dual-legacy'
    let state: DispatchState = { config: { profiles: {}, enabled: false }, hosts: [], status: {}, engineers: [] }
    const api = installAgentsApi({
      'GET /api/v1/connect': guide,
      'GET /api/v1/boards': boards,
      [`GET ${bridge}`]: () => ({ body: state }),
      [`PATCH ${bridge}`]: (call: FakeCall) => {
        expect(call.query.get('project')).toBe('1')
        state = { ...state, config: { ...state.config, disabled_projects: { 1: true } } }
        return { body: state }
      },
    })
    vi.stubGlobal('slateDesktopDispatch', bridge)
    renderApp(<AgentsPage />, { route: '/agents' })
    const project = (await screen.findAllByRole('switch', { name: `${sameName} · ${en.agents.methods.desktop}` }))[0]
    await vi.waitFor(() => expect(project).toBeEnabled())
    expect(screen.queryByText('Dual-session experimental mode')).not.toBeInTheDocument()
    await userEvent.click(project)
    await vi.waitFor(() => expect(project).not.toBeChecked())
    expect(api.count(`PATCH ${bridge}`)).toBe(1)
  })

  it('实验配置保存失败不乐观展示启用；资格丢失时仍能清除旧偏好', async () => {
    const user = userEvent.setup()
    const bridge = '/dispatch-dual-failure'
    const title = 'Dual-session experimental mode'
    let state: DispatchState = {
      config: { profiles: {}, enabled: false, dual_session_projects: { 2: true } },
      hosts: [], status: {}, engineers: [],
      dual_session_eligible_projects: { 1: true, 2: false },
    }
    const api = installAgentsApi({
      'GET /api/v1/connect': guide,
      'GET /api/v1/boards': [makeBoard({ id: 1, name: 'Web' }), makeBoard({ id: 2, name: 'Slate' })],
      [`GET ${bridge}`]: () => ({ body: state }),
      [`PATCH ${bridge}`]: (call: FakeCall) => {
        if (call.query.get('dual_session') === '1') return { status: 400, body: { code: 'dual_session_unavailable' } }
        expect(call.query.get('dual_session')).toBe('2')
        expect(call.body).toEqual({ enabled: false })
        state = { ...state, config: { ...state.config, dual_session_projects: {} } }
        return { body: state }
      },
    })
    vi.stubGlobal('slateDesktopDispatch', bridge)
    renderApp(<AgentsPage />, { route: '/agents' })
    const valid = await screen.findByRole('switch', { name: `Web · ${title}` })
    await user.click(valid)
    expect(await screen.findByRole('alert')).toHaveTextContent('requires Codex app-server')
    expect(valid).not.toBeChecked()
    const invalid = screen.getByRole('switch', { name: `Slate · ${title}` })
    expect(invalid).toBeDisabled()
    expect(invalid).not.toBeChecked()
    await user.click(screen.getByRole('button', { name: 'Clear saved preference' }))
    await vi.waitFor(() => expect(screen.queryByRole('button', { name: 'Clear saved preference' })).not.toBeInTheDocument())
    expect(api.count(`PATCH ${bridge}`)).toBe(2)
  })

  it('双会话实验配置始终以服务端的实际资格为准，并提供四种语言', async () => {
    const bridge = '/dispatch-dual-refresh'
    let state: DispatchState = {
      config: { profiles: {}, enabled: false, dual_session_projects: { 1: true } },
      hosts: [], status: {}, engineers: [],
      dual_session_eligible_projects: { 1: true },
    }
    installAgentsApi({
      'GET /api/v1/connect': guide,
      'GET /api/v1/boards': [makeBoard({ id: 1, name: 'Web' })],
      [`GET ${bridge}`]: () => ({ body: state }),
    })
    vi.stubGlobal('slateDesktopDispatch', bridge)
    const { queryClient } = renderApp(<AgentsPage />, { route: '/agents' })
    const names = {
      'zh-CN': '双会话实验模式',
      'zh-TW': '雙會話實驗模式',
      ja: 'デュアルセッション実験モード',
      en: 'Dual-session experimental mode',
    } as const
    try {
      for (const lang of ['zh-CN', 'zh-TW', 'ja', 'en'] as const) {
        await act(async () => { await i18n.changeLanguage(lang) })
        expect(await screen.findByRole('switch', { name: `Web · ${names[lang]}` })).toBeChecked()
      }
      state = { ...state, dual_session_eligible_projects: { 1: false } }
      await act(async () => { await queryClient.invalidateQueries({ queryKey: ['desktop-dispatch', bridge] }) })
      const toggle = screen.getByRole('switch', { name: `Web · ${names.en}` })
      await vi.waitFor(() => expect(toggle).not.toBeChecked())
      expect(toggle).toBeDisabled()
      expect(screen.getByRole('button', { name: 'Clear saved preference' })).toBeEnabled()
    } finally {
      await act(async () => { await i18n.changeLanguage('en') })
    }
  })

  it('在网页上用键盘切换两种接入方式，每次只显示一种', async () => {
    const user = userEvent.setup()
    installAgentsApi({ 'GET /api/v1/connect': guide, 'GET /api/v1/boards': boards })
    renderApp(<AgentsPage />, { route: '/agents' })

    const prompt = await screen.findByRole('tab', { name: promptTab, selected: true })
    expect(screen.queryByRole('tab', { name: desktopTab })).not.toBeInTheDocument()
    expect(screen.getByRole('tabpanel', { name: promptTab })).toHaveTextContent('http://127.0.0.1:7070/install.md')
    expect(screen.queryByRole('tabpanel', { name: manualTab })).not.toBeInTheDocument()

    await user.tab()
    expect(prompt).toHaveFocus()
    await user.keyboard('{ArrowRight}')
    expect(screen.getByRole('tab', { name: manualTab, selected: true })).toHaveFocus()
    expect(screen.getByRole('tabpanel', { name: manualTab })).toHaveTextContent('cursor mcp --name=test')
    expect(screen.queryByRole('tabpanel', { name: promptTab })).not.toBeInTheDocument()
  })

  it('桌面桥接就绪后按工程师显示全局调度，培养页补选模型后才可启用', async () => {
    const user = userEvent.setup()
    const bridge = '/desktop-dispatch-fixture'
    const atlas: Engineer = { id: 12, name: 'Atlas', kind: 'dev', prompt: 'Develop', avatar: 'a', shelved: false }
    const selected = { host: 'codex', model: 'gpt-test', effort: 'high' }
    let state: DispatchState = {
      config: { profiles: { 12: { host: 'codex', model: '', effort: '' } }, enabled: false },
      hosts: [{ id: 'codex', name: 'Codex', available: true, efforts: ['low', 'medium', 'high', 'xhigh'] }],
      status: { 12: { available: false, state: 'idle' } },
      engineers: [atlas],
    }
    const api = installAgentsApi({
      'GET /api/v1/connect': guide,
      'GET /api/v1/boards': boards,
      'GET /api/v1/engineers': [atlas],
      'PATCH /api/v1/engineers/:id': atlas,
      [`GET ${bridge}`]: (call: FakeCall) => ({
        body: call.query.has('host') ? [{ id: 'gpt-test', efforts: ['low', 'high'] }] : state,
      }),
      [`PATCH ${bridge}`]: (call: FakeCall) => {
        expect(call.query.get('engineer_id')).toBe('12')
        expect(call.body).toEqual(selected)
        state = { ...state, config: { ...state.config, profiles: { 12: selected } }, status: { 12: { available: true, state: 'idle' } } }
        return { body: state }
      },
      [`PUT ${bridge}`]: (call: FakeCall) => {
        expect(call.body).toEqual({ enabled: true })
        state = { ...state, config: { ...state.config, enabled: true } }
        return { body: state }
      },
    })
    renderApp(<><DispatchSidebar /><AgentsPage /></>, { route: '/agents' })
    await screen.findByRole('tab', { name: promptTab })
    expect(screen.queryByRole('tab', { name: desktopTab })).not.toBeInTheDocument()

    act(() => {
      vi.stubGlobal('slateDesktopDispatch', bridge)
      window.dispatchEvent(new Event('slate-desktop-dispatch'))
    })
    expect(await screen.findByRole('tab', { name: desktopTab, selected: true })).toBeInTheDocument()
    expect(screen.getByText(en.agents.methods.dispatchHint)).toBeVisible()
    const panel = screen.getByRole('tabpanel', { name: desktopTab })
    expect(await screen.findByText('Unavailable')).toBeInTheDocument()
    expect(within(panel).queryByText('Atlas')).not.toBeInTheDocument()
    for (const toggle of screen.getAllByRole('switch', {name:en.agents.methods.desktop})) expect(toggle).toBeDisabled()

    await user.click(await screen.findByRole('button', { name: en.common.edit }))
    const dialog = await screen.findByRole('dialog')
    expect(within(dialog).getByLabelText('Agent')).toHaveValue('codex')
    expect(within(dialog).getByLabelText('Model')).toHaveValue('')
    await vi.waitFor(() => expect(dialog.querySelector('datalist option[value="gpt-test"]')).not.toBeNull())
    await user.type(within(dialog).getByLabelText('Model'), 'gpt-test')
    await user.selectOptions(within(dialog).getByLabelText('Effort'), 'high')
    expect(within(dialog).queryByRole('option', { name: 'xhigh' })).not.toBeInTheDocument()
    await user.click(within(dialog).getByRole('button', { name: en.common.save }))
    await vi.waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    expect(screen.getByText('Available')).toBeInTheDocument()
    expect(screen.getByText('Codex · gpt-test · high')).toBeInTheDocument()
    expect(api.count(`PATCH ${bridge}`)).toBe(1)

    await user.click(screen.getByRole('tab', { name: `Method 3 ${en.agents.methods.manual}` }))
    await user.click(screen.getByRole('tab', { name: desktopTab }))
    await user.click(within(screen.getByRole('tabpanel',{name:desktopTab})).getByRole('switch', { name: en.agents.methods.desktop }))
    await vi.waitFor(() => expect(screen.getAllByRole('switch', { name: en.agents.methods.desktop, checked:true })).toHaveLength(2))
    expect(api.count(`PUT ${bridge}`)).toBe(1)
  })

  it('全局调度已启用时显示调度开关，停用不覆盖工程师配置', async () => {
    const user = userEvent.setup()
    const bridge = '/desktop-dispatch-enabled'
    const atlas: Engineer = { id: 12, name: 'Atlas', kind: 'dev', prompt: 'Develop', avatar: 'a', shelved: false }
    let state: DispatchState = {
      config: { profiles: { 12: { host: 'codex', model: 'model-a', effort: 'high' } }, enabled: true },
      hosts: [{ id: 'codex', name: 'Codex', available: true, efforts: ['high'] }],
      status: { 12: { available: true, state: 'working', card_key: 'OTHER-3', board_id: 2 } },
      engineers: [atlas],
    }
    const api = installAgentsApi({
      'GET /api/v1/engineers': [atlas],
      'GET /api/v1/connect': guide,
      'GET /api/v1/boards': boards,
      [`GET ${bridge}`]: () => ({ body: state }),
      [`PUT ${bridge}`]: (call: FakeCall) => {
        expect(call.body).toEqual({ enabled: false })
        state = { ...state, config: { ...state.config, enabled: false } }
        return { body: state }
      },
    })
    vi.stubGlobal('slateDesktopDispatch', bridge)
    renderApp(<><DispatchSidebar /><AgentsPage /></>, { route: '/agents' })
    expect(await screen.findByRole('tab', { name: desktopTab, selected: true })).toBeInTheDocument()
    expect(screen.getByText(en.agents.methods.dispatchHint)).toBeVisible()
    const disable = (await screen.findAllByRole('switch', { name: en.agents.methods.desktop, checked: true }))[0]
    expect(disable).toBeEnabled()
    expect(screen.getAllByRole('switch',{name:en.agents.methods.desktop})).toHaveLength(2)
    expect(await screen.findByText('Working · OTHER-3')).toBeInTheDocument()
    expect(within(screen.getByRole('tabpanel', { name: desktopTab })).queryByText('Working · OTHER-3')).toBeNull()
    await user.click(disable)
    await vi.waitFor(() => expect(screen.getAllByRole('switch', { name: en.agents.methods.desktop, checked:false })).toHaveLength(2))
    expect(screen.getByText('Codex · model-a · high')).toBeInTheDocument()
    expect(api.count(`PUT ${bridge}`)).toBe(1)
  })

  it('全局启用被拒绝时按桌面桥接给出的原因提示', async () => {
    const user = userEvent.setup()
    const bridge = '/desktop-dispatch-reject'
    const state: DispatchState = {
      config: { profiles: { 12: { host: 'claude', model: 'sonnet', effort: 'high' } }, enabled: false },
      hosts: [{ id: 'claude', name: 'Claude Code', available: true, efforts: ['high'] }],
      status: { 12: { available: true, state: 'idle' } },
      engineers: [{ id: 12, name: 'Atlas', kind: 'dev', prompt: 'Develop', avatar: 'a', shelved: false }],
    }
    installAgentsApi({
      'GET /api/v1/connect': guide,
      'GET /api/v1/boards': boards,
      [`GET ${bridge}`]: state,
      [`PUT ${bridge}`]: () => ({ status: 400, body: { code: 'save' } }),
    })
    vi.stubGlobal('slateDesktopDispatch', bridge)
    renderApp(<><DispatchSidebar /><AgentsPage /></>, { route: '/agents' })
    const toggle = (await screen.findAllByRole('switch', { name: en.agents.methods.desktop }))[0]
    await vi.waitFor(() => expect(toggle).toBeEnabled())
    await user.click(toggle)
    expect(await screen.findByRole('alert')).toHaveTextContent('Check write access to the Slate configuration directory')
  })

  it('培养新工程师后按返回的 ID 保存本机配置，写入失败重试不重复创建', async () => {
    const user = userEvent.setup()
    const bridge = '/desktop-dispatch-create'
    const engineer: Engineer = { id: 54, name: 'Bob', kind: 'dev', prompt: 'New worker', avatar: 'b', shelved: false }
    let list: Engineer[] = []
    let state: DispatchState = {
      config: { profiles: {}, enabled: false },
      hosts: [{ id: 'pi', name: 'Pi', available: true, efforts: ['low', 'high'] }],
      status: {},
      engineers: [],
    }
    let attempts = 0
    const api = installAgentsApi({
      'GET /api/v1/connect': guide,
      'GET /api/v1/boards': boards,
      'GET /api/v1/engineers': () => ({ body: list }),
      'POST /api/v1/engineers': () => { list = [engineer]; return { body: engineer } },
      'PATCH /api/v1/engineers/:id': engineer,
      [`GET ${bridge}`]: (call: FakeCall) => ({ body: call.query.has('host') ? [] : state }),
      [`PATCH ${bridge}`]: (call: FakeCall) => {
        expect(call.query.get('engineer_id')).toBe('54')
        expect(call.body).toEqual({ host: 'pi', model: 'company/model', effort: 'high' })
        if (++attempts === 1) return { status: 400, body: { code: 'save' } }
        state = {
          ...state, engineers: [engineer],
          config: { ...state.config, profiles: { 54: call.body as DispatchProfile } },
          status: { 54: { available: true, state: 'idle' } },
        }
        return { body: state }
      },
    })
    vi.stubGlobal('slateDesktopDispatch', bridge)
    renderApp(<AgentsPage />, { route: '/agents' })
    await screen.findByRole('tab', { name: desktopTab })
    await user.click(await screen.findByRole('button', { name: en.agents.cultivate.action }))
    const dialog = await screen.findByRole('dialog')
    await user.type(within(dialog).getByLabelText(en.settings.engineers.name), engineer.name)
    await user.type(within(dialog).getByLabelText(en.settings.engineers.prompt), engineer.prompt)
    await user.selectOptions(within(dialog).getByLabelText('Agent'), 'pi')
    await user.type(within(dialog).getByLabelText('Model'), 'company/model')
    await user.selectOptions(within(dialog).getByLabelText('Effort'), 'high')
    await user.click(within(dialog).getByRole('button', { name: en.agents.cultivate.action }))
    expect(await within(dialog).findByRole('alert')).toHaveTextContent('Check write access')
    expect(within(dialog).getByLabelText('Model')).toHaveValue('company/model')
    await user.click(within(dialog).getByRole('button', { name: en.common.save }))
    await vi.waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument())
    expect(api.count('POST /api/v1/engineers')).toBe(1)
    expect(api.count(`PATCH ${bridge}`)).toBe(2)
  })

  it('渲染片段并按 kind 显示标题', async () => {
    installAgentsApi({ 'GET /api/v1/connect': guide })
    renderApp(<AgentsPage />, { route: '/agents' })
    await userEvent.click(await screen.findByRole('tab', { name: manualTab }))
    expect(screen.getByText(en.agents.snippets.worker)).toBeInTheDocument()
    expect(screen.getByText('cursor mcp --name=test')).toBeInTheDocument()
    expect(screen.getByText(en.agents.snippets.skill)).toBeInTheDocument()
    expect(screen.getByText(en.agents.managerHint)).toBeInTheDocument()
    expect(screen.queryByText('cursor mcp --role=manager')).not.toBeInTheDocument()
  })

  it('持续监听是可选步骤，手动接入显示独立的配置命令', async () => {
    installAgentsApi({ 'GET /api/v1/connect': guide })
    renderApp(<AgentsPage />, { route: '/agents' })
    expect(await screen.findByText(en.agents.watch.intro)).toHaveTextContent('Optional.')
    expect(await screen.findByText(en.agents.watch.how.push)).toBeInTheDocument()
    expect(screen.getByText(en.agents.watch.how.connect)).toBeInTheDocument()
    expect(screen.getByText(en.agents.watch.how.loop)).toBeInTheDocument()
    expect(screen.queryByText('cursor mcp --name=test')).not.toBeInTheDocument()
    await userEvent.click(screen.getByRole('tab', { name: manualTab }))
    const panel = within(screen.getByRole('tabpanel', { name: manualTab }))
    expect(panel.getByText(en.agents.skillOptional)).toBeVisible()
    expect(panel.getByText('cursor mcp --name=test')).toBeVisible()
    expect(panel.getByText(en.agents.watch.intro)).toBeVisible()
  })

  it('按宿主提供仅移除 Slate 工作和管理视图的说明及命令', async () => {
    const user = userEvent.setup()
    installAgentsApi({ 'GET /api/v1/connect': guide })
    renderApp(<AgentsPage />, { route: '/agents' })
    await user.click(await screen.findByRole('tab', { name: manualTab }))

    const cursor = screen.getByText(en.agents.uninstallMcp)
    expect(cursor.closest('details')).not.toHaveAttribute('open')
    await user.click(cursor)
    expect(screen.getByText(en.agents.uninstallMcpCursor)).toBeVisible()

    for (const [host, command] of [['Claude Code', 'claude mcp remove --scope user'], ['Codex', 'codex mcp remove']]) {
      await user.click(screen.getByRole('tab', { name: host }))
      const summary = screen.getByText(en.agents.uninstallMcp)
      await user.click(summary)
      const details = summary.closest('details')!
      const section = within(details)
      expect(section.getByText(`${command} slate`)).toBeVisible()
      expect(section.getByText(`${command} slate-manager`)).toBeVisible()
      const [copyWorker, copyManager] = section.getAllByRole('button', { name: en.common.copy })
      await user.click(copyWorker)
      expect(await navigator.clipboard.readText()).toBe(`${command} slate`)
      await user.click(copyManager)
      expect(await navigator.clipboard.readText()).toBe(`${command} slate-manager`)
    }
  })

  it('无 project 参数时，可以按 value 选择两个同名看板', async () => {
    installAgentsApi({ 'GET /api/v1/connect': guide, 'GET /api/v1/boards': boards })
    renderApp(<AgentsPage />, { route: '/agents' })
    const promptSelect = await screen.findByRole('combobox', { name: en.agents.watch.board })
    expect(screen.queryByRole('heading', { name: en.agents.watch.loopTitle })).not.toBeInTheDocument()
    await userEvent.selectOptions(promptSelect, '1')
    expect(screen.getByText(boundPrompt(1))).toBeInTheDocument()

    await userEvent.click(screen.getByRole('tab', { name: manualTab }))
    const manualSelect = screen.getByRole('combobox', { name: en.agents.watch.board })
    expect(manualSelect).toHaveValue('1')
    expect(screen.getByText(`/loop 5m ${boundPrompt(1)}`)).toBeInTheDocument()
    await userEvent.selectOptions(manualSelect, '2')
    expect(screen.getByText(boundPrompt(2))).toBeInTheDocument()
    expect(screen.getByText(`/loop 5m ${boundPrompt(2)}`)).toBeInTheDocument()
    expect(screen.queryByText(boundPrompt(1))).not.toBeInTheDocument()
  })

  it.each(boards)('project=$slug 预选看板后仍可切换各宿主命令', async ({ id, slug }) => {
    installAgentsApi({ 'GET /api/v1/connect': guide, 'GET /api/v1/boards': boards })
    renderApp(<AgentsPage />, { route: `/agents?project=${slug.toLowerCase()}` })

    const prompt = boundPrompt(id)
    expect(await screen.findByText(prompt)).toBeInTheDocument()
    const select = screen.getByRole('combobox', { name: en.agents.watch.board })
    expect(select).toBeEnabled()
    expect(select).toHaveValue(String(id))

    await userEvent.click(screen.getByRole('tab', { name: manualTab }))
    expect(screen.getByRole('combobox', { name: en.agents.watch.board })).toBeEnabled()
    expect(screen.getByText(`/loop 5m ${prompt}`)).toBeInTheDocument()
    expect(screen.getByText('cursor mcp --name=test')).toBeInTheDocument()
    expect(screen.getByText(eventWatchCommand('cursor').replace('<看板编号>', String(id)))).toBeInTheDocument()
    await userEvent.click(screen.getByRole('tab', { name: 'Claude Code' }))
    expect(screen.getByText(`claude /loop 5m ${prompt}`)).toBeInTheDocument()
    expect(screen.getByText(eventWatchCommand('claude', 'claude-code').replace('<看板编号>', String(id)))).toBeInTheDocument()
    await userEvent.click(screen.getByRole('tab', { name: 'Codex' }))
    expect(screen.getByText(eventWatchCommand('codex').replace('<看板编号>', String(id)))).toBeInTheDocument()
    const other = boards.find(b => b.id !== id)!
    await userEvent.selectOptions(screen.getByRole('combobox', { name: en.agents.watch.board }), String(other.id))
    expect(await screen.findByText(eventWatchCommand('codex').replace('<看板编号>', String(other.id)))).toBeInTheDocument()
  })

  it('project 为空串时当作未指定，仍可选择看板', async () => {
    installAgentsApi({ 'GET /api/v1/connect': guide, 'GET /api/v1/boards': boards })
    renderApp(<AgentsPage />, { route: '/agents?project=' })
    expect(await screen.findByRole('combobox', { name: en.agents.watch.board })).toBeInTheDocument()
  })

  it.each(['missing'])('project=%s 无法对应看板时提示错误，但下拉框不锁死、仍可选择', async (project) => {
    installAgentsApi({ 'GET /api/v1/connect': guide, 'GET /api/v1/boards': boards })
    renderApp(<AgentsPage />, { route: `/agents?project=${project}` })
    expect(await screen.findByRole('alert')).toHaveTextContent('project')
    const select = screen.getByRole('combobox', { name: en.agents.watch.board })
    expect(select).toBeEnabled()
    expect(screen.queryByRole('heading', { name: en.agents.watch.loopTitle })).not.toBeInTheDocument()
    await userEvent.selectOptions(select, "1")
    expect(screen.getByText(boundPrompt(1))).toBeInTheDocument()
  })

  it('复制失败时不抛错', async () => {
    const user = userEvent.setup()
    installAgentsApi({ 'GET /api/v1/connect': guide })
    const write = vi.spyOn(navigator.clipboard, 'writeText').mockRejectedValue(new Error('denied'))
    renderApp(<AgentsPage />, { route: '/agents' })
    await screen.findByText(en.agents.title)
    const buttons = screen.getAllByRole('button', { name: en.common.copy })
    await user.click(buttons[0])
    expect(write).toHaveBeenCalled()
  })

  it('加载失败可重试', async () => {
    const api = installAgentsApi({
      'GET /api/v1/connect': () => ({ status: 500, body: { reason: 'ErrStore' } }),
    })
    renderApp(<AgentsPage />, { route: '/agents' })
    const retry = await screen.findByRole('button', { name: en.common.retry })
    api.set('GET /api/v1/connect', guide)
    await userEvent.click(retry)
    expect(await screen.findByRole('tab', { name: promptTab, selected: true })).toBeInTheDocument()
  })

  it('培养工程师：雪藏的排在最后，可以培养、修改和雪藏，没有删除按钮', async () => {
    const user = userEvent.setup()
    const list = [
      { id: 1, name: 'Ada', kind: 'dev', prompt: '写代码', avatar: 'a1', shelved: false },
      { id: 2, name: 'Old', kind: 'review', prompt: '做测试', avatar: 'a2', shelved: true },
    ]
    const api = installAgentsApi({
      'GET /api/v1/connect': guide,
      'GET /api/v1/boards': boards,
      'GET /api/v1/engineers': list,
      'POST /api/v1/engineers': { id: 3, name: 'Bob', kind: 'backend', prompt: '做后端', avatar: 'a3', shelved: false },
      'PATCH /api/v1/engineers/:id': {},
    })
    renderApp(<AgentsPage />, { route: '/agents' })

    const section = (await screen.findByRole('heading', { name: en.agents.cultivate.title })).closest('section') as HTMLElement
    expect(await within(section).findByText('Ada')).toBeInTheDocument()
    expect(within(section).getByText(en.settings.engineers.shelved)).toBeInTheDocument()
    expect(within(section).queryByRole('button', { name: en.common.delete })).not.toBeInTheDocument()

    await user.click(within(section).getByRole('button', { name: en.agents.cultivate.shelve }))
    await vi.waitFor(() => expect(api.count('PATCH /api/v1/engineers/:id')).toBe(1))
    expect(api.calls.find((c) => c.method === 'PATCH')?.body).toEqual({ shelved: true })

    await user.click(within(section).getByRole('button', { name: en.agents.cultivate.action }))
    const dialog = await screen.findByRole('dialog')
    expect(within(dialog).queryByLabelText('Agent')).not.toBeInTheDocument()
    await user.click(within(dialog).getByRole('button', { name: en.agents.cultivate.action }))
    expect(await within(dialog).findByRole('alert')).toHaveTextContent(en.settings.engineers.errors.nameRequired)
    await user.type(within(dialog).getByLabelText(en.settings.engineers.name), 'ada')
    await user.type(within(dialog).getByLabelText(en.settings.engineers.prompt), '做后端')
    await user.click(within(dialog).getByRole('button', { name: en.agents.cultivate.action }))
    expect(await within(dialog).findByRole('alert')).toHaveTextContent(en.settings.engineers.errors.nameTaken)
    expect(api.count('POST /api/v1/engineers')).toBe(0)

    await user.clear(within(dialog).getByLabelText(en.settings.engineers.name))
    await user.type(within(dialog).getByLabelText(en.settings.engineers.name), 'Bob')
    await user.click(within(dialog).getByRole('button', { name: en.agents.cultivate.action }))
    await vi.waitFor(() => expect(api.count('POST /api/v1/engineers')).toBe(1))
    expect(api.calls.find((c) => c.method === 'POST')?.body).toEqual({
      name: 'Bob', kind: 'dev', prompt: '做后端', avatar: expect.stringMatching(/^[a-z0-9]{1,8}$/),
    })
  })

  it('修改工程师：只提交这一位的字段，不会碰团队', async () => {
    const user = userEvent.setup()
    const api = installAgentsApi({
      'GET /api/v1/connect': guide,
      'GET /api/v1/boards': boards,
      'GET /api/v1/engineers': [{ id: 1, name: 'Ada', kind: 'dev', prompt: '写代码', avatar: 'a1', shelved: false }],
      'PATCH /api/v1/engineers/:id': {},
    })
    renderApp(<AgentsPage />, { route: '/agents' })

    await user.click(await screen.findByRole('button', { name: en.common.edit }))
    const dialog = await screen.findByRole('dialog')
    await user.clear(within(dialog).getByLabelText(en.settings.engineers.name))
    await user.type(within(dialog).getByLabelText(en.settings.engineers.name), 'Ada Lovelace')
    await user.click(within(dialog).getByRole('button', { name: en.common.save }))
    await vi.waitFor(() => expect(api.count('PATCH /api/v1/engineers/:id')).toBe(1))
    expect(api.calls.find((c) => c.method === 'PATCH')?.body).toEqual({ name: 'Ada Lovelace', kind: 'dev', prompt: '写代码', avatar: 'a1' })
  })
})

it('requires a model on first launch, ignores outside clicks, and allows skipping dispatch and project setup', async () => {
  const bridge = '/first-start'
  vi.stubGlobal('slateDesktopDispatch', bridge)
  const ids = [1,2,3,4,5,6]
  let step = 1
  const state = () => ({
    config: { enabled: false, profiles: {}, setup: step <= 3 ? { step, ids } : undefined },
    hosts: [{ id:'codex', name:'Codex', available:true, efforts:[] }],
    status: {},
    engineers: ids.map(id => ({ id, kind: id <= 4 ? 'dev' : 'review', name: 'Engineer ' + id })),
  })
  const calls: unknown[] = []
  installAgentsApi({
    ['GET ' + bridge]: (call: FakeCall) => ({ body: call.query.has('host') ? [] : state() }),
    ['POST ' + bridge]: (call: FakeCall) => {
      calls.push(call.body)
      step++
      return { body: state() }
    },
    'GET /api/v1/project-templates': [],
  })
  renderApp(<DispatchSidebar />)
  const dialog = within(await screen.findByRole('dialog', { name: en.setup.soul }, {timeout: 4000}))
  expect(dialog.queryByText(en.setup.skip)).toBeNull()
  expect(dialog.getByText(en.setup.apply)).toBeDisabled()
  await userEvent.keyboard('{Escape}')
  await userEvent.click(document.querySelector('[data-slot="dialog-overlay"]')!)
  expect(screen.getByRole('dialog')).toBeVisible()
  await userEvent.selectOptions(dialog.getByRole('combobox', {name: 'Agent'}), 'codex')
  await userEvent.type(dialog.getByLabelText('Model'), 'model-a')
  await userEvent.click(dialog.getByText(en.setup.apply))
  await userEvent.click(await dialog.findByText(en.setup.skip))
  await dialog.findByText(en.setup.project)
  await userEvent.click(dialog.getByText(en.setup.skip))
  expect(calls).toEqual([{step:1,profile:{host:'codex',model:'model-a',effort:''}}, {step:2}, {step:3}])
})
