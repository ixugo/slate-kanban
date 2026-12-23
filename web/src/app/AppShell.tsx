// 所有页面共用的外框：窗口标题栏、项目导航和页面内容区。

import { PageFallback } from './PageFallback'
import { MenuIcon } from '@/app/MenuIcon'
import { Activity, lazy, Suspense, useState, type ReactElement } from 'react'
import { ContextMenu } from 'radix-ui'
import { useTranslation } from '@/i18n/react'
import { Link, NavLink, Outlet, useLocation, useMatch, useNavigate } from 'react-router-dom'
import { Button } from '@/components/ui/button'
import { useDesktopChat } from '@/lib/useDesktopChat'
import { pendingDraftCount, useDraftSets } from '@/features/chat/draftStore'
import { projectDrag } from '@/features/boards/projectOrder'
import { useBoards } from '@/features/boards/useBoards'
import { UpdatePrompt } from '@/features/update/UpdatePrompt'
import { agentsSearchFromBoardSlug } from '@/lib/agentsProject'
import { parseId } from '@/lib/route'
import { cn } from '@/lib/utils'
import { DispatchSidebar } from '@/features/agents/DesktopDispatch'
import { CheckUpdatesButton } from '@/features/update/CheckUpdatesButton'
import { AppSettingsButton } from './AppSettingsButton'
import { windowTitlebar } from './windowDrag'
import { isNativeShell } from './nativeShell'
const NativeShellBridge = lazy(() => import('./NativeShellBridge').then(m => ({ default: m.NativeShellBridge })))

const navItem = 'flex min-h-9 items-center gap-2.5 rounded-lg px-3 text-ui font-medium outline-none transition-colors hover:bg-secondary focus-visible:ring-2 focus-visible:ring-ring'
const selected = 'bg-secondary text-foreground'
const contextItem = 'flex cursor-default items-center gap-2 rounded-lg px-2.5 py-2 outline-none data-highlighted:bg-accent [&_svg]:size-4 [&_svg]:shrink-0'
const CreateBoardDialog = lazy(() =>
  import('@/features/boards/CreateBoardDialog').then((m) => ({ default: m.CreateBoardDialog })),
)

/** 项目入口和各项目行的右键菜单；项目设置始终打开被右键点击的项目。 */
function ProjectContextMenu({ children, boardId, currentId }: {
  children: ReactElement
  currentId?: number | null
  boardId?: number
}) {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const project = boardId ?? currentId

  return (
    <ContextMenu.Root modal={false}>
      <ContextMenu.Trigger asChild>{children}</ContextMenu.Trigger>
      <ContextMenu.Portal>
        <ContextMenu.Content
          collisionPadding={12}
          className="z-50 min-w-40 rounded-xl material-panel p-1 text-ui text-popover-foreground"
        >
          <ContextMenu.Item className={contextItem} onSelect={() => navigate(project ? `/chat?board=${project}` : '/chat', {state:{newSession:true}})}>
            <MenuIcon name="plus" small />
            {t('chat.new')}
          </ContextMenu.Item>
          {boardId !== undefined && (
            <ContextMenu.Item className={contextItem} onSelect={() => navigate(`/b/${boardId}/settings`)}>
              <MenuIcon name="settings" />
              {t('board.settings')}
            </ContextMenu.Item>
          )}
        </ContextMenu.Content>
      </ContextMenu.Portal>
    </ContextMenu.Root>
  )
}

export function AppShell({ agents, switchingTo }: { agents?: ReactElement; switchingTo?: number }) {
  const { t } = useTranslation()
  const [sidebarOpen, setSidebarOpen] = useState(() => window.innerWidth >= 640)
  const [creating, setCreating] = useState(false)
  const { search } = useLocation()
  const onChat = useMatch('/chat') !== null
  const onAgents = useMatch('/agents') !== null
  const boardMatch = useMatch('/b/:boardId/*')
  const boardId = parseId(boardMatch?.params.boardId)
  const selectedBoardId = switchingTo ?? boardId
  const onGraph = useMatch('/b/:boardId/git') !== null
  const onBoardSettings = useMatch('/b/:boardId/settings') !== null
  const { data: boards, isPending } = useBoards(15000)
  const sets = useDraftSets()
  const desktopChat = useDesktopChat()
  const reviewCount = (boards ?? []).reduce((sum,b) => sum + (b.review_count ?? 0), 0)
    + (desktopChat ? Object.values(sets).reduce((sum,set) => sum + pendingDraftCount(set), 0) : 0)
  const current = boards?.find((board) => board.id === selectedBoardId)
  const agentsSearch = onAgents ? search : agentsSearchFromBoardSlug(current?.slug)
  const native = isNativeShell()
  const toggleLabel = t(sidebarOpen ? 'nav.collapseSidebar' : 'nav.expandSidebar')

  return (
    <div data-slate-workspace="" data-inline-titlebar={!native && (onChat || (!!boardId && !onBoardSettings))} className="flex h-dvh flex-col">
      <a
        href="#main"
        className="app-skip-link sr-only z-50 rounded-full bg-background px-4 py-2 text-ui shadow-float focus:not-sr-only focus:absolute focus:top-3 focus:left-3"
      >
        {t('nav.skipToContent')}
      </a>
      <header
        className={cn('window-titlebar app-header z-30 flex h-12 shrink-0 items-center gap-2 border-b dark:border-b-0 bg-background px-3', native && 'hidden')}
        data-sidebar-open={sidebarOpen}
        {...windowTitlebar}
      >
        <Button
          variant="ghost"
          size="icon"
          aria-label={toggleLabel}
          title={toggleLabel}
          aria-expanded={sidebarOpen}
          aria-controls="app-sidebar"
          onClick={() => setSidebarOpen((open) => !open)}
        >
          <MenuIcon name="sidebar" />
        </Button>
      </header>
      <div className="relative flex min-h-0 flex-1">
        {!native && <aside
          id="app-sidebar"
          data-collapsed={!sidebarOpen}
          inert={!sidebarOpen}
          aria-hidden={!sidebarOpen}
          className="absolute inset-y-0 left-0 z-20 flex w-56 shrink-0 flex-col bg-sidebar px-3 pt-4 pb-3 shadow-lg sm:static sm:shadow-none"
        >
          <nav className="flex min-h-0 flex-1 flex-col gap-2" aria-label={t('nav.navigation')}>
            <NavLink to={boardId ? `/chat?board=${boardId}` : '/chat'} className={({ isActive }) => cn(navItem, isActive && selected)}>
              <MenuIcon name="chat" />
              {t('nav.chat')}
            </NavLink>
            <NavLink to="/review" className={({ isActive }) => cn(navItem, isActive && selected)}>
              <MenuIcon name="review" />
              {t('nav.review')}
              {reviewCount > 0 && <span className="ms-auto min-w-5 rounded-full bg-red-600 px-1.5 text-center text-xs leading-5 font-semibold text-white tabular-nums">{reviewCount}</span>}
            </NavLink>
            <ProjectContextMenu currentId={boardId}>
              <div className="flex items-center gap-1">
                <NavLink end to="/" className={({ isActive }) => cn(navItem, 'min-w-0 flex-1', isActive && selected)}>
                  <MenuIcon name="projects" />
                  {t('nav.boards')}
                </NavLink>
                <Button
                  variant="ghost"
                  size="icon-sm"
                  className="mr-1"
                  aria-label={t('boards.new')}
                  title={t('boards.new')}
                  onClick={() => setCreating(true)}
                >
                  <MenuIcon name="plus" small />
                </Button>
              </div>
            </ProjectContextMenu>
            <ul className="min-h-0 space-y-0.5 overflow-y-auto pl-2" aria-label={t('nav.allBoards')} aria-busy={isPending}>
              {boards?.map((board) => (
                <ProjectContextMenu key={board.id} boardId={board.id}>
                  <li className={cn('flex items-center rounded-lg', board.id === selectedBoardId && selected)}>
                    <Link
                      {...projectDrag(boards, board.id)}
                      to={`/b/${board.id}`}
                      aria-current={board.id === selectedBoardId && !onGraph && !onBoardSettings ? 'page' : undefined}
                      className={cn(navItem, 'min-w-0 flex-1 font-normal', board.id === selectedBoardId ? 'font-medium' : 'text-muted-foreground')}
                    >
                      <MenuIcon name="folder" small />
                      <span className="truncate">{board.name}</span>
                    </Link>
                    {board.id === selectedBoardId && (
                      <Button asChild variant="ghost" size="icon-sm" className="mr-1">
                        <Link
                          to={`/b/${board.id}/settings`}
                          aria-label={t('board.settings')}
                          title={t('board.settings')}
                          aria-current={onBoardSettings ? 'page' : undefined}
                        >
                          <MenuIcon name="settings" />
                        </Link>
                      </Button>
                    )}
                  </li>
                </ProjectContextMenu>
              ))}
            </ul>
            <NavLink to={{ pathname: '/agents', search: agentsSearch }} className={({ isActive }) => cn(navItem, isActive && selected)}>
              <MenuIcon name="agents" />
              {t('nav.agents')}
            </NavLink>
            <NavLink to="/usage" className={({ isActive }) => cn(navItem, isActive && selected)}>
              <MenuIcon name="usage" />
              {t('usage.title')}
            </NavLink>
            <NavLink to="/schedules" className={({ isActive }) => cn(navItem, isActive && selected)}>
              <MenuIcon name="schedules" />
              {t("nav.schedules")}
            </NavLink>
          </nav>
          <div className="mt-3 border-t pt-3">
            <CheckUpdatesButton />
            <DispatchSidebar />
            <AppSettingsButton sidebar />
          </div>
        </aside>}
        <main
          id="main"
          tabIndex={-1}
          inert={switchingTo !== undefined}
          className={cn('flex min-h-0 min-w-0 flex-1 flex-col overflow-auto outline-none motion-safe:transition-opacity',
            switchingTo !== undefined ? 'opacity-0 duration-100 ease-in' : 'duration-150 ease-out')}
        >
          <Suspense fallback={<PageFallback />}><Outlet key={boardId ?? 'global'} /></Suspense>
          {/* Keep only the static Agent controls. Activity disconnects query
              subscriptions and polling while another page is visible. */}
          {agents && <Activity mode={onAgents ? 'visible' : 'hidden'}>
            <Suspense fallback={<PageFallback />}>{agents}</Suspense>
          </Activity>}
        </main>
      </div>
      {creating && (
        <Suspense fallback={null}>
          <CreateBoardDialog open={creating} onOpenChange={setCreating} />
        </Suspense>
      )}
      {native && <>
        <Suspense fallback={null}>
          <NativeShellBridge reviewCount={reviewCount} boards={boards} boardId={boardId} agentsSearch={agentsSearch} onCreate={() => setCreating(true)} />
        </Suspense>
      </>}
      <UpdatePrompt />
    </div>
  )
}
