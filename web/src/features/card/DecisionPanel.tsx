import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { agentDisplayName } from '@/features/activity/describeEvent'
import { Button } from '@/components/ui/button'
import { useTranslation } from '@/i18n/react'
import { addComment } from '@/lib/api/endpoints'
import type { CardDetail, DecisionAction, Engineer } from '@/lib/api/types'
import { queryKeys } from '@/lib/queryKeys'
import { useErrorToast } from '@/lib/useErrorToast'

import { actionOf, decisionIndex } from './decisionIndex'

// 在原卡追加带依据的决定、落实或撤销记录，不修改原评论。
export function DecisionPanel({ card, engineers }: { card: CardDetail; engineers: readonly Engineer[] }) {
  const { t } = useTranslation()
  const cache = useQueryClient()
  const toast = useErrorToast()
  const { sources, records } = decisionIndex(card.comments ?? [])
  const [ref, setRef] = useState(0)
  const [text, setText] = useState('')
  const [active, setActive] = useState(0)
  const send = useMutation({
    mutationFn: (decision: DecisionAction) => addComment(card.id, text.trim(), decision),
    onError: toast,
    // 刷新服务端保存的真实编号和作者，避免本地推断确认人。
    onSuccess: async () => {
      await cache.invalidateQueries({ queryKey: queryKeys.card(card.id) })
      setText('')
      setActive(0)
    },
  })
  if (!sources.length || (card.done || card.archived_at) && !records.length) return null
  const editable = !card.archived_at && !card.done
  const busy = send.isPending || !text.trim()
  return <details className="rounded-xl border p-3 text-ui" open={records.length > 0}>
    <summary className="cursor-pointer font-medium">{t('decision.title')} · {records.length}</summary>
    {records.map(({ source, decision, result }) => <div key={decision.id} className="mt-3 space-y-1 border-t pt-2 [overflow-wrap:anywhere]">
      <div className="font-medium">D-{decision.id} · {decision.author_kind === 'agent' ? t('decision.agent') : t('decision.human')} · {agentDisplayName(decision.author, engineers)}</div>
      <p className="text-muted-foreground line-clamp-2">#{source.id} · {source.body}</p>
      <p>{decision.body}</p>
      {result ? <p className="text-muted-foreground">{actionOf(result)?.action === 'complete' ? t('decision.done') : t('decision.revoked')} · {agentDisplayName(result.author, engineers)} · {result.body}</p> :
        editable && <Button size="xs" variant="outline" disabled={send.isPending} onClick={() => {setActive(decision.id); setText('')}}>{t('decision.handle')}</Button>}
    </div>)}
    {editable && <div className="mt-3 space-y-2">
      {active ? <strong>D-{active}</strong> :
        <select className="block w-full rounded-md border bg-background p-2" value={ref} aria-label={t('decision.source')} onChange={e => setRef(Number(e.target.value))}>
          <option value={0}>{t('decision.source')}</option>
          {sources.map(c => <option key={c.id} value={c.id}>#{c.id} · {new Date(c.created_at).toLocaleString()}</option>)}
        </select>}
      {!active && !!ref && <p className="text-muted-foreground line-clamp-3">{sources.find(c => c.id === ref)?.body}</p>}
      <input className="block w-full rounded-md border px-2 py-1.5" maxLength={500} value={text} onChange={e => setText(e.target.value)}
        aria-label={t(active ? 'decision.proof' : 'decision.todo')} placeholder={t(active ? 'decision.proof' : 'decision.todo')} />
      <div className="flex flex-wrap gap-2">
        {active ? <>
          <Button size="xs" disabled={busy} onClick={() => send.mutate({ action:'complete',ref:active })}>{t('decision.complete')}</Button>
          <Button size="xs" variant="outline" disabled={busy} onClick={() => send.mutate({action:'revoke',ref:active})}>{t('decision.revoke')}</Button>
          <Button size="xs" variant="ghost" disabled={send.isPending} onClick={() => {setActive(0);setText('')}}>{t('common.cancel')}</Button>
        </> : <Button size="xs" disabled={busy || !ref} onClick={() => send.mutate({action:'confirm',ref})}>{t('decision.confirm')}</Button>}
      </div>
    </div>}
  </details>
}
