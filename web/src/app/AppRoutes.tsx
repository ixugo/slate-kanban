// 路由表：不需要登录，所有页面都在外框里面。看板页、设置页、接入页体积较大，按路由懒加载，首屏只带看板列表。

import { useQueryClient } from '@tanstack/react-query'
import { getConnectGuide, getSnapshot } from '@/lib/api/endpoints'
import { queryKeys } from '@/lib/queryKeys'
import { useDesktopApp } from './desktopApp'
import { isNativeShell } from './nativeShell'
import { lazy, Suspense, useEffect, useState, type ComponentType } from 'react'
import { Route, Routes, useLocation, useMatch } from 'react-router-dom'
import { ProjectReveal } from '@/features/board/ProjectReveal'
import { BoardListPage } from '@/features/boards/BoardListPage'
import { AppShell } from './AppShell'
import { NotFoundPage } from './NotFoundPage'

// A cached import() still returns a promise. Mount the resolved page directly
// so the first visit doesn't suspend and wait for React's fallback throttle.
// Pin the choice per mount: a late preload must never reset an active editor.
function desktopRoute(load: () => Promise<{ default: ComponentType }>) {
  let ready: ComponentType | undefined
  const LazyPage = lazy(load)
  function Page() {
    const [Component] = useState(() => ready ?? LazyPage)
    return <Component />
  }
  return Object.assign(Page, { preload: async () => { ready = (await load()).default } })
}

const BoardPage = desktopRoute(() => import('@/features/board/BoardPage'))
const GitGraphPage = lazy(() => import('@/features/git/GitGraphPage'))
const SettingsPage = lazy(() => import('@/features/settings/SettingsPage'))
const SchedulesPage = desktopRoute(() => import('@/features/schedules/SchedulesPage'))
const ReviewPage = desktopRoute(() => import('@/features/review/ReviewPage'))
const ChatPage = desktopRoute(() => import('@/features/chat/ChatPage'))
const UsagePage = lazy(() => import('@/features/usage/UsagePage'))
const AgentsPage = lazy(() => import('@/features/agents/AgentsPage'))

// Both routes share the board underneath the graph, including on history back.
function ProjectPage() {
  const graph = !!useMatch('/b/:boardId/git')
  return (
    <div className="relative flex min-h-0 min-w-0 flex-1 flex-col">
      <div inert={graph} className="flex min-h-0 flex-1 flex-col">
        <BoardPage />
      </div>
      <ProjectReveal id="project-graph" label="Git Graph" open={graph}>
        <Suspense fallback={null}><GitGraphPage /></Suspense>
      </ProjectReveal>
    </div>
  )
}

/** 全部页面的路由 */
export function AppRoutes() {
  const client = useQueryClient()
  const location = useLocation()
  const [shown, setShown] = useState(location)
  const target = /^\/b\/(\d+)\/?$/.exec(location.pathname)
  const switching = !!target && /^\/b\/\d+\/?$/.test(shown.pathname) &&
    shown.pathname !== location.pathname && !window.matchMedia?.('(prefers-reduced-motion: reduce)').matches
  // Keep the outgoing board mounted during fade-out. Changing destination
  // cancels the timer, so rapid navigation only mounts the last selection.
  if (!switching && shown !== location) setShown(location)
  const targetId = Number(target?.[1])
  useEffect(() => {
    if (!switching) return
    void client.prefetchQuery({
      queryKey: queryKeys.board(targetId), queryFn: ({ signal }) => getSnapshot(targetId, signal),
    })
    const timer = window.setTimeout(() => setShown(location), 110)
    return () => window.clearTimeout(timer)
  }, [client, location, switching, targetId])
  const desktop = useDesktopApp() || isNativeShell()
  useEffect(() => {
    if (!desktop) return
    // Load the remaining local chunks one at a time. No board snapshots,
    // chat history or model catalogues are requested by the preload.
    const queue = [ReviewPage.preload, ChatPage.preload, BoardPage.preload, SchedulesPage.preload]
    // The local connection guide used to block the whole Agents page.
    // Share the existing cache and freshness policy, with no speculative retries.
    const guide = window.setTimeout(() => {
      void client.prefetchQuery({
        queryKey: queryKeys.connect, queryFn: ({ signal }) => getConnectGuide(signal), retry: false,
      })
    }, 220)
    let stopped = false
    const warm = () => {
      const load = queue.shift()
      if (!load || stopped) return
      void load().catch(() => {}).then(() => {
        if (!stopped) timer = window.setTimeout(warm, 60)
      })
    }
    let timer = window.setTimeout(warm, 100)
    return () => { stopped = true; window.clearTimeout(timer); window.clearTimeout(guide) }
  }, [client, desktop])
  return (
    <Routes location={shown}>
      <Route element={<AppShell switchingTo={switching ? targetId : undefined} agents={desktop ? <AgentsPage /> : undefined} />}>
        <Route index element={<BoardListPage />} />
        <Route path="b/:boardId" element={<ProjectPage />} />
        <Route path="b/:boardId/git" element={<ProjectPage />} />
        <Route path="b/:boardId/settings" element={<SettingsPage />} />
        <Route path="schedules" element={<SchedulesPage />} />
        <Route path="review" element={<ReviewPage />} />
        <Route path="usage" element={<UsagePage />} />
        <Route path="chat" element={<ChatPage />} />
        <Route path="agents" element={desktop ? <></> : <AgentsPage />} />
        <Route path="*" element={<NotFoundPage />} />
      </Route>
    </Routes>
  )
}
