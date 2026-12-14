// 任务描述：平时是渲染好的 Markdown（单击正文进入编辑，任务框可直接勾选）；
// 编辑时是实时渲染编辑器：没有保存按钮，焦点离开或 Ctrl/Cmd+Enter 就保存，Esc 放弃修改。

import { useRef, useState, type MouseEvent } from 'react'
import { useTranslation } from '@/i18n/react'
import { Button } from '@/components/ui/button'
import { LazyEditor, type LiveEditorDraft } from '@/features/editor/LazyEditor'
import { toggleTaskAt } from '@/lib/md/blocks'
import { Markdown, type CardReferenceRenderer } from '@/lib/markdown'
import { CARD_DESC_MAX } from '@/lib/limits'

interface DescriptionEditorProps {
  value: string
  onSave: (next: string) => void
  renderCardReference?: CardReferenceRenderer
  busy?: boolean
  /** 粘贴的图片上传到这个看板 */
  boardId: number
}

/** 描述的查看与编辑 */
export function DescriptionEditor({ value, onSave, renderCardReference, busy, boardId }: DescriptionEditorProps) {
  const { t } = useTranslation()
  const [editing, setEditing] = useState(false)
  const [draft, setDraft] = useState<LiveEditorDraft>({ value })

  const settled = useRef(false)

  const startEdit = () => {
    settled.current = false
    setDraft({ value })
    setEditing(true)
  }

  const cancel = () => {
    settled.current = true
    setDraft({ value })
    setEditing(false)
  }

  const save = (next: string) => {
    if (settled.current) return
    settled.current = true
    if (next !== value) onSave(next)
    setEditing(false)
  }

  /** 链接、任务引用和任务框继续接收自己的交互 */
  const onViewClick = (e: MouseEvent<HTMLDivElement>) => {
    if (!(e.target instanceof Element) || e.target.closest('a, input, button') || window.getSelection()?.type === 'Range') return
    e.preventDefault()
    startEdit()
  }

  return (
    <div className="space-y-2">
      <div className="flex items-center justify-between gap-2">
        <h3 className="text-body font-semibold tracking-tight">{t('card.field.description')}</h3>
        {!editing && (
          <Button type="button" size="sm" variant="secondary" onClick={startEdit} title={t('card.descEditHint')}>
            {t('card.descEdit')}
          </Button>
        )}
      </div>
      {editing ? (
        <div data-escape-cancel>
          <LazyEditor
            {...draft}
            onChange={setDraft}
            max={CARD_DESC_MAX}
            placeholder={t('card.descPlaceholder')}
            label={t('card.field.description')}
            onSubmit={save}
            onCommitOnBlur={save}
            onCancel={cancel}
            autoFocus
            boardId={boardId}
          />
        </div>
      ) : value ? (
        <div className="-mx-2.5 cursor-text rounded-2xl px-2.5 py-1.5 transition-colors hover:bg-secondary/50" onClick={onViewClick}>
          <Markdown
            source={value}
            onToggleTask={busy ? undefined : (line) => onSave(toggleTaskAt(value, line))}
            renderCardReference={renderCardReference}
          />
        </div>
      ) : (
        <div
          className="min-h-16 cursor-text rounded-2xl bg-secondary/50 px-3 py-2.5 text-ui text-muted-foreground transition-colors hover:bg-secondary"
          onClick={onViewClick}
        >
          {t('card.descPlaceholder')}
        </div>
      )}
    </div>
  )
}
