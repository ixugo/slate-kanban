import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { Route, Routes, useLocation } from 'react-router-dom'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { en } from '@/i18n/locales/en'
import SettingsPage from '@/features/settings/SettingsPage'
import type { Engineer } from '@/lib/api/types'
import { installFakeApi } from '@/test/fakeApi'
import { makeSnapshot } from '@/test/factories'
import { renderApp } from '@/test/renderApp'

afterEach(() => vi.unstubAllGlobals())

function LocationProbe() {
  return <output data-testid="location">{useLocation().pathname}</output>
}

const renderSettings = (id = '1') =>
  renderApp(
    <>
      <Routes>
        <Route path="/" element={<p data-testid="home">home</p>} />
        <Route path="/b/:boardId/settings" element={<SettingsPage />} />
      </Routes>
      <LocationProbe />
    </>,
    { route: `/b/${id}/settings` },
  )

/** 团队成员的测试数据 */
function member(id: number, name: string, kind: Engineer['kind'] = 'dev'): Engineer {
  return { id, name, kind, prompt: 'p', avatar: '', shelved: false }
}

describe('SettingsPage', () => {
  it('加载快照并显示看板名', async () => {
    installFakeApi({
      'GET /api/v1/boards/:id/snapshot': makeSnapshot({ name: 'Slate 项目' }),
    })
    renderSettings()
    expect(await screen.findByRole('heading', { name: 'Slate 项目' })).toBeInTheDocument()
    expect(screen.getByRole('tab', { name: en.settings.tabs.general })).toBeInTheDocument()
  })

  it('把已有项目说明显示为 Markdown AGENTS.md，并原样提交', async () => {
    const markdown = '    keep indentation\n\n# Project rules\n'
    const api = installFakeApi({
      'GET /api/v1/boards/:id/snapshot': makeSnapshot({ description: markdown }),
      'PATCH /api/v1/boards/:id': {},
    })
    renderSettings()

    const editor = await screen.findByRole('textbox', { name: 'AGENTS.md' })
    expect(editor).toHaveTextContent('Project rules')
    await userEvent.click(screen.getByRole('button', { name: en.common.save }))
    await waitFor(() => expect(api.count('PATCH /api/v1/boards/:id')).toBe(1))
    expect(api.calls.find((call) => call.method === 'PATCH')?.body).toMatchObject({ description: markdown })
  })

  it('回显工作目录，仅在目录修改后提交，允许保存为空以清除路径', async () => {
    let snapshot = makeSnapshot({ project_path: '/work/old' })
    const api = installFakeApi({
      'GET /api/v1/boards/:id/snapshot': () => ({ body: snapshot }),
      'POST /api/v1/boards/check-project-path': {},
      'PATCH /api/v1/boards/:id': ({ body }: { body: unknown }) => {
        snapshot = { ...snapshot, ...(body as Partial<typeof snapshot>) }
        return { body: snapshot }
      },
    })
    renderSettings()
    const input = await screen.findByRole('textbox', { name: /Working directory/ })
    expect(input).toHaveValue('/work/old')
    const save = screen.getByRole('button', { name: en.common.save })
    // MCP 登记的路径可能指向其他机器，未编辑时不提交路径
    await userEvent.click(save)
    await waitFor(() => expect(api.count('PATCH /api/v1/boards/:id')).toBe(1))
    expect(api.calls.find((c) => c.method === 'PATCH')?.body).not.toHaveProperty('project_path')
    expect(api.count('POST /api/v1/boards/check-project-path')).toBe(0)
    await waitFor(() => expect(save).toBeEnabled())

    await userEvent.clear(input)
    await userEvent.type(input, '  /work/new  ')
    await userEvent.tab()
    await waitFor(() => expect(api.count('POST /api/v1/boards/check-project-path')).toBe(1))
    await waitFor(() => expect(save).toBeEnabled())
    await userEvent.click(save)
    await waitFor(() => expect(api.count('PATCH /api/v1/boards/:id')).toBe(2))
    expect(api.calls.filter((c) => c.method === 'PATCH')[1].body).toMatchObject({ project_path: '/work/new' })
    await waitFor(() => expect(input).toHaveValue('/work/new'))
    await waitFor(() => expect(save).toBeEnabled())

    await userEvent.clear(input)
    await userEvent.tab()
    await userEvent.click(save)
    await waitFor(() => expect(api.count('PATCH /api/v1/boards/:id')).toBe(3))
    expect(api.calls.filter((c) => c.method === 'PATCH')[2].body).toMatchObject({ project_path: '' })
    expect(api.count('POST /api/v1/boards/check-project-path')).toBe(1)
    await waitFor(() => expect(input).toHaveValue(''))
  })

  it('桌面客户端不允许清空工作目录', async () => {
    vi.stubGlobal('slateDesktopServer', { port: 49152, openPath: '/open' })
    const api = installFakeApi({
      'GET /api/v1/boards/:id/snapshot': makeSnapshot({ project_path: '/work/old' }),
      'POST /api/v1/boards/check-project-path': {},
      'PATCH /api/v1/boards/:id': {},
    })
    renderSettings()
    const input = await screen.findByRole('textbox', { name: /Working directory/ })
    const save = screen.getByRole('button', { name: en.common.save })
    expect(save).toBeEnabled()
    await userEvent.clear(input)
    await userEvent.tab()
    expect(await screen.findByRole('alert')).toHaveTextContent(en.boards.projectPath.required)
    expect(save).toBeDisabled()
    fireEvent.submit(input.closest('form')!)
    expect(api.count('PATCH /api/v1/boards/:id')).toBe(0)
  })

  it('桌面客户端在尚未配置工作目录时禁止保存其他字段', async () => {
    vi.stubGlobal('slateDesktopServer', { port: 49152, openPath: '/open' })
    const api = installFakeApi({
      'GET /api/v1/boards/:id/snapshot': makeSnapshot({ project_path: '' }),
      'PATCH /api/v1/boards/:id': {},
    })
    renderSettings()
    const save = await screen.findByRole('button', { name: en.common.save })
    expect(save).toBeDisabled()
    await userEvent.type(screen.getByLabelText(en.settings.general.name), 'Renamed')
    fireEvent.submit(save.closest('form')!)
    expect(api.count('PATCH /api/v1/boards/:id')).toBe(0)
  })

  it('常规设置的工作目录失焦校验失败时，不允许保存其他表单字段', async () => {
    const api = installFakeApi({
      'GET /api/v1/boards/:id/snapshot': makeSnapshot({ project_path: '/work/old' }),
      'POST /api/v1/boards/check-project-path': () => ({ status: 400, body: { reason: 'ErrProjectPathNotFound' } }),
    })
    renderSettings()
    const input = await screen.findByRole('textbox', { name: /Working directory/ })
    await userEvent.clear(input)
    await userEvent.type(input, '/work/missing')
    await userEvent.tab()
    expect(await screen.findByRole('alert')).toHaveTextContent('This directory does not exist.')
    expect(screen.getByRole('button', { name: en.common.save })).toBeDisabled()
    fireEvent.submit(input.closest('form')!)
    expect(api.count('PATCH /api/v1/boards/:id')).toBe(0)
  })

  it('修改目录通过预校验但保存失败时，保留输入并显示目录错误', async () => {
    const api = installFakeApi({
      'GET /api/v1/boards/:id/snapshot': makeSnapshot({ project_path: '/work/old' }),
      'POST /api/v1/boards/check-project-path': {},
      'PATCH /api/v1/boards/:id': () => ({ status: 400, body: { reason: 'ErrProjectPathNotFound' } }),
    })
    renderSettings()
    const input = await screen.findByRole('textbox', { name: /Working directory/ })
    await userEvent.clear(input)
    await userEvent.type(input, '/work/vanished')
    await userEvent.tab()
    const save = screen.getByRole('button', { name: en.common.save })
    await waitFor(() => expect(save).toBeEnabled())
    await userEvent.click(save)
    expect(await within(input.closest('form')!).findByRole('alert')).toHaveTextContent('This directory does not exist.')
    expect(input).toHaveValue('/work/vanished')
    expect(save).toBeDisabled()
    expect(api.count('PATCH /api/v1/boards/:id')).toBe(1)
  })

  it('「导出」页签给出 JSON 和 Markdown 两个下载链接，指向当前项目的导出接口', async () => {
    installFakeApi({ 'GET /api/v1/boards/:id/snapshot': makeSnapshot({ id: 7 }) })
    renderSettings('7')
    await screen.findByRole('heading', { name: '示例看板' })
    await userEvent.click(screen.getByRole('tab', { name: en.settings.tabs.export }))

    const links = await screen.findAllByRole('link', { name: en.settings.export.download })
    expect(links.map((a) => a.getAttribute('href'))).toEqual([
      '/api/v1/boards/7/export?format=json',
      '/api/v1/boards/7/export?format=md',
      '/api/v1/boards/7/template-export',
    ])
    for (const link of links) expect(link).toHaveAttribute('download')
    expect(screen.getByText(en.settings.export.jsonHint)).toBeInTheDocument()
    expect(screen.getByText(en.settings.export.mdHint)).toBeInTheDocument()
  })

  it('删除项目必须输入项目名称：slug、半截名称、大小写不符都不放行，首尾空白忽略', async () => {
    const api = installFakeApi({
      'GET /api/v1/boards/:id/snapshot': makeSnapshot({ name: 'Slate Kanban', slug: 'SLATE' }),
      'DELETE /api/v1/boards/:id': {},
    })
    renderSettings()
    await screen.findByRole('heading', { name: 'Slate Kanban' })
    await userEvent.click(screen.getByRole('button', { name: en.settings.general.deleteBoard }))
    const dialog = await screen.findByRole('alertdialog')
    const del = within(dialog).getByRole('button', { name: en.common.delete })
    const input = within(dialog).getByLabelText(en.settings.general.confirmName)
    const nameInTitle = within(within(dialog).getByRole('heading')).getByText('Slate Kanban')
    expect(nameInTitle.tagName).toBe('STRONG')
    expect(nameInTitle).toHaveClass('text-destructive', 'font-bold')
    expect(within(dialog).getAllByText('Slate Kanban')).toHaveLength(1)
    expect(del).toBeDisabled()

    for (const wrong of ['SLATE', 'Slate', 'slate kanban', 'Slate Kanban!']) {
      await userEvent.clear(input)
      await userEvent.type(input, wrong)
      expect(del, wrong).toBeDisabled()
    }
    await userEvent.clear(input)
    await userEvent.type(input, '  Slate Kanban ')
    expect(del).toBeEnabled()
    await userEvent.click(del)
    await waitFor(() => expect(api.count('DELETE /api/v1/boards/:id')).toBe(1))
    expect(await screen.findByTestId('home')).toBeInTheDocument()
    expect(screen.queryByText('Project deleted')).not.toBeInTheDocument()
  })

  it('在输入框里回车：名称不对不删、对了才删；取消后重新打开输入框是空的', async () => {
    const api = installFakeApi({
      'GET /api/v1/boards/:id/snapshot': makeSnapshot(),
      'DELETE /api/v1/boards/:id': {},
    })
    renderSettings()
    await screen.findByRole('heading', { name: '示例看板' })
    const openDialog = () => userEvent.click(screen.getByRole('button', { name: en.settings.general.deleteBoard }))

    await openDialog()
    let dialog = await screen.findByRole('alertdialog')
    await userEvent.type(within(dialog).getByLabelText(en.settings.general.confirmName), '示例{Enter}')
    expect(api.count('DELETE /api/v1/boards/:id')).toBe(0)
    await userEvent.click(within(dialog).getByRole('button', { name: en.common.cancel }))
    await waitFor(() => expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument())

    await openDialog()
    dialog = await screen.findByRole('alertdialog')
    const input = within(dialog).getByLabelText(en.settings.general.confirmName)
    expect(input).toHaveValue('')
    await userEvent.type(input, '示例看板{Enter}')
    await waitFor(() => expect(api.count('DELETE /api/v1/boards/:id')).toBe(1))
  })

  it('删除列有任务时必须选 move_to', async () => {
    const full = makeSnapshot({
      cards: [
        {
          id: 10,
          board_id: 1,
          column_id: 1,
          number: 10,
          key: 'SLATE-10',
          title: '卡',
          description: '',
          position: 1024,
          priority: 0,
          unread_count: 0,
          tag_ids: [],
          tags: [],
          human_only: false,
          engineer_id: 0,
          claim_engineer_id: 0,
          waits_on: [],
          due_at: null,
          started_at: null,
          finished_at: null,
          claimed_by: '',
          claim_expires_at: null,
          branch: '',
          url: '',
          version: 1,
          created_by: 'human',
          updated_by: 'human',
          created_at: '2026-11-18T08:00:00Z',
          updated_at: '2026-11-18T08:00:00Z',
          column: '待办',
          done: false,
          waiting: false,
          claim_active: false,
        },
      ],
    })
    const api = installFakeApi({
      'GET /api/v1/boards/:id/snapshot': full,
      'DELETE /api/v1/boards/:id/columns/:columnId': {},
    })
    renderSettings()
    await screen.findByRole('heading', { name: '示例看板' })
    await userEvent.click(screen.getByRole('tab', { name: en.settings.tabs.columns }))
    const deleteButtons = await screen.findAllByRole('button', { name: en.common.delete })
    await userEvent.click(deleteButtons[0])
    const dialog = await screen.findByRole('alertdialog')
    expect(dialog).toHaveTextContent(en.settings.columns.deleteBodyMove.replace('{{count}}', '1'))
    await userEvent.click(within(dialog).getByRole('button', { name: en.common.delete }))
    await waitFor(() => expect(api.count('DELETE /api/v1/boards/:id/columns/:columnId')).toBe(1))
    api.expectNoUnmatched()
  })

  it('团队：成员只读，只有招募和解绑，没有编辑入口', async () => {
    installFakeApi({
      'GET /api/v1/boards/:id/snapshot': makeSnapshot({ engineers: [member(5, 'Dev A')] }),
    })
    renderSettings()
    await screen.findByRole('heading', { name: '示例看板' })
    await userEvent.click(screen.getByRole('tab', { name: en.settings.tabs.team }))
    expect(await screen.findByText('Dev A')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: en.common.edit })).toBeNull()
    expect(screen.queryByRole('button', { name: en.common.delete })).toBeNull()
    expect(screen.getByRole('button', { name: en.settings.team.unbind })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: en.settings.team.recruit })).toBeInTheDocument()
  })

  it('招募：显示模型和档位，保留筛选并可连续招募', async () => {
    vi.stubGlobal('slateDesktopDispatch', '/dispatch')
    const all = [member(5, 'Dev A'), member(6, 'Rev B', 'review'), member(7, 'Dev C')]
    const team: Engineer[] = [{ ...all[0], id: 7, role_id: 5 }]
    const api = installFakeApi({
      'GET /dispatch': {
        hosts: [{ id: 'codex', name: 'Codex' }, { id: 'claude', name: 'Claude Code' }],
        config: { profiles: {
          5: { model: 'Sonnet', effort: 'medium', host: 'claude' },
          6: { model: 'GPT-6.2-SOL', effort: 'high', host: 'codex' },
          7: { model: 'GPT-6', effort: 'medium', host: 'codex' },
        } },
      },
      'GET /api/v1/boards/:id/snapshot': () => ({ body: makeSnapshot({ engineers: [...team] }) }),
      'GET /api/v1/engineers': all,
      'POST /api/v1/boards/:id/team': () => {
        team.push({ ...all[1], id: 100 + team.length, role_id: 6, name: team.length === 1 ? 'Milo' : 'Ivy' })
        return { body: [...team] }
      },
    })
    renderSettings()
    await screen.findByRole('heading', { name: '示例看板' })
    await userEvent.click(screen.getByRole('tab', { name: en.settings.tabs.team }))
    await userEvent.click(await screen.findByRole('button', { name: en.settings.team.recruit }))
    const dialog = within(await screen.findByRole('dialog'))
    expect(await dialog.findByText('GPT-6.2-SOL')).toBeVisible()
    expect(dialog.getByText('high')).toBeVisible()
    expect(dialog.getByText('Dev A')).toBeVisible()
    const hire = (name: string) => within(dialog.getByText(name).closest('li')!).getByRole('button', { name: en.settings.team.recruit })
    expect(hire('Dev A')).toHaveTextContent('1')
    expect(hire('Dev C')).toHaveTextContent('0')
    await userEvent.click(dialog.getByRole('button', { name: 'Claude Code' }))
    expect(dialog.queryByText('Dev C')).toBeNull()
    expect(dialog.getByText('Dev A')).toBeVisible()
    await userEvent.click(dialog.getByRole('button', { name: 'Codex' }))
    expect(dialog.queryByText('Dev A')).toBeNull()
    expect(dialog.getByText('Dev C')).toBeVisible()
    const review = dialog.getByRole('button', { name: en.settings.engineers.kindReview })
    await userEvent.click(review)
    expect(dialog.queryByText('Dev C')).toBeNull()
    await userEvent.click(dialog.getByRole('button', { name: en.settings.team.recruit }))
    const name = dialog.getByLabelText(en.settings.team.nickname)
    const save = dialog.getByRole('button', { name: en.common.save })
    expect(save).toBeDisabled()
    await userEvent.type(name, 'dev a')
    expect(save).toBeDisabled()
    const dice = dialog.getByRole('button', { name: en.settings.team.randomName })
    expect(dice.textContent).toBe('')
    await userEvent.click(dice)
    expect(save).toBeEnabled()
    expect(api.calls.filter(c => c.method === 'POST')).toHaveLength(0)
    await userEvent.clear(name)
    await userEvent.type(name, 'Milo')
    await userEvent.click(save)
    await userEvent.click(await dialog.findByRole('button', { name: en.settings.team.recruit }))
    expect(review).toHaveAttribute('aria-pressed', 'true')
    await userEvent.type(dialog.getByLabelText(en.settings.team.nickname), 'Ivy')
    await userEvent.click(dialog.getByRole('button', { name: en.common.save }))
    await dialog.findByRole('button', { name: en.settings.team.recruit })
    expect(hire('Rev B')).toHaveTextContent('2')
    expect(dialog.getByRole('button', { name: 'Codex' })).toHaveAttribute('aria-pressed', 'true')
    expect(api.calls.filter(c => c.method === 'POST').map(c => c.body)).toEqual([{ engineer_id: 6, nickname: 'Milo' }, { engineer_id: 6, nickname: 'Ivy' }])
  })

  it('没有可招募的工程师时给出去培养的提示', async () => {
    installFakeApi({
      'GET /api/v1/boards/:id/snapshot': makeSnapshot({ engineers: [member(5, 'Dev A')] }),
      'GET /api/v1/engineers': [],
    })
    renderSettings()
    await screen.findByRole('heading', { name: '示例看板' })
    await userEvent.click(screen.getByRole('tab', { name: en.settings.tabs.team }))
    await userEvent.click(await screen.findByRole('button', { name: en.settings.team.recruit }))
    expect(await screen.findByText(en.settings.team.recruitEmpty, { exact: false })).toBeInTheDocument()
  })

  it('解绑：确认后只解绑这一位', async () => {
    const api = installFakeApi({
      'GET /api/v1/boards/:id/snapshot': makeSnapshot({ engineers: [member(5, 'Dev A'), member(6, 'Rev', 'review')] }),
      'DELETE /api/v1/boards/:id/team/:engineerId': [],
    })
    renderSettings()
    await screen.findByRole('heading', { name: '示例看板' })
    await userEvent.click(screen.getByRole('tab', { name: en.settings.tabs.team }))
    await userEvent.click((await screen.findAllByRole('button', { name: en.settings.team.unbind }))[0])
    const dialog = await screen.findByRole('alertdialog')
    await userEvent.click(within(dialog).getByRole('button', { name: en.settings.team.unbind }))
    await waitFor(() => expect(api.count('DELETE /api/v1/boards/:id/team/:engineerId')).toBe(1))
    expect(api.calls.find((c) => c.method === 'DELETE')?.path).toBe('/api/v1/boards/1/team/5')
  })
})
