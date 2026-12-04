import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, it, expect, vi } from 'vitest'
import { installFakeApi } from '@/test/fakeApi'
import { renderApp } from '@/test/renderApp'
import { en } from '@/i18n/locales/en'
import { CheckUpdatesButton } from './CheckUpdatesButton'
afterEach(() => vi.unstubAllGlobals())
it('manually checks a desktop release without cache, even if ignored', async () => {
  vi.stubGlobal('slateDesktopChat', '/desktop-chat')
  const api = installFakeApi({ 'GET /api/v1/update': { current: 'v0.3.0', latest: 'v0.4.0', has_update: true, can_apply: true, notes: '', url: 'https://github.com/ixugo/slate-kanban/releases/tag/v0.4.0', check_state: 'ok' } })
  renderApp(<CheckUpdatesButton />)
  await userEvent.click(screen.getByRole('button', { name: en.update.check }))
  await screen.findByText(en.update.title.replace("{{version}}", "v0.4.0"))
  expect(api.calls[0].query.get('force')).toBe('true')
  expect(screen.getByRole('button', { name: en.update.now })).toBeEnabled()
})
it('distinguishes unreachable GitHub from already up to date', async () => {
  vi.stubGlobal('slateDesktopChat', '/desktop-chat')
  const api = installFakeApi({ 'GET /api/v1/update': { current: 'v0.3.0', latest: '', has_update: false, check_state: 'unreachable' } })
  renderApp(<CheckUpdatesButton />)
  await userEvent.click(screen.getByRole('button', { name: en.update.check }))
  await screen.findByText(en.update.checkUnavailable)
  api.set('GET /api/v1/update', { current: 'v0.3.0', latest: 'v0.3.0', has_update: false, check_state: 'ok' })
  await userEvent.click(screen.getByRole('button', { name: en.update.check }))
  await waitFor(() => expect(screen.getByRole('status')).toHaveTextContent(en.update.current))
})
