import { act, screen, waitFor } from '@testing-library/react'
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
    const boards = [makeBoard({ id: 1, name: 'Slate' }), makeBoard({ id: 2, name: 'Website' })]
    installFakeApi({
      'GET /api/v1/boards': boards,
      'GET /api/v1/version': { version: 'v0.4.1' },
      'GET /api/v1/auth/status': { required: false, authenticated: true },
      'GET /api/v1/templates': [],
    })
    renderApp(<><AppRoutes /><LocationProbe /></>)
    await waitFor(() => expect(call).toHaveBeenCalledWith('NativeShellBridge.Snapshot', expect.objectContaining({
      ready: true, route: '/', boards: [{ id: 1, name: 'Slate' }, { id: 2, name: 'Website' }],
      version: 'v0.4.1',
    })))
    expect(screen.queryByRole('navigation')).not.toBeInTheDocument()
    act(() => listener?.({ kind: 'navigate', value: '/preferences/templates' }))
    await waitFor(() => expect(screen.getByTestId('native-location')).toHaveTextContent('/preferences/templates'))
    await screen.findByRole('heading', { name: en.preferences.templates })
    act(() => listener?.({ kind: 'create' }))
    expect(await screen.findByRole('dialog', { name: en.boards.create.title })).toBeInTheDocument()
    act(() => listener?.({ kind: 'navigate', value: 'https://example.com' }))
    expect(screen.getByTestId('native-location')).toHaveTextContent('/preferences/templates')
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
    renderApp(<NativeShellBridge agentsSearch="" onCreate={() => {}} />, { route: '/agents' })
    await waitFor(() => expect(call).toHaveBeenCalledWith('NativeShellBridge.Snapshot', expect.objectContaining({
      dispatch: expect.objectContaining({ visible: true, enabled: false, canStart: true, rows: [
        expect.objectContaining({ name: 'Atlas · Development', profile: 'Codex · test · high', available: true }),
      ] }),
    })))
    act(() => listener?.({ kind: 'toggleDispatch', value: 'true' }))
    await waitFor(() => expect(call).toHaveBeenCalledWith('NativeShellBridge.Snapshot', expect.objectContaining({
      dispatch: expect.objectContaining({ enabled: true, live: true }),
    })))
    expect(api.count(`PUT ${path}`)).toBe(1)
  })

})
