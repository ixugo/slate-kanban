import { useState } from 'react'
import { FileCheckIcon } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { useTranslation } from '@/i18n/react'
import { Markdown } from '@/lib/markdown'
import type { CardDetail } from '@/lib/api/types'
import { reportArchiveTarget } from './timeline'
import { visibleCommentBody } from './commentDisplay'

const evidencePattern = /(?:test(?:s|ing)?\b|verification|verify|build\b|screenshot|video|benchmark|commit|diff\b|测试|驗證|验证|截图|截圖|视频|影片|构建|建置|提交|テスト|検証|スクリーンショット|動画|ビルド|コミット|https?:\/\/|!\[)/i

/** Curate reported proof without claiming that a comment is a verified result. */
export function cardEvidence(card:CardDetail) {
  return card.comments.filter(c=>reportArchiveTarget(c)===undefined&&evidencePattern.test(visibleCommentBody(c)))
}

export function CardEvidence({card}:{card:CardDetail}) {
  const {t}=useTranslation()
  const [open,setOpen]=useState(false)
  const comments=cardEvidence(card)
  const hasCode=!!card.branch||!!card.url||!!card.merged_commits?.length
  if(!comments.length&&!hasCode)return null
  return <section className="rounded-2xl border p-3 space-y-3">
    <Button variant="ghost" className="w-full justify-start" aria-expanded={open} onClick={()=>setOpen(v=>!v)}><FileCheckIcon/>{t('chat.evidence')} · {comments.length+(hasCode?1:0)}</Button>
    {open&&<>
      <p className="text-xs text-muted-foreground">{t('chat.evidenceHint')}</p>
      {hasCode&&<div className="space-y-1 rounded-2xl bg-muted/50 p-3 text-xs">
        {card.branch&&<p className="break-all font-mono">{card.branch}</p>}
        {card.merged_commits?.length&&<p className="font-mono">{card.merged_commits.join(' · ')}</p>}
        {card.url&&/^https?:\/\//i.test(card.url)&&<a className="break-all underline" href={card.url} target="_blank" rel="noreferrer">{card.url}</a>}
      </div>}
      {comments.map(c=><article key={c.id} className="space-y-1 rounded-2xl border p-3">
        <div className="text-xs text-muted-foreground">{c.author} · {new Date(c.created_at).toLocaleString()}</div>
        <Markdown source={visibleCommentBody(c)}/>
      </article>)}
    </>}
  </section>
}
