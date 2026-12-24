// 任务的「评论和活动」：最上面是写评论的编辑器，下面把评论和这个任务发生过的事（建卡、换列、认领、自动化……）
// 按时间从新到旧排在一起；「显示详情」可以收起事件，只看评论。Ctrl/Cmd+Enter 发送评论。

import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useEffect, useMemo, useRef, useState } from 'react'
import { BotIcon, ChevronDownIcon, UserIcon, ZapIcon } from 'lucide-react'
import { useTranslation } from '@/i18n/react'
import { useLanguage } from '@/i18n/useLanguage'
import { addComment, deleteComment } from '@/lib/api/endpoints'
import type { ActorKind, BoardEvent, Comment, Engineer } from '@/lib/api/types'
import { Button } from '@/components/ui/button'
import { LazyEditor, type LiveEditorDraft } from '@/features/editor/LazyEditor'
import { agentDisplayName, describeEvent, eventActorLabel } from '@/features/activity/describeEvent'
import { EventPreviousValues } from '@/features/activity/EventPreviousValues'
import { ViewChangeLink } from '@/features/activity/ViewChangeLink'
import { Markdown, type CardReferenceRenderer } from '@/lib/markdown'
import { COMMENT_MAX } from '@/lib/limits'
import { queryKeys } from '@/lib/queryKeys'
import { useErrorToast } from '@/lib/useErrorToast'
import { formatDateTime, formatRelative, parseTime } from '@/lib/format'
import { useCardActivity } from './useCardActivity'
import { decisionIndex } from './decisionIndex'
import { visibleCommentBody } from './commentDisplay'
import { buildTimeline, reportArchiveTarget, splitReportArchive, type TimelineItem } from './timeline'

interface CardTimelineProps {
  cardId: number
  boardId: number
  comments: Comment[]
  engineers: readonly Engineer[]
  renderCardReference: CardReferenceRenderer
  readOnly?: boolean
  focusComment?: { id: number }
}

const ACTOR_ICONS: Record<ActorKind, typeof UserIcon> = { human: UserIcon, agent: BotIcon, system: ZapIcon }
const JUST_NOW_MS = 60_000

function CommentTime({ createdAt, lang, justNow }: { createdAt: string; lang: string; justNow: string }) {
  const [now, setNow] = useState(Date.now)
  const timestamp = parseTime(createdAt)
  const age = timestamp === null ? Infinity : now - timestamp
  const isRecent = age >= 0 && age < JUST_NOW_MS
  useEffect(() => {
    if (!isRecent) return
    const timer = window.setTimeout(() => setNow(Date.now()), JUST_NOW_MS - age)
    return () => window.clearTimeout(timer)
  }, [age, isRecent])

  return (
    <time dateTime={createdAt} title={formatDateTime(createdAt, lang)} className="font-mono">
      {isRecent ? justNow : formatRelative(createdAt, lang)}
    </time>
  )
}

/** 时间线上的一条事件：图标、谁做了什么、补充说明和时间 */
function EventLine({ event, engineers, renderCardReference }: { event: BoardEvent; engineers: readonly Engineer[]; renderCardReference: CardReferenceRenderer }) {
  const { t } = useTranslation()
  const { lang } = useLanguage()
  const { text, detail, descriptionChangeId, previousValues } = describeEvent(event, t, engineers)
  const Icon = ACTOR_ICONS[event.actor_kind] ?? ZapIcon
  return (
    <li className="flex gap-2.5 px-1 text-ui">
      <span className="mt-0.5 flex size-5 shrink-0 items-center justify-center rounded-full bg-secondary text-muted-foreground">
        <Icon className="size-3" aria-hidden />
      </span>
      <div className="min-w-0 flex-1">
        <p className="break-words">
          <span className="font-medium">{eventActorLabel(event, engineers, t)}</span>{' '}
          <span className="text-muted-foreground">{text}</span>
          {descriptionChangeId !== undefined && <ViewChangeLink cardId={event.card_id} changeId={descriptionChangeId} />}
        </p>
        {detail !== '' && <p className="line-clamp-2 text-xs break-words text-muted-foreground">{detail}</p>}
        <EventPreviousValues values={previousValues} renderReference={(_, number) => renderCardReference(number, `#${number}`)} />
        <time dateTime={event.created_at} title={formatDateTime(event.created_at, lang)} className="font-mono text-[0.6875rem] text-muted-foreground">
          {formatRelative(event.created_at, lang)}
        </time>
      </div>
    </li>
  )
}

/** 评论和活动 */
export function CardTimeline({ cardId, boardId, comments, engineers, renderCardReference, readOnly, focusComment }: CardTimelineProps) {
  const { t } = useTranslation()
  const { lang } = useLanguage()
  const [body, setBody] = useState<LiveEditorDraft>({ value: '' })
  const [showDetails, setShowDetails] = useState(true)
  const [archiveOpen, setArchiveOpen] = useState(false)
  const [focus, setFocus] = useState<{ id: number }>()
  const lastScrolled = useRef<{ id: number }>(undefined)
  const queryClient = useQueryClient()
  const toastError = useErrorToast()
  const activity = useCardActivity(boardId, cardId, showDetails)
  const { locked } = decisionIndex(comments ?? [])
  const { active, archived } = useMemo(() => splitReportArchive(buildTimeline(comments ?? [], activity.data?.events ?? [], showDetails)), [comments, activity.data, showDetails])
  const archivedIds = useMemo(() => new Set(archived.map(item => item.id)), [archived])
  const referencedIds = useMemo(() => new Set(archived.map(item => reportArchiveTarget(item.comment))), [archived])
  const commentIds = useMemo(() => new Set((comments ?? []).filter(comment => comment.body.trim()).map(comment => comment.id)), [comments])

  // A raw evidence link may target an archived comment, including one whose
  // consolidation was itself archived in a later round. Open the history
  // before locating the original; don't reopen it after the user closes it.
  useEffect(() => { if (focusComment) setFocus(focusComment) }, [focusComment])
  useEffect(() => {
    if (!focus || lastScrolled.current === focus) return
    if (archivedIds.has(focus.id) && !archiveOpen) { setArchiveOpen(true); return }
    const target = document.getElementById(`card-comment-${cardId}-${focus.id}`)
    if (target) {
      target.scrollIntoView?.({ block: 'center' })
      lastScrolled.current = focus
    }
  }, [cardId, focus, archivedIds, archiveOpen, active])

  const send = useMutation({
    mutationFn: (value: string) => addComment(cardId, value.trim().slice(0, COMMENT_MAX)),
    onSuccess: () => {
      setBody({ value: '' })
      void queryClient.invalidateQueries({ queryKey: queryKeys.card(cardId) })
      void queryClient.invalidateQueries({ queryKey: queryKeys.board(boardId) })
    },
    onError: toastError,
  })

  const remove = useMutation({
    mutationFn: (id: number) => deleteComment(id),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: queryKeys.card(cardId) })
      void queryClient.invalidateQueries({ queryKey: queryKeys.board(boardId) })
    },
    onError: toastError,
  })

  /** 作者类型的叫法：人写的叫"我"，系统消息叫"系统"，agent 叫 Agent */
  const kindLabel = (kind: Comment['author_kind']) => t(`card.comment.${kind}` as 'card.comment.human')

  // Archived evidence uses the same Markdown renderer, so screenshots,
  // checklists, code and task references remain intact when expanded.
  const commentLine = (item: Extract<TimelineItem, { kind: 'comment' }>) => {
    const target = reportArchiveTarget(item.comment)
    return <li id={`card-comment-${cardId}-${item.id}`} key={`c${item.id}`} className={`rounded-2xl bg-secondary/60 p-3.5 ${focus?.id === item.id ? 'ring-2 ring-primary/60' : ''}`}>
      <div className="mb-1 flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
        <span className="font-medium text-foreground">
          {item.comment.author_kind === 'agent' ? agentDisplayName(item.comment.author, engineers) : kindLabel(item.comment.author_kind)}
        </span>
        {item.comment.author_kind === 'agent' && <span>{kindLabel(item.comment.author_kind)}</span>}
        <CommentTime createdAt={item.comment.created_at} lang={lang} justNow={t('card.comment.justNow')} />
        {(target !== undefined || referencedIds.has(item.id)) && <span className="font-mono">{t('card.timeline.commentId', { id: item.id })}</span>}
        {!readOnly && !locked.has(item.comment.id) && target === undefined && <Button type="button" variant="ghost" size="xs" className="ml-auto" onClick={() => remove.mutate(item.comment.id)}>
          {t('common.delete')}
        </Button>}
      </div>
      {target !== undefined && <div className="mb-2 text-xs text-muted-foreground">
        {commentIds.has(target) ? <button type="button" className="text-primary underline underline-offset-2" onClick={() => setFocus({ id: target })}>{t('card.timeline.archivedBy', { id: target })}</button> : t('card.timeline.archivedBy', { id: target })}
      </div>}
      <Markdown source={visibleCommentBody(item.comment)} renderCardReference={renderCardReference} />
    </li>
  }

  return (
    <section className="space-y-3">
      <div className="flex items-center justify-between gap-2">
        <h3 className="text-body font-semibold tracking-tight">{t('card.timeline.title')}</h3>
        <Button type="button" variant="ghost" size="xs" aria-pressed={showDetails} onClick={() => setShowDetails((v) => !v)}>
          {showDetails ? t('card.timeline.hideDetails') : t('card.timeline.showDetails')}
        </Button>
      </div>
      {!readOnly && <LazyEditor
        compact
        {...body}
        onChange={setBody}
        max={COMMENT_MAX}
        placeholder={t('card.comment.placeholder')}
        label={t('card.comment.title')}
        onSubmit={(value) => value.trim() && send.mutate(value)}
        boardId={boardId}
        toolbarOnFocus
      />}
      {!readOnly && body.value.trim() && (
        // mousedown 时不让编辑区失焦：失焦会收起记号和图片旁的原文，按钮被顶得移位，这次点击就落空了
        <Button type="button" size="sm" disabled={send.isPending} onMouseDown={(e) => e.preventDefault()} onClick={() => send.mutate(body.value)}>
          {t('card.comment.send')}
        </Button>
      )}
      {active.length === 0 && archived.length === 0 && <p className="text-sm text-muted-foreground">{t('card.comment.empty')}</p>}
      <ul className="space-y-3">
        {active.map((item) => item.kind === 'event'
          ? <EventLine key={`e${item.id}`} event={item.event} engineers={engineers} renderCardReference={renderCardReference} />
          : commentLine(item))}
      </ul>
      {!!archived.length && <div className="rounded-2xl border border-border/70">
        <button type="button" aria-expanded={archiveOpen} aria-controls={`report-archive-${cardId}`} className="flex w-full items-center justify-between gap-2 rounded-2xl px-3.5 py-3 text-start text-ui font-medium outline-none hover:bg-secondary focus-visible:ring-2 focus-visible:ring-ring" onClick={() => setArchiveOpen(open => !open)}>
          {t('card.timeline.reportArchive', { count: archived.length })}
          <ChevronDownIcon aria-hidden className={`size-4 shrink-0 text-muted-foreground motion-safe:transition-transform ${archiveOpen ? 'rotate-180' : ''}`} />
        </button>
        <div id={`report-archive-${cardId}`} hidden={!archiveOpen}>
          {archiveOpen && <ul className="space-y-3 px-2 pb-2">{archived.map(commentLine)}</ul>}
        </div>
      </div>}
    </section>
  )
}
