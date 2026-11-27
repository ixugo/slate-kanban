// 培养或修改一位工程师的对话框：头像、名称、类型和角色提示词。

import { DicesIcon, Loader2Icon } from 'lucide-react'
import { useState, type FormEvent } from 'react'
import { useTranslation } from '@/i18n/react'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Textarea } from '@/components/ui/textarea'
import { EngineerAvatar } from '@/features/settings/EngineerAvatar'
import { randomAvatarSeed } from '@/features/settings/avatar'
import { ENGINEER_KINDS, KIND_META } from '@/features/settings/engineerKinds'
import { validateDraft, type Draft, type DraftError } from '@/features/settings/validation'
import type { Engineer, EngineerKind } from '@/lib/api/types'
import { ENGINEER_NAME_MAX, ENGINEER_PROMPT_MAX } from '@/lib/limits'

interface Props {
  draft: Draft
  /** 全部工程师，用来检查重名 */
  all: Engineer[]
  busy: boolean
  onClose: () => void
  onSubmit: (draft: Draft) => void
}

/** 培养（draft.id 为 0）或修改一位工程师 */
export function EngineerDialog({ draft, all, busy, onClose, onSubmit }: Props) {
  const { t } = useTranslation()
  const [values, setValues] = useState<Draft>(draft)
  const [error, setError] = useState<DraftError | null>(null)
  const isNew = draft.id === 0

  const submit = (e: FormEvent) => {
    e.preventDefault()
    const found = validateDraft(values, all)
    setError(found)
    if (found) return
    onSubmit({ ...values, name: values.name.trim(), prompt: values.prompt.trim() })
  }

  return (
    <Dialog open onOpenChange={(v) => !v && onClose()}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>{isNew ? t('agents.cultivate.createTitle') : t('agents.cultivate.editTitle')}</DialogTitle>
        </DialogHeader>
        <form onSubmit={submit} className="space-y-3">
          <div className="relative w-fit">
            <EngineerAvatar seed={values.avatar || `e${draft.id}`} size={64} />
            <button
              type="button"
              aria-label={t('settings.engineers.shuffleAvatar')}
              onClick={() => setValues({ ...values, avatar: randomAvatarSeed() })}
              className="absolute -right-2 -bottom-2 grid size-6 place-items-center rounded-full bg-card text-muted-foreground shadow-card ring-1 ring-border transition-colors hover:text-foreground"
            >
              <DicesIcon className="size-3.5" />
            </button>
          </div>
          <div className="space-y-1.5">
            <Label htmlFor="eng-name">{t('settings.engineers.name')}</Label>
            <Input id="eng-name" value={values.name} maxLength={ENGINEER_NAME_MAX} onChange={(e) => setValues({ ...values, name: e.target.value })} />
          </div>
          <div className="space-y-1.5">
            <Label>{t('settings.engineers.kind')}</Label>
            <Select value={values.kind} onValueChange={(v) => setValues({ ...values, kind: v as EngineerKind })}>
              <SelectTrigger aria-label={t('settings.engineers.kind')}>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {ENGINEER_KINDS.map((k) => (
                  <SelectItem key={k} value={k}>
                    {t(KIND_META[k].label)}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </div>
          <div className="space-y-1.5">
            <Label htmlFor="eng-prompt">{t('settings.engineers.prompt')}</Label>
            <Textarea id="eng-prompt" rows={6} value={values.prompt} maxLength={ENGINEER_PROMPT_MAX} onChange={(e) => setValues({ ...values, prompt: e.target.value })} />
          </div>
          {error && (
            <p role="alert" className="text-xs text-destructive">
              {t(`settings.engineers.errors.${error}`)}
            </p>
          )}
          <DialogFooter>
            <Button type="button" variant="outline" onClick={onClose}>
              {t('common.cancel')}
            </Button>
            <Button type="submit" disabled={busy}>
              {busy && <Loader2Icon className="animate-spin" />}
              {isNew ? t('agents.cultivate.action') : t('common.save')}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}
