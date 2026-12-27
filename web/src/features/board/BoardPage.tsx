import { useCollapsedColumns } from './useCollapsedColumns'
import { usePendingRemoval } from '../card/deferRemoval'
// 看板页：工具栏、搜索与筛选、列画布、任务弹窗与实时同步。

import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Link, useLocation, useMatch, useParams } from 'react-router-dom'
import { useTranslation } from '@/i18n/react'
import { ApiError } from '@/lib/api/client'
import { Button } from '@/components/ui/button'
import { Skeleton } from '@/components/ui/skeleton'
import { describeError } from '@/lib/errors'
import { parseId } from '@/lib/route'
import { useDocumentTitle } from '@/lib/useDocumentTitle'
import { needsReview } from '@/features/card/deliveryModel'
import { useBoardSnapshot, useBoardView } from './useBoard'
import { useBoardLive } from './useBoardLive'
import { useMoveCard } from './useMoveCard'
import { useBoardSearch } from './useBoardSearch'
import { useBoardFilters } from './useBoardFilters'
import { useCreateCard } from './useCreateCard'
import { ProjectReveal } from './ProjectReveal'
import { useBoardKeyboard } from './useBoardKeyboard'
import { BoardToolbar } from './BoardToolbar'
import { ActiveFilters } from './ActiveFilters'
import { buildFilterTerms, collectClaimers, collectTagOptions, countFilters } from './filters'
import { BoardCanvas } from './BoardCanvas'
import { BoardGone } from './BoardGone'
import { TooltipProvider } from '@/components/ui/tooltip'
import { useBoardViewMode } from './useBoardView'
import { LabelsProvider } from '@/features/labels/LabelsContext'
import type { Tag } from '@/lib/api/types'

/** 快照里没有标签库时用的空库，保持引用不变，避免上下文每次渲染都变 */
const NO_TAGS: Tag[] = []

const QuickChat = lazy(() => import('../chat/ChatPage'))
const CardDialog = lazy(() => import('@/features/card/CardDialog'))
const DispatchStatus = lazy(() => import('./DispatchStatus'))
const AcceptanceOverview = lazy(() => import('./AcceptanceOverview'))
const ActivityDrawer = lazy(() => import('@/features/activity/ActivityDrawer'))
const ArchiveDrawer = lazy(() => import('@/features/card/ArchiveDrawer'))
const ListView = lazy(() => import('./ListView'))

/** 看板主页面 */
export default function BoardPage() {
  const { t } = useTranslation()
  const { boardId: rawId } = useParams()
  const boardId = parseId(rawId)
  const { state } = useLocation()
  const graphOpen = !!useMatch('/b/:boardId/git')
  const [chatOpen, setChatOpen] = useState(false)
  const chatButton = useRef<HTMLButtonElement>(null)
  const closeChat = useCallback(() => {
    setChatOpen(false)
    chatButton.current?.focus()
  }, [])
  useEffect(() => {
    if (!chatOpen || graphOpen) return
    const escape = (event: KeyboardEvent) => {
      if (event.key !== 'Escape' || event.defaultPrevented || event.isComposing) return
      if (document.querySelector('[role="dialog"][data-state="open"], [role="listbox"], [role="menu"][data-state="open"]')) return
      event.preventDefault()
      closeChat()
    }
    window.addEventListener('keydown', escape)
    return () => window.removeEventListener('keydown', escape)
  }, [chatOpen, closeChat, graphOpen])
  const [dismissed, setDismissed] = useState(false)
  const searchRef = useRef<HTMLInputElement>(null)
  const [gone, setGone] = useState(false)
  const [addColumnId, setAddColumnId] = useState<number | null>(null)
  const [listAddOpen, setListAddOpen] = useState(false)
  // 活动抽屉：第一次打开时才加载代码（loaded），之后开关只改 open，关闭动画才播得完
  const [dispatchOpen, setDispatchOpen] = useState(false)
  const [overview, setOverview] = useState(false)
  const [archive, setArchive] = useState({ open: false, loaded: false })
  const [activity, setActivity] = useState({ open: false, loaded: false })
  const { mode: viewMode, setMode: setViewMode } = useBoardViewMode(boardId ?? 0)

  const { data: raw, error, isPending, refetch } = useBoardSnapshot(boardId)
  const pendingRemoval = usePendingRemoval()
  const snapshot = useMemo(() => !raw || !pendingRemoval.size ? raw : {...raw, cards:raw.cards.filter(c=>!pendingRemoval.has(c.id))}, [raw,pendingRemoval])
  const { columns, cardsById } = useBoardView(snapshot)
  const firstTask = !dismissed && state?.firstTask ? cardsById.get(state.firstTask) : undefined
  const { filters, setFilters, clear: clearFilters } = useBoardFilters(boardId)
  const filterTerms = useMemo(() => buildFilterTerms(filters), [filters])
  const filterCount = countFilters(filters)
  const tagOptions = useMemo(() => collectTagOptions(snapshot?.cards ?? []), [snapshot])
  const claimers = useMemo(() => collectClaimers(snapshot?.cards ?? []), [snapshot])
  const search = useBoardSearch(boardId, filterTerms)
  const [reviewOnly, setReviewOnly] = useState(false)
  const collapse = useCollapsedColumns(boardId ?? 0, columns, reviewOnly, raw)
  const visibleIds = useMemo(() => {
    if (!reviewOnly || !snapshot) return search.visibleIds
    return new Set(snapshot.cards
      .filter(card => (!search.visibleIds || search.visibleIds.has(card.id)) && needsReview(card, snapshot))
      .map(card => card.id))
  }, [reviewOnly, snapshot, search.visibleIds])
  const move = useMoveCard(boardId ?? 0)
  const create = useCreateCard(boardId ?? 0)

  const onGone = useCallback(() => setGone(true), [])

  const live = useBoardLive({ boardId, onGone })

  useDocumentTitle(snapshot?.name)

  const dragDisabled = reviewOnly || filterCount > 0

  const focusFirstAdd = useCallback(() => {
    const first = columns[0]
    if (first) setAddColumnId(first.id)
  }, [columns])

  const clearSearchAndAdd = useCallback(() => {
    search.setQuery('')
    clearFilters()
    setReviewOnly(false)
    setAddColumnId(null)
  }, [search, clearFilters])

  const openNewCard = useCallback(() => {
    if (viewMode === 'list') setListAddOpen(true)
    else focusFirstAdd()
  }, [viewMode, focusFirstAdd])

  useBoardKeyboard({
    searchRef,
    onNewCard: openNewCard,
    onFocusSearch: () => searchRef.current?.focus(),
    onEscape: clearSearchAndAdd,
    disabled: boardId === null || gone || chatOpen || graphOpen,
  })

  if (boardId === null) {
    return (
      <div className="flex flex-1 flex-col items-center justify-center gap-3 p-8 text-center">
        <p>{t('notFound.body')}</p>
        <Button asChild>
          <Link to="/">{t('notFound.home')}</Link>
        </Button>
      </div>
    )
  }

  if (gone) return <BoardGone />

  if (isPending) {
    return (
      <div className="flex flex-1 flex-col gap-2 p-4">
        <Skeleton className="h-10 w-full" />
        <Skeleton className="min-h-64 flex-1" />
      </div>
    )
  }

  if (error) {
    if (error instanceof ApiError && error.status === 404) return <BoardGone />
    const { message } = describeError(error, t)
    return (
      <div role="alert" className="m-4 flex flex-col gap-2 border border-destructive/40 p-4">
        <p className="text-destructive">{message}</p>
        <Button variant="outline" onClick={() => void refetch()}>
          {t('common.retry')}
        </Button>
      </div>
    )
  }

  if (!snapshot) return null

  if (columns.length === 0) {
    return (
      <div className="flex flex-1 flex-col items-center justify-center gap-3 p-8 text-center">
        <h2 className="font-semibold">{t('board.noColumns.title')}</h2>
        <p className="text-muted-foreground">{t('board.noColumns.body')}</p>
        <Button asChild>
          <Link to={`/b/${boardId}/settings`}>{t('board.noColumns.cta')}</Link>
        </Button>
      </div>
    )
  }

  return (
    <TooltipProvider delayDuration={300}>
      <LabelsProvider boardId={boardId} tags={snapshot.tags ?? NO_TAGS}>
      <div className="flex min-h-0 flex-1 flex-col">
        <BoardToolbar
          chatOpen={chatOpen}
          onToggleChat={button => {
            if (chatOpen) return closeChat()
            chatButton.current = button
            setChatOpen(true)
          }}
          board={snapshot}
          searchRef={searchRef}
          query={search.query}
          onQueryChange={search.setQuery}
          noResults={(visibleIds?.size ?? snapshot.cards.length) === 0}
          truncated={search.truncated}
          syntaxError={search.syntaxError}
          searching={search.searching}
          reviewOnly={reviewOnly}
          onToggleReviewOnly={() => setReviewOnly(value => !value)}
          searchActive={reviewOnly || search.query.trim().length > 0 || filterCount > 0}
          filter={{ filters, onChange: setFilters, columns, tags: tagOptions, claimers }}
          liveState={live.state}
          onLiveRetry={live.retry}
          viewMode={viewMode}
          onViewModeChange={setViewMode}
          onActivityOpen={() => setActivity({ open: true, loaded: true })}
          onDispatchOpen={() => setDispatchOpen(true)}
          onOverviewOpen={() => setOverview(true)}
          onArchiveOpen={() => setArchive({ open: true, loaded: true })}
        />
        <div className="board-split flex min-h-0 min-w-0 flex-1 overflow-hidden">
          <div className="board-pane relative flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden">
            <div inert={chatOpen} className="flex min-h-0 min-w-0 flex-1 flex-col">
              {firstTask && <div className="mx-4 mb-3 flex items-center gap-3 rounded-xl bg-muted px-4 py-2 text-ui" role="status">
                <Link className="font-medium underline" to={'?card='+firstTask.id}>{firstTask.key}</Link>
                <span className="flex-1">{t('setup.track')}</span>
                <Button size="sm" variant="ghost" onClick={()=>setDismissed(true)}>{t('common.close')}</Button>
              </div>}
              <ActiveFilters filters={filters} columns={columns} onChange={setFilters} />
              {viewMode === 'board' && dragDisabled && (
                <p className="border-b bg-muted/40 px-3 py-1 text-center text-[11px] text-muted-foreground">{t('board.dragDisabledFilters')}</p>
              )}
              {viewMode === 'board' ? (
                <BoardCanvas
                  key={boardId}
                  reviewOnly={reviewOnly}
                  collapse={collapse}
                  columns={columns}
                  cardsById={cardsById}
                  visibleIds={visibleIds}
                  highlights={search.highlights}
                  dragDisabled={dragDisabled}
                  onClearSearch={search.query ? () => search.setQuery('') : undefined}
                  onMove={(cardId, plan) => move.mutate({ cardId, plan })}
                  addColumnId={addColumnId}
                  onAddOpen={setAddColumnId}
                  onAddClose={() => setAddColumnId(null)}
                  onAddCard={(columnId, title) => create.mutateAsync({ columnId, title })}
                  addBusy={create.isPending}
                />
              ) : (
                <Suspense fallback={null}>
                  <ListView
                    reviewOnly={reviewOnly}
                    columns={columns}
                    cards={snapshot.cards}
                    visibleIds={visibleIds}
                    highlights={search.highlights}
                    listAddOpen={listAddOpen}
                    onListAddOpen={() => setListAddOpen(true)}
                    onListAddClose={() => setListAddOpen(false)}
                    onAddCard={(title) => {
                      const first = columns[0]
                      if (first) create.mutate({ columnId: first.id, title })
                    }}
                    addBusy={create.isPending}
                  />
                </Suspense>
              )}
            </div>
            <ProjectReveal keepMounted id="board-chat" label={t('chat.boardShortcut')} open={chatOpen}>
              <Suspense fallback={<div className="m-auto text-muted-foreground">{t('common.loading')}</div>}>
                <QuickChat quickBoard={boardId} onOpenTask={closeChat} />
              </Suspense>
            </ProjectReveal>
          </div>
          <Suspense fallback={null}>
            <CardDialog reviewOnly={reviewOnly} boardId={boardId} visibleIds={visibleIds} />
          </Suspense>
        </div>
        {dispatchOpen && <Suspense fallback={null}>
          <DispatchStatus boardId={boardId} cards={snapshot.cards} close={() => setDispatchOpen(false)} />
        </Suspense>}
        {overview && (
          <Suspense fallback={null}>
            <AcceptanceOverview cards={snapshot.cards} open={overview} onOpenChange={setOverview} />
          </Suspense>
        )}
        {archive.loaded && (
          <Suspense fallback={null}>
            <ArchiveDrawer boardId={boardId} open={archive.open} onOpenChange={(open) => setArchive({ open, loaded: true })} />
          </Suspense>
        )}
        {activity.loaded && (
          <Suspense fallback={null}>
            <ActivityDrawer
              boardId={boardId}
              open={activity.open}
              onOpenChange={(open) => setActivity((prev) => ({ ...prev, open }))}
              cardsById={cardsById}
              engineers={snapshot.engineers ?? []}
            />
          </Suspense>
        )}
      </div>
      </LabelsProvider>
    </TooltipProvider>
  )
}
