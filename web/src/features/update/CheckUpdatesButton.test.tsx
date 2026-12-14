import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, it, expect, vi } from 'vitest'
import { installFakeApi } from '@/test/fakeApi'
import { renderApp } from '@/test/renderApp'
import { en } from '@/i18n/locales/en'
import { CheckUpdatesButton } from './CheckUpdatesButton'
import { UpdatePrompt } from './UpdatePrompt'
import { AboutSettings } from '@/app/AboutSettings'
afterEach(() => vi.unstubAllGlobals())

it('shows the desktop shortcut only when a new release is available and opens its update dialog', async () => {
  vi.stubGlobal('slateDesktopChat', '/desktop-chat')
  const api = installFakeApi({ 'GET /api/v1/update': { current: 'v0.3.0', latest: 'v0.4.0', has_update: true, can_apply: true, notes: '', url: 'https://github.com/ixugo/slate-kanban/releases/tag/v0.4.0', check_state: 'ok' } })
  renderApp(<CheckUpdatesButton />)
  expect(screen.queryByRole('button', { name: en.update.check })).not.toBeInTheDocument()
  await userEvent.click(await screen.findByRole('button', { name: en.update.check }))
  await screen.findByText(en.update.title.replace("{{version}}", "v0.4.0"))
  expect(api.count('GET /api/v1/update')).toBe(1)
  expect(screen.getByRole('button', { name: en.update.now })).toBeEnabled()
})

it.each([
  { current: 'v0.3.0', latest: '', has_update: false, check_state: 'unreachable' },
  { current: 'v0.3.0', latest: 'v0.3.0', has_update: false, check_state: 'ok' },
])('hides the sidebar shortcut and status when no update is known', async info => {
  vi.stubGlobal('slateDesktopChat', '/desktop-chat')
  const api = installFakeApi({ 'GET /api/v1/update': info })
  renderApp(<CheckUpdatesButton />)
  await waitFor(() => expect(api.count('GET /api/v1/update')).toBe(1))
  expect(screen.queryByRole('button', { name: en.update.check })).not.toBeInTheDocument()
  expect(screen.queryByRole('status')).not.toBeInTheDocument()
})

it('does not show the desktop shortcut in a regular web browser', () => {
  vi.stubGlobal('slateDesktopChat', undefined)
  const api = installFakeApi({})
  renderApp(<CheckUpdatesButton />)
  expect(screen.queryByRole('button', { name: en.update.check })).not.toBeInTheDocument()
  expect(api.count('GET /api/v1/update')).toBe(0)
})

it('updates the sidebar after a manual About check without opening duplicate prompts', async () => {
  vi.stubGlobal('slateDesktopChat', '/desktop-chat')
  const current = {current:'v0.3.0',latest:'v0.3.0',has_update:false,check_state:'ok'}
  const next = {...current,latest:'v0.4.0',has_update:true,can_apply:true,notes:'new release',url:'https://github.com/ixugo/slate-kanban/releases/tag/v0.4.0'}
  const api = installFakeApi({'GET /api/v1/update': current,'GET /api/v1/version':{version:'v0.3.0'}})
  renderApp(<><CheckUpdatesButton/><UpdatePrompt/><AboutSettings/></>)
  await waitFor(() => expect(api.count('GET /api/v1/update')).toBe(1))
  expect(screen.getAllByRole('button',{name:en.update.check})).toHaveLength(1)
  expect(screen.queryByText(en.update.upToDate)).not.toBeInTheDocument()
  api.set('GET /api/v1/update', next)
  await userEvent.click(screen.getByRole('button',{name:en.update.check}))
  await screen.findByRole('dialog',{name:en.update.title.replace('{{version}}','v0.4.0')})
  expect(screen.getAllByRole('dialog')).toHaveLength(1)
  await userEvent.keyboard('{Escape}')
  await waitFor(() => expect(screen.getAllByRole('button',{name:en.update.check})).toHaveLength(2))
  expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
})
