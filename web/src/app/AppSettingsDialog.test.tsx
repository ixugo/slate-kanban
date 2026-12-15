import { act, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it } from 'vitest'
import { en } from '@/i18n/locales/en'
import { installFakeApi } from '@/test/fakeApi'
import { renderApp } from '@/test/renderApp'
import { AppSettingsButton } from './AppSettingsButton'
import { PROJECT_URL } from './AboutSettings'

describe('AppSettingsDialog', () => {
  it('原生设置复用控件，每次重新读取网络权限，关闭后恢复工作区焦点', async () => {
    const accessPath = '/.slate-desktop/test/network'
    const api = installFakeApi({
      [`GET ${accessPath}`]: false,
      'GET /api/v1/auth/status': { required: false, authenticated: true },
    })
    window.slateDesktopServer = { port: 49152, openPath: '', accessPath }
    const open = async () => {
      await act(async () => document.documentElement.setAttribute('data-slate-settings-tab', 'general'))
      return screen.findByRole('dialog', { name: en.nav.settings })
    }
    try {
      renderApp(<><div data-slate-workspace=""><main id="main" tabIndex={-1} /></div><AppSettingsButton native /></>)
      await waitFor(() => expect(document.querySelector('[data-slate-native-settings]')).toBeInTheDocument())
      expect(screen.queryByRole('dialog')).toBeNull()
      expect(api.count(`GET ${accessPath}`)).toBe(0)
      const panel = await open()
      const tab = screen.getByRole('tab', { name: en.preferences.general })
      await waitFor(() => expect(tab).toHaveFocus())
      await userEvent.tab({ shift: true })
      expect(screen.getByRole('button', { name: en.common.close })).toHaveFocus()
      await userEvent.tab()
      expect(tab).toHaveFocus()
      expect(screen.getByRole('switch')).not.toBeChecked()
      await userEvent.keyboard('{Escape}')
      expect(screen.queryByRole('dialog')).toBeNull()
      expect(screen.getByRole('main')).toHaveFocus()
      api.set(`GET ${accessPath}`, true)
      expect(await open()).toBe(panel)
      expect(screen.getByRole('tab', { name: en.preferences.general })).toBe(tab)
      await waitFor(() => expect(screen.getByRole('switch')).toBeChecked())
      expect(api.count(`GET ${accessPath}`)).toBe(2)
      await userEvent.click(document.querySelector<HTMLElement>('[data-slot=dialog-overlay]')!)
      expect(screen.queryByRole('dialog')).toBeNull()
    } finally {
      delete window.slateDesktopServer
    }
  })

  it('键盘打开设置、切换到关于，Escape 返回设置按钮', async () => {
    installFakeApi({ 'GET /api/v1/version': { version: 'v0.1.0' }, 'GET /api/v1/skills': [], 'GET /api/v1/templates': [] })
    renderApp(<AppSettingsButton />)
    const trigger = screen.getByRole('button', { name: en.nav.settings })
    trigger.focus()
    await userEvent.keyboard('{Enter}')
    expect(await screen.findByRole('dialog', { name: en.nav.settings })).toBeInTheDocument()
    expect(screen.queryByText(en.preferences.listeningPort)).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: en.preferences.openInBrowser })).not.toBeInTheDocument()
    expect(screen.getByRole('tab', { name: en.preferences.general, selected: true })).toHaveFocus()
    await userEvent.keyboard('{ArrowDown}')
    expect(await screen.findByRole('tab', { name: en.preferences.templates, selected: true })).toHaveFocus()
    await userEvent.keyboard('{ArrowDown}')
    expect(await screen.findByRole('tab', { name: en.preferences.skills, selected: true })).toHaveFocus()
    await userEvent.keyboard('{ArrowDown}')
    expect(await screen.findByRole('tab', { name: en.nav.about, selected: true })).toHaveFocus()
    await userEvent.keyboard('{Escape}')
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    expect(trigger).toHaveFocus()
  })

  it('桌面网络开关按服务返回值更新，保存失败时保留原状态', async () => {
    const accessPath = '/.slate-desktop/test/network'
    const api = installFakeApi({
      [`GET ${accessPath}`]: () => ({ body: false }),
      [`POST ${accessPath}`]: () => ({ body: true }),
    })
    window.slateDesktopServer = { port: 49152, openPath: '', accessPath }
    try {
      renderApp(<AppSettingsButton />)
      await userEvent.click(screen.getByRole('button', { name: en.nav.settings }))
      const toggle = await screen.findByRole('switch', { name: en.preferences.allowNetwork })
      await waitFor(() => expect(toggle).toBeEnabled())
      expect(toggle).not.toBeChecked()
      await userEvent.click(toggle)
      await waitFor(() => expect(toggle).toBeChecked())
      api.set(`POST ${accessPath}`, () => ({ status: 500 }))
      await userEvent.click(toggle)
      expect(await screen.findByRole('alert')).toHaveTextContent(en.preferences.networkError)
      expect(toggle).toBeChecked()
    } finally {
      delete window.slateDesktopServer
    }
  })

  it('桌面设置按钮请求打开当前服务，并允许在失败后重试', async () => {
    const openPath = '/.slate-desktop/test/browser'
    const api = installFakeApi({ [`POST ${openPath}`]: () => ({ status: 500 }) })
    window.slateDesktopServer = { port: 49152, openPath }
    try {
      renderApp(<AppSettingsButton />)
      await userEvent.click(screen.getByRole('button', { name: en.nav.settings }))
      const button = await screen.findByRole('button', { name: en.preferences.openInBrowser })
      await userEvent.click(button)
      expect(await screen.findByRole('alert')).toHaveTextContent(en.preferences.browserOpenFailed)
      expect(api.count(`POST ${openPath}`)).toBe(1)

      api.set(`POST ${openPath}`, () => ({ status: 504 }))
      await userEvent.click(button)
      expect(await screen.findByRole('alert')).toHaveTextContent(en.preferences.browserOpenTimedOut)

      api.set(`POST ${openPath}`, {})
      await userEvent.click(button)
      expect(screen.queryByRole('alert')).not.toBeInTheDocument()
      expect(api.count(`POST ${openPath}`)).toBe(3)
    } finally {
      delete window.slateDesktopServer
    }
  })

  it('桌面服务报告实际监听端口后，通用设置显示该端口', async () => {
    installFakeApi({})
    renderApp(<AppSettingsButton />)
    await userEvent.click(screen.getByRole('button', { name: en.nav.settings }))

    try {
      act(() => {
        window.slateDesktopServer = { port: 49152, openPath: '' }
        window.dispatchEvent(new Event('slate-desktop-server'))
      })
      expect(await screen.findByText(en.preferences.listeningPort)).toBeInTheDocument()
      expect(screen.getByText('49152')).toBeInTheDocument()
    } finally {
      delete window.slateDesktopServer
    }
  })

  it('点开显示介绍、服务端版本号和跳到项目仓库的 GitHub 图标链接', async () => {
    installFakeApi({ 'GET /api/v1/version': { version: 'v0.1.0', remark: 'master_abc_261119' } })
    renderApp(<AppSettingsButton />)
    await userEvent.click(screen.getByRole('button', { name: en.nav.settings }))
    await userEvent.click(await screen.findByRole('tab', { name: en.nav.about }))
    expect(await screen.findByRole('heading', { name: en.about.title })).toBeInTheDocument()
    expect(screen.getByText(en.about.intro)).toBeInTheDocument()
    expect(await screen.findByText('v0.1.0')).toBeInTheDocument()
    const link = screen.getByRole('link', { name: 'GitHub' })
    expect(link).toHaveAttribute('href', 'https://github.com/ixugo/slate-kanban')
    expect(link).toHaveAttribute('href', PROJECT_URL)
    expect(screen.queryByText(PROJECT_URL)).not.toBeInTheDocument()
    expect(link).toHaveAttribute('rel', expect.stringContaining('noopener'))
  })

  it('原生菜单请求可在设置加载前打开关于，弹窗开启时也能切回通用', async () => {
    installFakeApi({ 'GET /api/v1/version': { version: 'v0.1.0' } })
    const html = document.documentElement
    html.setAttribute('data-slate-settings-tab', 'about')
    try {
      renderApp(<AppSettingsButton />)
      expect(await screen.findByRole('tab', { name: en.nav.about, selected: true })).toBeInTheDocument()
      expect(screen.getByRole('link', { name: 'GitHub' })).toHaveAttribute('href', PROJECT_URL)
      expect(html).not.toHaveAttribute('data-slate-settings-tab')

      await act(async () => html.setAttribute('data-slate-settings-tab', 'general'))
      expect(screen.getByRole('tab', { name: en.preferences.general, selected: true })).toBeInTheDocument()
      expect(html).not.toHaveAttribute('data-slate-settings-tab')
    } finally {
      html.removeAttribute('data-slate-settings-tab')
    }
  })

  it('关于里的手动检查发现新版本时，复用更新说明和安装弹窗', async () => {
    const api = installFakeApi({
      'GET /api/v1/version': { version: 'v0.1.0' },
      'GET /api/v1/update': {
        current: 'v0.1.0',
        latest: 'v0.1.1',
        has_update: true,
        can_apply: true,
        check_state: 'ok',
        notes: 'A manual check result',
        url: 'https://example.com/v0.1.1',
      },
    })
    renderApp(<AppSettingsButton />)
    await userEvent.click(screen.getByRole('button', { name: en.nav.settings }))
    await userEvent.click(await screen.findByRole('tab', { name: en.nav.about }))
    expect(api.count('GET /api/v1/update')).toBe(0)
    await userEvent.click(screen.getByRole('button', { name: en.update.check }))
    expect(await screen.findByRole('dialog', { name: en.update.title.replace("{{version}}", "v0.1.1") })).toBeInTheDocument()
    expect(screen.getByText('A manual check result')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: en.update.now })).toBeEnabled()
    await userEvent.keyboard('{Escape}')
    expect(await screen.findByRole('tab', { name: en.nav.about, selected: true })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: en.update.check })).toHaveFocus()
  })

  it('无更新时按钮变绿一秒后恢复，失败时不显示成功', async () => {
    const api = installFakeApi({
      'GET /api/v1/version': { version: 'v0.1.0' },
      'GET /api/v1/update': { current: 'v0.1.0', latest: 'v0.1.0', has_update: false, check_state: 'ok' },
    })
    renderApp(<AppSettingsButton />)
    await userEvent.click(screen.getByRole('button', { name: en.nav.settings }))
    await userEvent.click(await screen.findByRole('tab', { name: en.nav.about }))
    await userEvent.click(screen.getByRole('button', { name: en.update.check }))
    const button = await screen.findByRole('button', { name: en.update.upToDate })
    expect(button).toHaveClass('text-green-700!', 'dark:text-green-400!')
    expect(screen.getAllByText(en.update.upToDate)).toHaveLength(1)
    await waitFor(() => expect(button).toHaveTextContent(en.update.check), { timeout: 2500 })
    expect(button).not.toHaveClass('text-green-700!')
    api.set('GET /api/v1/update', { current: 'v0.1.0', latest: '', has_update: false, check_state: 'unreachable' })
    await userEvent.click(screen.getByRole('button', { name: en.update.check }))
    expect(await screen.findByText(en.update.checkUnavailable)).toBeInTheDocument()
    expect(screen.queryByText(en.update.upToDate)).not.toBeInTheDocument()
  })

  it('切换通用和关于时弹窗保持固定宽高', async () => {
    installFakeApi({ 'GET /api/v1/version': { version: 'v0.1.0' } })
    renderApp(<AppSettingsButton />)
    await userEvent.click(screen.getByRole('button', { name: en.nav.settings }))
    const dialog = await screen.findByRole('dialog', { name: en.nav.settings })
    expect(dialog).toHaveClass('h-[min(34rem,88dvh)]')
    expect(dialog).toHaveClass('w-[min(36rem,96vw)]')
    await userEvent.click(screen.getByRole('tab', { name: en.nav.about }))
    expect(dialog).toHaveClass('h-[min(34rem,88dvh)]')
    expect(dialog).toHaveClass('w-[min(36rem,96vw)]')
  })

  it('模板页签列出模板，重名导入时弹出覆盖确认', async () => {
    const api = installFakeApi({
      'GET /api/v1/templates': [
        { id: 1, name: 'Mine', updated_at: '2020-01-01T00:00:00Z', builtin: false },
        { id: 2, name: 'dev', updated_at: '2020-01-01T00:00:00Z', builtin: true },
      ],
    })
    renderApp(<AppSettingsButton />)
    await userEvent.click(screen.getByRole('button', { name: en.nav.settings }))
    await userEvent.click(await screen.findByRole('tab', { name: en.preferences.templates }))
    expect(await screen.findByText('Mine')).toBeInTheDocument()
    expect(screen.getByText(en.boards.create.templates.dev)).toBeInTheDocument()
    expect(screen.getByText(en.app.templates.builtin)).toBeInTheDocument()
    expect(screen.getAllByRole('button', { name: /delete template/i })).toHaveLength(1)
    const file = new File(
      [JSON.stringify({ format: 'slate-project-template', version: 1, name: 'Mine', columns: [] })],
      't.json',
      { type: 'application/json' },
    )
    const input = document.querySelector('input[type="file"]') as HTMLInputElement
    await userEvent.upload(input, file)
    expect(await screen.findByRole('dialog', { name: en.app.templates.replaceTitle })).toBeInTheDocument()
    api.set('POST /api/v1/templates?replace=true', { id: 1, name: 'Mine', updated_at: '2020-01-02T00:00:00Z', tags: [], engineers: [], columns: [] })
    await userEvent.click(screen.getByRole('button', { name: en.app.templates.replaceConfirm }))
    expect(api.calls.some((c) => c.method === 'POST' && c.path === '/api/v1/templates' && c.query.get('replace') === 'true')).toBe(
      true,
    )
  })

  it('取版本失败时显示「未知」，其余内容照常显示', async () => {
    installFakeApi({ 'GET /api/v1/version': () => ({ status: 500, body: { reason: 'ErrInternal', msg: 'boom' } }) })
    renderApp(<AppSettingsButton />)
    await userEvent.click(screen.getByRole('button', { name: en.nav.settings }))
    await userEvent.click(await screen.findByRole('tab', { name: en.nav.about }))
    expect(await screen.findByText(en.about.versionUnknown)).toBeInTheDocument()
    expect(screen.getByText(en.about.intro)).toBeInTheDocument()
  })
})
