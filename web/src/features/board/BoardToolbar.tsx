// 看板页顶栏：名称、搜索与筛选、活动、归档、实时状态。

import type { RefObject } from 'react'
import { ClipboardCheckIcon, ActivityIcon, ArchiveIcon, EllipsisIcon, LayoutGridIcon, ListIcon, MessageSquarePlusIcon } from 'lucide-react'
import { DropdownMenu } from 'radix-ui'
import { Link } from 'react-router-dom'
import { useDesktopChat } from '@/lib/useDesktopChat'
import { useTranslation } from '@/i18n/react'
import { Button } from '@/components/ui/button'
import type { Board } from '@/lib/api/types'
import { FilterPopover, type FilterPopoverProps } from './FilterPopover'
import { SearchBox } from './SearchBox'
import { LiveStatus } from './LiveStatus'
import type { LiveState } from './useBoardLive'
import type { BoardViewMode } from './useBoardView'
import { cn } from '@/lib/utils'

interface BoardToolbarProps {
  board: Board
  searchRef: RefObject<HTMLInputElement | null>
  query: string
  onQueryChange: (q: string) => void
  noResults: boolean
  truncated: boolean
  syntaxError: string
  searching: boolean
  searchActive: boolean
  reviewOnly?: boolean
  onToggleReviewOnly?: () => void
  /** 「筛选」按钮和弹层的数据 */
  filter: FilterPopoverProps
  liveState: LiveState
  onLiveRetry: () => void
  gone?: boolean
  viewMode: BoardViewMode
  onViewModeChange: (mode: BoardViewMode) => void
  onActivityOpen: () => void
  onArchiveOpen: () => void
}

/** 看板画布上方的工具栏 */
export function BoardToolbar({
  board,
  searchRef,
  query,
  onQueryChange,
  noResults,
  truncated,
  syntaxError,
  searching,
  searchActive,
  reviewOnly,
  onToggleReviewOnly,
  filter,
  liveState,
  onLiveRetry,
  gone,
  viewMode,
  onViewModeChange,
  onActivityOpen,
  onArchiveOpen,
}: BoardToolbarProps) {
  const { t } = useTranslation()
  const desktopChat = useDesktopChat()
  const menuItemClass = 'flex cursor-default items-center gap-2 rounded-lg px-2.5 py-2 outline-none data-highlighted:bg-accent [&_svg]:size-4 [&_svg]:shrink-0'
  return (
    <form
      className="flex shrink-0 flex-col gap-3 px-4 pt-4 pb-3 sm:flex-row sm:items-start sm:px-6"
      onSubmit={(e) => e.preventDefault()}
    >
      <div className="flex min-h-9 min-w-0 items-center gap-2.5">
        <h1 className="truncate text-title font-semibold tracking-tight">{board.name}</h1>
        {desktopChat && (
          <Button asChild variant="outline" size="icon" className="size-9 border-input bg-field">
            <Link to={`/chat?board=${board.id}&task=1`} aria-label={t('chat.boardShortcut')} title={t('chat.boardShortcut')}>
              <MessageSquarePlusIcon aria-hidden />
            </Link>
          </Button>
        )}
        <div
          className="flex shrink-0 rounded-full border bg-muted/50 p-0.5"
          role="group"
          aria-label={t('board.viewToggle')}
        >
          <button
            type="button"
            aria-pressed={viewMode === 'board'}
            title={t('board.viewBoard')}
            className={cn(
              'inline-flex size-8 items-center justify-center rounded-full transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring',
              viewMode === 'board' ? 'bg-background shadow-sm' : 'text-muted-foreground hover:text-foreground',
            )}
            onClick={() => onViewModeChange('board')}
          >
            <LayoutGridIcon className="size-4" aria-hidden />
            <span className="sr-only">{t('board.viewBoard')}</span>
          </button>
          <button
            type="button"
            aria-pressed={viewMode === 'list'}
            title={t('board.viewList')}
            className={cn(
              'inline-flex size-8 items-center justify-center rounded-full transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring',
              viewMode === 'list' ? 'bg-background shadow-sm' : 'text-muted-foreground hover:text-foreground',
            )}
            onClick={() => onViewModeChange('list')}
          >
            <ListIcon className="size-4" aria-hidden />
            <span className="sr-only">{t('board.viewList')}</span>
          </button>
        </div>
      </div>
      <div className="flex min-w-0 flex-1 items-start gap-3 sm:justify-end">
        <SearchBox
          ref={searchRef}
          query={query}
          onChange={onQueryChange}
          noResults={noResults}
          truncated={truncated}
          syntaxError={syntaxError}
          searching={searching}
          active={searchActive}
          actions={(
            <>
              {onToggleReviewOnly && (
                <Button type="button" variant="outline" aria-pressed={reviewOnly}
                  aria-label={t('card.reviewOnly')} title={t('card.reviewOnly')}
                  className={cn('h-9 shrink-0 rounded-full border-input bg-field px-2.5',
                    reviewOnly && 'border-amber-400/60 bg-amber-100 text-amber-900 hover:bg-amber-200 dark:bg-amber-400/15 dark:text-amber-300')}
                  onClick={onToggleReviewOnly}>
                  <ClipboardCheckIcon aria-hidden />
                  <span className="hidden lg:inline">{t('card.reviewOnly')}</span>
                </Button>
              )}
              <FilterPopover {...filter} />
              <DropdownMenu.Root modal={false}>
                <DropdownMenu.Trigger asChild>
                  <Button type="button" variant="outline" size="icon" className="size-9 border-input bg-field" aria-label={t('common.more')}>
                    <EllipsisIcon aria-hidden />
                  </Button>
                </DropdownMenu.Trigger>
                <DropdownMenu.Portal>
                  <DropdownMenu.Content
                    align="end"
                    sideOffset={4}
                    collisionPadding={12}
                    className="z-50 min-w-36 rounded-xl material-panel p-1 text-ui text-popover-foreground"
                  >
                    <DropdownMenu.Item className={menuItemClass} onSelect={onActivityOpen}>
                      <ActivityIcon aria-hidden />
                      {t('activity.open')}
                    </DropdownMenu.Item>
                    <DropdownMenu.Item className={menuItemClass} onSelect={onArchiveOpen}>
                      <ArchiveIcon aria-hidden />
                      {t('card.archive.title')}
                    </DropdownMenu.Item>
                  </DropdownMenu.Content>
                </DropdownMenu.Portal>
              </DropdownMenu.Root>
            </>
          )}
        />
        <LiveStatus state={liveState} onRetry={onLiveRetry} gone={gone} />
      </div>
    </form>
  )
}
