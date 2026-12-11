// The native shell is a presentation layer. It consumes the same React query
// cache and sends typed user intents back through the existing router/actions.
import { lazy, Suspense, useEffect, useState } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useLocation, useNavigate } from 'react-router-dom'
import { useTranslation } from '@/i18n/react'
import { useLanguage } from '@/i18n/useLanguage'
import { LANGUAGES } from '@/i18n/languages'
import { useTheme } from '@/lib/theme-context'
import { useAuthStatus, useLogout } from '@/features/auth/useAuth'
import { useErrorToast } from '@/lib/useErrorToast'
import { useDesktopDispatch } from '@/lib/useDesktopDispatch'
import { useDispatchSettings } from '@/features/agents/useDispatchSettings'
import { dispatchErrorText, dispatchProfileText, useDispatchLabels } from '@/features/agents/dispatchLabels'
import { getUpdateInfo, getVersion } from '@/lib/api/endpoints'
import type { Board, UpdateInfo } from '@/lib/api/types'
import { queryKeys } from '@/lib/queryKeys'
import { type NativeShellAction } from './nativeShell'

let sequence = 0
const UpdateDialog = lazy(() => import('@/features/update/UpdateDialog'))

export function NativeShellBridge({ boards, boardId, agentsSearch, onCreate }: {
  boards?: Board[]; boardId?: number | null; agentsSearch: string; onCreate: () => void
}) {
  const { t } = useTranslation()
  const { lang, setLang } = useLanguage()
  const { theme, setTheme } = useTheme()
  const location = useLocation()
  const navigate = useNavigate()
  const client = useQueryClient()
  const auth = useAuthStatus()
  const logout = useLogout()
  const showError = useErrorToast()
  const dispatchBridge = useDesktopDispatch()
  const onAgents = location.pathname === '/agents'
  const dispatch = useDispatchSettings(onAgents ? dispatchBridge : undefined)
  const label = useDispatchLabels()
  const version = useQuery({ queryKey: queryKeys.version, queryFn: ({ signal }) => getVersion(signal), staleTime: Infinity })
  const update = useQuery({ queryKey: queryKeys.update, queryFn: ({ signal }) => getUpdateInfo(signal), staleTime: Infinity, retry: false })
  const [updateInfo, setUpdateInfo] = useState<UpdateInfo | null>(null)
  const [checkState, setCheckState] = useState('')
  const [checking, setChecking] = useState(false)
  const [browserPending, setBrowserPending] = useState(false)
  const [browserError, setBrowserError] = useState('')
  const [problem, setProblem] = useState('')
  const [toggling, setToggling] = useState(false)
  const state = dispatch.state

  const snapshot = JSON.stringify({
    ready: true, route: location.pathname, boardId: boardId ?? 0, agentsSearch,
    boards: (boards ?? []).map(({ id, name }) => ({ id, name })),
    lang, theme, port: window.slateDesktopServer?.port ?? 0,
    logout: Boolean(auth.data?.required && auth.data.authenticated),
    version: version.data?.version ?? '…', update: Boolean(update.data?.has_update),
    checkState, checking, browserPending, browserError, showUpdateDialog: updateInfo !== null, labels: {
      chat: t('nav.chat'), review: t('nav.review'), projects: t('nav.boards'), newProject: t('boards.new'),
      projectSettings: t('board.settings'), agents: t('nav.agents'), schedules: t('nav.schedules'),
      settings: t('nav.settings'), collapse: t('nav.collapseSidebar'), expand: t('nav.expandSidebar'),
      general: t('preferences.general'), templates: t('preferences.templates'), skills: t('preferences.skills'),
      about: t('nav.about'), language: t('language.label'), theme: t('theme.label'),
      light: t('theme.light'), dark: t('theme.dark'), system: t('theme.system'),
      port: t('preferences.listeningPort'), browser: t('preferences.openInBrowser'), logout: t('auth.logout'),
      version: t('about.version'), intro: t('about.intro'), checkUpdate: t('update.check'),
      close: t('common.close'), dispatch: t('agents.methods.desktop'), start: label.start, stop: label.stop,
      enabled: label.active, disabled: label.ready, configure: label.configure,
    },
    dispatch: {
      visible: onAgents && Boolean(dispatchBridge), enabled: Boolean(state?.config.enabled),
      live: Boolean(state?.config.enabled && !state.failure),
      canStart: Boolean(state?.engineers.some(e => state.status[e.id]?.available)),
      pending: toggling || dispatch.pending, error: problem || ((dispatch.error || state?.failure) ? label.error : ''),
      rows: (state?.engineers ?? []).map(e => {
        const status = state?.status[e.id]
        const runtime = ({ working: label.working, unstable: label.unstable, blocked: label.blocked } as Record<string, string>)[status?.state ?? ''] ?? label.idle
        return { id: e.id, name: e.name + ' · ' + (e.kind === 'review' ? label.review : label.tech),
          profile: dispatchProfileText(state?.config.profiles?.[e.id], state?.hosts ?? [], label),
          status: status?.available ? label.available : label.unavailable, available: Boolean(status?.available),
          activity: state?.config.enabled && status?.available ? [runtime, status.card_key, status.retry_at && new Date(status.retry_at).toLocaleTimeString()].filter(Boolean).join(' · ') : '',
        }
      }),
    },
  })
  useEffect(() => {
    void window.mygo?.call('NativeShellBridge.Snapshot', {...JSON.parse(snapshot), sequence: ++sequence}).catch(console.error)
  }, [snapshot])
  useEffect(() => () => { void window.mygo?.call('NativeShellBridge.Snapshot', { ready: false, sequence: ++sequence }).catch(console.error) }, [])

  useEffect(() => {
    const handle = async (action: NativeShellAction) => {
      switch (action.kind) {
        case 'navigate': {
          const value = action.value ?? ''
          if (/^\/(?:chat(?:\?board=\d+)?|review|agents(?:\?[^#]*)?|schedules|b\/\d+(?:\/settings|\?card=\d+)?|preferences\/(?:templates|skills))?$/.test(value)) navigate(value)
          break
        }
        case 'create': onCreate(); break
        case 'language': if (LANGUAGES.some(l => l.code === action.value)) setLang(action.value as typeof lang); break
        case 'theme': if (action.value === 'light' || action.value === 'dark' || action.value === 'system') setTheme(action.value); break
        case 'openBrowser': {
          if (browserPending) break
          const path = window.slateDesktopServer?.openPath
          if (!path) break
          setBrowserPending(true); setBrowserError('')
          try {
            const res = await fetch(path, { method: 'POST', headers: { 'X-Slate-Desktop': 'browser' } })
            if (!res.ok) setBrowserError(t(res.status === 504 ? 'preferences.browserOpenTimedOut' : 'preferences.browserOpenFailed'))
          } catch { setBrowserError(t('preferences.browserOpenFailed')) }
          finally { setBrowserPending(false) }
          break
        }
        case 'logout': logout.mutate(undefined, { onError: showError }); break
        case 'toggleDispatch':
          if (!onAgents || toggling || dispatch.pending) break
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
        case 'checkUpdate':
          if (checking) break
          setChecking(true)
          setCheckState(t('update.checking'))
          try {
            const info = await getUpdateInfo(undefined, true)
            if (info.has_update) {
              client.setQueryData(queryKeys.updatePresented, info.latest)
              setUpdateInfo(info)
            }
            client.setQueryData(queryKeys.update, info)
            setCheckState(info.check_state === 'unreachable' || (!info.latest && info.check_state !== 'ok') ? t('update.checkUnavailable') : '')
          } catch { setCheckState(t('update.checkUnavailable')) }
          finally { setChecking(false) }
          break
      }
    }
    return window.mygo?.on('slate:native-action', action => void handle(action))
  }, [navigate, onCreate, lang, setLang, setTheme, logout, showError, onAgents, toggling, dispatch, label, update.data, client, t, checking, browserPending])

  return updateInfo && <Suspense fallback={null}><UpdateDialog info={updateInfo} onClose={() => setUpdateInfo(null)} /></Suspense>
}
