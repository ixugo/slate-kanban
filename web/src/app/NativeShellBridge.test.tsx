import { act, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { useLocation } from 'react-router-dom'
import { installFakeApi, type FakeCall } from '@/test/fakeApi'
import { makeBoard } from '@/test/factories'
import { renderApp } from '@/test/renderApp'
import { en } from '@/i18n/locales/en'
import { AppRoutes } from './AppRoutes'
import { NativeShellBridge } from './NativeShellBridge'
import type { DispatchState } from '@/features/agents/useDispatchSettings'
import type { NativeShellAction } from './nativeShell'

function LocationProbe() {
  const location = useLocation()
  return <output data-testid="native-location">{location.pathname}{location.search}</output>
}

describe('native desktop shell', () => {
  afterEach(() => {
    vi.unstubAllGlobals()
  })
  it('publishes project state, does not duplicate navigation, and sends native actions through React', async () => {
    const call = vi.fn().mockResolvedValue(undefined)
    let listener: ((action: NativeShellAction) => void) | undefined
    vi.stubGlobal('slateNativeShell', true)
    vi.stubGlobal('mygo', {
      call,
      on: (_name: string, callback: (action: NativeShellAction) => void) => {
        listener = callback
        return () => { if (listener === callback) listener = undefined }
      },
    })
    const boards = [makeBoard({ id: 1, name: 'Slate' }), makeBoard({ id: 2, name: 'Website', review_count: 3 })]
    installFakeApi({
      'GET /api/v1/boards': boards,
      'GET /api/v1/version': { version: 'v0.4.1' },
      'GET /api/v1/auth/status': { required: false, authenticated: true },
      'GET /api/v1/templates': [],
      'GET /api/v1/skills': [],
      'GET /api/v1/usage': { from: '2026-11-24', to: '2026-12-23', timezone: 'UTC', total: { runs: 0, known_runs: 0 }, days: [], groups: [] },
    })
    renderApp(<><AppRoutes /><LocationProbe /></>)
    await waitFor(() => expect(call).toHaveBeenCalledWith('NativeShellBridge.Snapshot', expect.objectContaining({
      ready: true, reviewCount: 3, route: '/', boards: [{ id: 1, name: 'Slate' }, { id: 2, name: 'Website' }],
      settingsOpen: false,
    })))
    expect(screen.queryByRole('navigation')).not.toBeInTheDocument()
    expect(call).toHaveBeenCalledWith('NativeShellBridge.Snapshot', expect.objectContaining({ labels: expect.objectContaining({ usage: en.usage.title }) }))
    act(() => listener?.({ kind: 'moveProject', value: '2:1' }))
    await waitFor(() => expect(call).toHaveBeenLastCalledWith('NativeShellBridge.Snapshot', expect.objectContaining({
      boards: [{ id: 2, name: 'Website' }, { id: 1, name: 'Slate' }],
    })))
    expect(screen.getByTestId('native-location')).toHaveTextContent(/^\/$/)
    act(() => listener?.({ kind: 'settings', value: 'general' }))
    const dialog = await screen.findByRole('dialog', { name: en.nav.settings })
    expect(within(dialog).getByRole('tab', { name: en.preferences.general, selected: true })).toBeInTheDocument()
    await waitFor(() => expect(call).toHaveBeenCalledWith('NativeShellBridge.Snapshot', expect.objectContaining({ settingsOpen: true })))
    await userEvent.click(within(dialog).getByRole('tab', { name: en.preferences.templates }))
    expect(within(dialog).getByRole('tab', { name: en.preferences.templates, selected: true })).toBeInTheDocument()
    await userEvent.click(within(dialog).getByRole('tab', { name: en.preferences.skills }))
    expect(within(dialog).getByRole('tab', { name: en.preferences.skills, selected: true })).toBeInTheDocument()
    act(() => listener?.({ kind: 'navigate', value: '/agents' }))
    expect(screen.getByTestId('native-location')).toHaveTextContent(/^\/$/)
    // System menu About uses the same React modal, not a separate route.
    act(() => listener?.({ kind: 'settings', value: 'about' }))
    expect(await within(dialog).findByText('v0.4.1')).toBeInTheDocument()
    expect(screen.getByTestId('native-location')).toHaveTextContent(/^\/$/)
    await userEvent.click(within(dialog).getByRole('button', { name: en.common.close }))
    await waitFor(() => expect(call).toHaveBeenCalledWith('NativeShellBridge.Snapshot', expect.objectContaining({ settingsOpen: false })))
    expect(screen.queryByRole('dialog', { name: en.nav.settings })).not.toBeInTheDocument()
    act(() => listener?.({ kind: 'navigate', value: '/usage' }))
    await waitFor(() => expect(screen.getByTestId('native-location')).toHaveTextContent('/usage'))
    act(() => listener?.({ kind: 'navigate', value: '/review' }))
    await waitFor(() => expect(screen.getByTestId('native-location')).toHaveTextContent('/review'))
    act(() => listener?.({ kind: 'create' }))
    expect(await screen.findByRole('dialog', { name: en.boards.create.title })).toBeInTheDocument()
    await waitFor(() => expect(call).toHaveBeenLastCalledWith('NativeShellBridge.Snapshot', expect.objectContaining({ settingsOpen: false, modalDepth: 1 })))
    act(() => listener?.({ kind: 'navigate', value: 'https://example.com' }))
    expect(screen.getByTestId('native-location')).toHaveTextContent('/review')
  })
  it('publishes native Agent monitoring and toggles dispatch through the existing endpoint', async () => {
    const call = vi.fn().mockResolvedValue(undefined)
    let listener: ((action: NativeShellAction) => void) | undefined
    const path = '/desktop-dispatch-native-test'
    vi.stubGlobal('slateNativeShell', true)
    vi.stubGlobal('slateDesktopDispatch', path)
    vi.stubGlobal('mygo', {
      call, on: (_name: string, callback: (action: NativeShellAction) => void) => {
        listener = callback
        return () => { if (listener === callback) listener = undefined }
      },
    })
    let state: DispatchState = {
      config: { enabled: false, profiles: { 12: { host: 'codex', model: 'test', effort: 'high' } } },
      engineers: [{ id: 12, name: 'Atlas', kind: 'dev', prompt: '', avatar: '', shelved: false }],
      hosts: [{ id: 'codex', name: 'Codex', available: true, efforts: ['high'] }],
      status: { 12: { available: true, state: 'idle' } },
    }
    const api = installFakeApi({
      [`GET ${path}`]: () => ({ body: state }),
      [`PUT ${path}`]: (request: FakeCall) => {
        expect(request.body).toEqual({ enabled: true })
        state = { ...state, config: { ...state.config, enabled: true } }
        return { body: state }
      },
    })
    renderApp(<NativeShellBridge reviewCount={0} agentsSearch="" onCreate={() => {}} />, { route: '/review' })
    await waitFor(() => expect(call).toHaveBeenCalledWith('NativeShellBridge.Snapshot', expect.objectContaining({
      dispatch: expect.objectContaining({ available: true, enabled: false, canStart: true }),
    })))
    expect(JSON.stringify(call.mock.calls)).not.toContain('Atlas')
    const backdrop = document.createElement('div')
    backdrop.dataset.slot = 'dialog-overlay'
    backdrop.dataset.state = 'open'
    backdrop.dataset.undimmed = 'true'
    document.body.append(backdrop)
    try {
      await waitFor(() => expect(call).toHaveBeenLastCalledWith('NativeShellBridge.Snapshot', expect.objectContaining({ cardOpen: true, modalDepth: 0 })))
      act(() => listener?.({ kind: 'toggleDispatch', value: 'true' }))
      expect(api.count(`PUT ${path}`)).toBe(0)
    } finally {
      backdrop.remove()
    }
    await waitFor(() => expect(call).toHaveBeenLastCalledWith('NativeShellBridge.Snapshot', expect.objectContaining({ cardOpen: false })))
    act(() => listener?.({ kind: 'toggleDispatch', value: 'true' }))
    await waitFor(() => expect(call).toHaveBeenCalledWith('NativeShellBridge.Snapshot', expect.objectContaining({
      dispatch: expect.objectContaining({ enabled: true }),
    })))
    expect(api.count(`PUT ${path}`)).toBe(1)
  })

})
