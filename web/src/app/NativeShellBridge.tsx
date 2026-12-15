// The native shell is a presentation layer. It consumes the same React query
// cache and sends typed user intents back through the existing router/actions.
import { lazy, Suspense, useEffect, useState, useSyncExternalStore } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useLocation, useNavigate } from 'react-router-dom'
import { useTranslation } from '@/i18n/react'
import { useTheme } from '@/lib/theme-context'
import { moveProject } from '@/features/boards/projectOrder'
import { useDesktopDispatch } from '@/lib/useDesktopDispatch'
import { useDispatchSettings } from '@/features/agents/useDispatchSettings'
import { dispatchErrorText, useDispatchLabels } from '@/features/agents/dispatchLabels'
import { getUpdateInfo } from '@/lib/api/endpoints'
import type { Board, UpdateInfo } from '@/lib/api/types'
import { queryKeys } from '@/lib/queryKeys'
import { type NativeShellAction } from './nativeShell'

let sequence = 0
const UpdateDialog = lazy(() => import('@/features/update/UpdateDialog'))

// Radix mounts modal overlays in portals under body. Watch the overlays
// themselves for exit animations without observing editor or terminal updates.
const overlays = '[data-slot="image-overlay"],[data-slot="dialog-overlay"],[data-slot="alert-dialog-overlay"]'
function watchOverlays(notify: () => void) {
  const states = new MutationObserver(notify)
  const scan = () => {
    states.disconnect()
    document.querySelectorAll(overlays).forEach(node => states.observe(node, { attributeFilter: ['data-state'] }))
    notify()
  }
  const portals = new MutationObserver(scan)
  portals.observe(document.body, { childList: true })
  scan()
  return () => { portals.disconnect(); states.disconnect() }
}

function overlayDepth() {
  const open = document.querySelectorAll(`:is(${overlays})[data-state="open"]`)
  const shaded = Array.from(open).filter(node => !node.hasAttribute('data-undimmed')).length
  // A transparent card backdrop still blocks native navigation.
  return shaded || (open.length ? 'card' : 0)
}

export function NativeShellBridge({ reviewCount, boards, boardId, agentsSearch, settingsOpen = false, onCreate }: {
  reviewCount: number; boards?: Board[]; boardId?: number | null; agentsSearch: string; settingsOpen?: boolean; onCreate: () => void
}) {
  const { t } = useTranslation()
  const { theme } = useTheme()
  const location = useLocation()
  const navigate = useNavigate()
  const client = useQueryClient()
  const dispatchBridge = useDesktopDispatch()
  const onAgents = location.pathname === '/agents'
  const dispatch = useDispatchSettings(dispatchBridge)
  const label = useDispatchLabels()
  const update = useQuery({ queryKey: queryKeys.update, queryFn: ({ signal }) => getUpdateInfo(signal), staleTime: Infinity, retry: false })
  const [updateInfo, setUpdateInfo] = useState<UpdateInfo | null>(null)
  const [problem, setProblem] = useState('')
  const [toggling, setToggling] = useState(false)
  const state = dispatch.state
  const modalDepth = useSyncExternalStore(watchOverlays, overlayDepth)

  const snapshot = JSON.stringify({
    ready: true, reviewCount, route: location.pathname, boardId: boardId ?? 0, agentsSearch,
    boards: (boards ?? []).map(({ id, name }) => ({ id, name })),
    theme, settingsOpen, modalDepth: modalDepth === 'card' ? 0 : modalDepth, cardOpen: modalDepth === 'card', update: Boolean(update.data?.has_update), labels: {
      chat: t('nav.chat'), review: t('nav.review'), projects: t('nav.boards'), newProject: t('boards.new'), newSession: t('chat.new'),
      projectSettings: t('board.settings'), agents: t('nav.agents'), schedules: t('nav.schedules'),
      settings: t('nav.settings'), collapse: t('nav.collapseSidebar'), expand: t('nav.expandSidebar'),
      checkUpdate: t('update.check'), dispatch: t('agents.methods.desktop'), start: label.start, stop: label.stop,
      enabled: label.active, disabled: label.ready, configure: label.configure,
    },
    dispatch: {
      available: Boolean(dispatchBridge), visible: onAgents && Boolean(dispatchBridge), enabled: Boolean(state?.config.enabled),
      live: Boolean(state?.config.enabled && !state.failure),
      canStart: Boolean(state?.engineers.some(e => state.status[e.id]?.available)),
      pending: toggling || dispatch.pending, error: problem || ((dispatch.error || state?.failure) ? label.error : ''),
    },
  })
  useEffect(() => {
    void window.mygo?.call('NativeShellBridge.Snapshot', {...JSON.parse(snapshot), sequence: ++sequence}).catch(console.error)
  }, [snapshot])
  useEffect(() => () => { void window.mygo?.call('NativeShellBridge.Snapshot', { ready: false, sequence: ++sequence }).catch(console.error) }, [])

  useEffect(() => {
    const handle = async (action: NativeShellAction) => {
      // A native sidebar click must not navigate away from a modal editor.
      if ((settingsOpen || modalDepth !== 0) && action.kind !== 'settings') return
      switch (action.kind) {
        case 'navigate': {
          const value = action.value ?? ''
          if (/^\/(?:chat(?:\?board=\d+)?|review|agents(?:\?[^#]*)?|schedules|b\/\d+(?:\/settings|\?card=\d+)?)?$/.test(value)) navigate(value)
          break
        }
        case 'moveProject': {
          const [source, target] = (action.value ?? '').split(':')
          if (boards) moveProject(boards, Number(source), Number(target))
          break
        }
        case 'newSession':
          if (action.value && /^\/chat(?:\?board=\d+)?$/.test(action.value)) navigate(action.value, {state:{newSession:true}})
          break
        case 'create': onCreate(); break
        case 'settings':
          if (action.value === 'general' || action.value === 'about') {
            document.documentElement.dataset.slateSettingsTab = action.value
          }
          break
        case 'toggleDispatch':
          if (!dispatchBridge || !state || toggling || dispatch.pending || !['true', 'false'].includes(action.value ?? '')) break
          if (state.config.enabled === (action.value === 'true')) break
          if (action.value === 'true' && !state.engineers.some(e => state.status[e.id]?.available)) break
          setProblem(''); setToggling(true)
          try { await dispatch.toggle(action.value === 'true') }
          catch (error) { setProblem(dispatchErrorText(error, label)) }
          finally { setToggling(false) }
          break
        case 'showUpdate':
          if (update.data?.has_update) {
            client.setQueryData(queryKeys.updatePresented, update.data.latest); setUpdateInfo(update.data)
          }
          break
      }
    }
    return window.mygo?.on('slate:native-action', action => void handle(action))
  }, [boards, navigate, onCreate, settingsOpen, modalDepth, dispatchBridge, state, toggling, dispatch, label, update.data, client])

  return updateInfo && <Suspense fallback={null}><UpdateDialog info={updateInfo} onClose={() => setUpdateInfo(null)} /></Suspense>
}
