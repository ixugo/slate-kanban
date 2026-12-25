// 任务弹窗正文（对齐 Trello 的两栏卡片）：
// 宽屏左栏是标题、一排属性按钮（含依赖、分支、链接）、描述、时间信息，右栏是浅灰底的「评论和活动」，两栏各自滚动；
// 窄屏单栏，DOM 顺序就是显示顺序：标题 → 属性 → 描述 → 时间信息 → 评论和活动。

import { useState } from 'react'
import { Link } from 'react-router-dom'
import { chatSource } from '@/features/chat/chatDrafts'
import { useDispatchSettings } from '@/features/agents/useDispatchSettings'
import { useDesktopDispatch } from '@/lib/useDesktopDispatch'
import { useDesktopChat } from '@/lib/useDesktopChat'
import { useTranslation } from '@/i18n/react'
import type { CardDetail, Engineer, UpdateCardInput } from '@/lib/api/types'
import { useBoardSnapshot } from '@/features/board/useBoard'
import { agentDisplayName } from '@/features/activity/describeEvent'
import { Markdown, type CardReferenceRenderer } from '@/lib/markdown'
import { formatDateTime } from '@/lib/format'
import { Label } from '@/components/ui/label'
import { Button } from '@/components/ui/button'
import { CARD_TITLE_MAX } from '@/lib/limits'
import { DecisionPanel } from './DecisionPanel'
import { CardMeta } from './CardMeta'
import { ArchivedCardMeta } from './ArchivedCardMeta'
import { CardTimeMeta } from './CardTimeMeta'
import { CardUsage } from '@/features/usage/CardUsage'
import { DescriptionEditor } from './DescriptionEditor'
import { CardTimeline } from './CardTimeline'
import { CardEvidence } from './CardEvidence'
import { TaskSessionLinks } from './TaskSessionLinks'
import { ScopePanel } from './ScopePanel'
import { CardDelivery } from './CardDelivery'
import { useCardActivity } from './useCardActivity'
import { isDeliveryReview } from './deliveryModel'

import { observeTitle, fitTitleHeight } from './titleHeight'

/** 快照还没读到时用的空名册，引用固定避免重复渲染 */
const NO_ENGINEERS: Engineer[] = []

interface CardDialogBodyProps {
  card: CardDetail
  depOptions: CardDetail['dependencies']
  lang: string
  boardId: number
  onPatch: (input: UpdateCardInput) => void
  onSaveDependencies: (ids: number[], version: number) => Promise<number>
  onDesc: (description: string) => void
  renderCardReference: CardReferenceRenderer
  patchBusy: boolean
  onReviewed?: () => void
  onRelease: () => void
  releaseBusy: boolean
}

/** 被 agent 领取时的横幅：谁在做、租约到什么时候，人可以释放 */
function ClaimBanner({ card, engineers, lang, onRelease, busy }: { card: CardDetail; engineers: Engineer[]; lang: string; onRelease: () => void; busy: boolean }) {
  const { t } = useTranslation()
  const bridge = useDesktopDispatch()
  const dispatch = useDispatchSettings(card.claim_active ? bridge : undefined).state
  if (card.peer_lane) return <div className="flex flex-col gap-2 rounded-2xl bg-agent/10 px-4 py-3 text-ui sm:flex-row sm:items-center sm:justify-between">
    <span>{t(card.peer_lane.cancelled ? 'board.peerLaneStopping' : card.peer_lane.blocked ? 'board.peerLaneBlocked' : card.peer_lane.phase === 'review' ? 'board.peerLaneReview' : 'board.peerLaneDev')} · {card.peer_lane.blocked || t('board.peerLaneHint')}</span>
    <Button type="button" size="sm" variant="secondary" disabled={busy || card.peer_lane.cancelled} onClick={onRelease}>{t('card.claim.release')}</Button>
  </div>
  if (!card.claim_active || !card.claimed_by) return null
  const engineer = engineers.find((e) => e.id === card.claim_engineer_id)
  const active = dispatch?.members?.find(m => m.board_id === card.board_id && m.card_id === card.id && m.state === 'working')
  const host = active?.role_id ? dispatch?.config.profiles?.[active.role_id]?.host : undefined
  const name = [...new Set([host || agentDisplayName(card.claimed_by, engineers), engineer?.name])].filter(Boolean).join(' ')
  // 保留每种语言自己的日期位置，只为时间插入单独的字体节点。
  const [beforeTime, afterTime] = t('card.claim.banner', { name }).split(/\{\{\s*time\s*\}\}/)
  return (
    <div className="flex flex-col gap-2.5 rounded-2xl bg-agent/10 px-4 py-3 text-ui sm:flex-row sm:items-center sm:justify-between">
      <span>
        {beforeTime}
        <span className="font-mono">{formatDateTime(card.claim_expires_at, lang)}</span>
        {afterTime}
      </span>
      <Button type="button" size="sm" variant="secondary" disabled={busy} onClick={onRelease}>
        {t('card.claim.release')}
      </Button>
    </div>
  )
}

/** 两栏布局主体 */
export function CardDialogBody({ card, depOptions, lang, boardId, onPatch, onSaveDependencies, onDesc, renderCardReference, patchBusy, onReviewed, onRelease, releaseBusy }: CardDialogBodyProps) {
  const { t } = useTranslation()
  const readOnly = Boolean(card.archived_at)
  const source = chatSource(card.description)
  const scheduleRun = card.description.match(/<!-- slate-schedule-(?:run|repair):(\d+) -->/)?.[1]
  const chatBridge = useDesktopChat()
  const version = card.version
  const snapshot = useBoardSnapshot(boardId).data
  const engineers = snapshot?.engineers ?? NO_ENGINEERS
  const columns = snapshot?.columns ?? []
  const delivery = card.done || card.pending_acceptance || !!(card.human_only || card.human_gate) && isDeliveryReview(columns.find(c=>c.id===card.column_id),columns)
  const [focusComment,setFocusComment]=useState<{ id: number }>()
  const activity=useCardActivity(boardId,card.id,delivery)
  const events=activity.data?.events??[]
  const originalDescription = readOnly ? <><h3 className="mb-2 text-body font-semibold tracking-tight">{t('card.field.description')}</h3><Markdown source={card.description} renderCardReference={renderCardReference}/></> :
    <DescriptionEditor key={card.version} value={card.description} onSave={onDesc} renderCardReference={renderCardReference} busy={patchBusy} boardId={boardId}/>
  const patch = (p: Record<string, unknown>) => onPatch(p as UpdateCardInput)

  return (
    <div className="flex min-h-0 flex-1 flex-col overflow-y-auto @[48rem]:flex-row @[48rem]:overflow-hidden motion-safe:animate-in motion-safe:fade-in-0 motion-safe:slide-in-from-bottom-1 motion-safe:duration-150 motion-safe:ease-out">
      <div className="min-w-0 space-y-5 px-5 py-5 sm:px-6 @[48rem]:flex-1 @[48rem]:overflow-y-auto">
        <ClaimBanner card={card} engineers={engineers} lang={lang} onRelease={onRelease} busy={releaseBusy} />
        {readOnly ? (
          <h2 className="text-2xl leading-8 font-semibold break-words">{card.title}</h2>
        ) : (
          <div>
            <Label htmlFor="card-title" className="sr-only">
              {t('card.field.title')}
            </Label>
            <textarea
              id="card-title"
              ref={observeTitle}
              rows={1}
              defaultValue={card.title}
              maxLength={CARD_TITLE_MAX}
              className="-mx-2.5 block w-[calc(100%+1.25rem)] resize-none overflow-hidden rounded-2xl border border-transparent bg-transparent px-2.5 py-1.5 text-[1.5rem] leading-8 font-semibold tracking-tight outline-none transition-[background-color,border-color,box-shadow] duration-200 hover:bg-secondary/60 focus-visible:border-ring focus-visible:bg-field focus-visible:ring-[3px] focus-visible:ring-ring/25"
              aria-label={t('card.field.title')}
              onInput={(e) => fitTitleHeight(e.currentTarget)}
              onKeyDown={(e) => {
                // 标题是单行文字：回车提交（失焦时保存），不插入换行
                if (e.key === 'Enter' && !e.nativeEvent.isComposing) {
                  e.preventDefault()
                  e.currentTarget.blur()
                }
              }}
              onBlur={(e) => {
                const title = e.target.value.trim().slice(0, CARD_TITLE_MAX)
                if (title !== card.title) onPatch({ title, version })
              }}
            />
          </div>
        )}
        {readOnly
          ? <ArchivedCardMeta card={card} engineers={engineers} lang={lang} renderCardReference={renderCardReference} />
          : <CardMeta card={card} depOptions={depOptions} engineers={engineers} onPatch={patch} onSaveDependencies={onSaveDependencies} renderCardReference={renderCardReference} />}
        <DecisionPanel key={card.id} card={card} engineers={engineers} />
        <ScopePanel card={card} cards={snapshot?.cards ?? []} renderCardReference={renderCardReference} />
        {delivery ? <>
          <CardDelivery onReviewed={onReviewed} card={card} columns={columns} events={events} renderCardReference={renderCardReference} onRaw={id => setFocusComment({ id })}/>
          <details className="rounded-2xl border p-3"><summary className="cursor-pointer text-ui font-medium">{t('delivery.fullDescription')}</summary><div className="mt-3">{originalDescription}</div></details>
        </> : <section>{originalDescription}</section>}
        {source && chatBridge && <Button asChild variant="outline" size="sm"><Link to={`/chat?session=${source.id}&host=${source.host}&board=${boardId}`}>{t('chat.source')}</Link></Button>}
        {scheduleRun && <Button asChild variant="outline" size="sm"><Link to={`/schedules?run=${scheduleRun}`}>{t('schedules.viewRun',{id:scheduleRun})}</Link></Button>}
        <TaskSessionLinks key="task-sessions" card={card}/>
        {!delivery&&<CardEvidence key="task-evidence" card={card}/>}
        <CardUsage key={card.id} boardId={boardId} cardId={card.id} />
        <CardTimeMeta card={card} lang={lang} />
      </div>
      <aside className="min-w-0 border-t border-border/60 bg-secondary/50 px-5 py-5 @[48rem]:w-[21rem] @[64rem]:w-[24rem] @[48rem]:shrink-0 @[48rem]:overflow-y-auto @[48rem]:border-t-0 @[48rem]:border-l">
        <CardTimeline cardId={card.id} boardId={boardId} comments={card.comments} engineers={engineers} renderCardReference={renderCardReference} readOnly={readOnly} focusComment={focusComment}/>
      </aside>
    </div>
  )
}
