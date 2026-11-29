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
import { useDispatchLabels } from '@/features/agents/dispatchLabels'
import { EMPTY_PROFILE, useDispatchModels, validDispatchProfile, type DispatchHost, type DispatchProfile } from '@/features/agents/useDispatchSettings'
import { EngineerDispatchFields } from './EngineerDispatchFields'

interface Props {
  draft: Draft
  /** 全部工程师，用来检查重名 */
  all: Engineer[]
  busy: boolean
  desktop?: { bridge: string; hosts: DispatchHost[]; profile: DispatchProfile }
  submitError?: string
  onClose: () => void
  onSubmit: (draft: Draft, profile?: DispatchProfile) => void
}

/** 培养（draft.id 为 0）或修改一位工程师 */
export function EngineerDialog({ draft, all, busy, desktop, submitError, onClose, onSubmit }: Props) {
  const { t } = useTranslation()
  const label = useDispatchLabels()
  const [values, setValues] = useState<Draft>(draft)
  const [error, setError] = useState<DraftError | null>(null)
  // 桌面设置可能晚到，只有用户实际修改后才用本地草稿覆盖已保存的配置。
  const [profileDraft, setProfileDraft] = useState<DispatchProfile | null>(null)
  const [profileError, setProfileError] = useState(false)
  const profile = profileDraft ?? desktop?.profile ?? EMPTY_PROFILE
  const dialogHost = desktop?.hosts.find((item) => item.id === profile.host)
  const { data: catalogModels } = useDispatchModels(desktop?.bridge ?? '', dialogHost)
  const catalogModel = catalogModels?.find((item) => item.id === profile.model)
  const isNew = draft.id === 0

  const submit = (e: FormEvent) => {
    e.preventDefault()
    // 创建成功后若本机设置写入失败，重试使用已经创建的工程师 ID。
    const next = { ...values, id: draft.id, name: values.name.trim(), prompt: values.prompt.trim() }
    const found = validateDraft(next, all)
    setError(found)
    if (found) return
    const selected = { ...profile, model: profile.model.trim() }
    const invalid = desktop !== undefined && !validDispatchProfile(selected, dialogHost, catalogModel)
    setProfileError(invalid)
    if (!invalid) onSubmit(next, desktop ? selected : undefined)
  }

  return (
    <Dialog open onOpenChange={(v) => !v && !busy && onClose()}>
      <DialogContent className="max-h-[calc(100dvh-2rem)] overflow-y-auto sm:max-w-lg">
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
          {desktop && <EngineerDispatchFields bridge={desktop.bridge} hosts={desktop.hosts} profile={profile} onChange={(next) => { setProfileError(false); setProfileDraft(next) }} />}
          {error && (
            <p role="alert" className="text-xs text-destructive">
              {t(`settings.engineers.errors.${error}`)}
            </p>
          )}
          {(profileError || submitError) && <p role="alert" className="text-xs text-destructive">{profileError ? label.errorProfile : submitError}</p>}
          <DialogFooter>
            <Button type="button" variant="outline" onClick={onClose} disabled={busy}>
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
