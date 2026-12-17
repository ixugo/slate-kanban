import { DicesIcon, Loader2Icon } from 'lucide-react'
import { useId, useState } from 'react'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { useTranslation } from '@/i18n/react'
import type { Engineer } from '@/lib/api/types'
import { ENGINEER_NAME_MAX } from '@/lib/limits'

const names = 'Ada Alex Aria Ash Avery Ben Blair Blake Casey Cleo Coco Daisy Eden Ella Finn Felix Flora Hugo Iris Ivy Jade Kai Leo Lina Luna Max Mia Milo Nina Noah Olive Oscar Owen Piper Quinn Remy Riley Ruby Sam Theo Zoe'.split(' ')

export function HireNickname({ team, busy, onSave }: {
  team: Engineer[]
  busy: boolean
  onSave: (nickname: string) => void
}) {
  const { t } = useTranslation()
  const id = useId()
  const [draft, setDraft] = useState('')
  const name = draft.trim()
  const taken = new Set(team.map(e => e.name.toLowerCase()))
  const duplicate = taken.has(name.toLowerCase())
  function randomize() {
    const choices = names.filter(n => !taken.has(n.toLowerCase()) && n.toLowerCase() !== name.toLowerCase())
    setDraft(choices[Math.floor(Math.random() * choices.length)])
  }
  return (
    <div className="space-y-2 pt-2">
      <Label htmlFor={id}>{t('settings.team.nickname')}</Label>
      <div className="flex flex-wrap items-center gap-2">
        <div className="relative min-w-28 flex-1">
          <Input id={id} className="pe-10" autoFocus autoComplete="off" maxLength={ENGINEER_NAME_MAX}
            placeholder={t('settings.team.nicknameHint')} value={draft} disabled={busy}
            aria-invalid={duplicate} onChange={event => setDraft(event.target.value)} />
          <Button type="button" variant="ghost" size="icon-sm" onClick={randomize} disabled={busy}
            className="absolute end-1 top-1/2 -translate-y-1/2 text-muted-foreground hover:text-foreground"
            aria-label={t('settings.team.randomName')} title={t('settings.team.randomName')}>
            <DicesIcon />
          </Button>
        </div>
        <Button type="button" disabled={busy || !name || duplicate} onClick={() => onSave(name)}>
          {busy && <Loader2Icon className="animate-spin" />}{t('common.save')}
        </Button>
      </div>
      {duplicate && <p role="alert" className="text-xs text-destructive">{t('settings.engineers.errors.nameTaken')}</p>}
    </div>
  )
}
