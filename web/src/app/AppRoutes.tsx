// 路由表：不需要登录，所有页面都在外框里面。看板页、设置页、接入页体积较大，按路由懒加载，首屏只带看板列表。

import { useQueryClient } from '@tanstack/react-query'
import { getConnectGuide } from '@/lib/api/endpoints'
import { queryKeys } from '@/lib/queryKeys'
import { useDesktopApp } from './desktopApp'
import { isNativeShell } from './nativeShell'
import { lazy, useEffect, useState, type ComponentType } from 'react'
import { Route, Routes } from 'react-router-dom'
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
const SettingsPage = lazy(() => import('@/features/settings/SettingsPage'))
const SchedulesPage = desktopRoute(() => import('@/features/schedules/SchedulesPage'))
const ReviewPage = desktopRoute(() => import('@/features/review/ReviewPage'))
const ChatPage = desktopRoute(() => import('@/features/chat/ChatPage'))
const AgentsPage = lazy(() => import('@/features/agents/AgentsPage'))

/** 全部页面的路由 */
export function AppRoutes() {
  const client = useQueryClient()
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
    <Routes>
      <Route element={<AppShell agents={desktop ? <AgentsPage /> : undefined} />}>
        <Route index element={<BoardListPage />} />
        <Route path="b/:boardId" element={<BoardPage />} />
        <Route path="b/:boardId/settings" element={<SettingsPage />} />
        <Route path="schedules" element={<SchedulesPage />} />
        <Route path="review" element={<ReviewPage />} />
        <Route path="chat" element={<ChatPage />} />
        <Route path="agents" element={desktop ? <></> : <AgentsPage />} />
        <Route path="*" element={<NotFoundPage />} />
      </Route>
    </Routes>
  )
}
