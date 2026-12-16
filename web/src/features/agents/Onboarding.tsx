import { useQuery } from '@tanstack/react-query'
import { getSnapshot } from '@/lib/api/endpoints'
import { queryKeys } from '@/lib/queryKeys'
import { useTeamMutations } from '@/features/engineers/useEngineers'
import { useState } from 'react'
import { MessageSquarePlusIcon, SparklesIcon } from 'lucide-react'
import { useNavigate } from 'react-router-dom'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogTitle } from '@/components/ui/dialog'
import { CreateBoardForm } from '@/features/boards/CreateBoardDialog'
import { EngineerDispatchFields } from '@/features/engineers/EngineerDispatchFields'
import { useTranslation } from '@/i18n/react'
import { dispatchErrorText, useDispatchLabels } from './dispatchLabels'
import { EMPTY_PROFILE, validDispatchProfile, type DispatchSettings, type SetupAction } from './useDispatchSettings'

export default function Onboarding({ settings, progress }: {
  settings: DispatchSettings
  progress: { step: number; ids: number[]; board?: number }
}) {
  const { t } = useTranslation()
  const labels = useDispatchLabels()
  const navigate = useNavigate()
  const [profile, setProfile] = useState(EMPTY_PROFILE)
  const [problem, setProblem] = useState('')
  const [created, setCreated] = useState<number>()
  const { step, board } = progress
  const { state, bridge } = settings
  const team = useQuery({
    queryKey: queryKeys.board(board ?? 0),
    queryFn: ({signal}) => getSnapshot(board!, signal),
    enabled: step === 4 && !!board,
  })
  const { recruit } = useTeamMutations(board ?? 0)
  const pending = settings.pending || recruit.isPending
  if (!state || !bridge) return null
  const starter = state.config.profiles[progress.ids[0]]
  const host = state.hosts.find(h => h.id === profile.host)
  const available = state.engineers.some(e => state.status[e.id]?.available)
  async function advance(action: Omit<SetupAction, 'step'> = {}, destination?: string) {
    setProblem('')
    try {
      await settings.advance({ step, ...action })
      if (destination) navigate(destination, step === 5 ? { state: { newSession: true, starter } } : undefined)
    } catch (error) {
      setProblem(dispatchErrorText(error, labels))
    }
  }
  const titles = [t('setup.soul'), t('setup.enable'), t('boards.create.title'), t('setup.recruit'), t('setup.chat')]
  const hints = [t('setup.team'), t('setup.auto'), t('setup.project'), t('setup.grow'), t('setup.task')]
  const enter = (id: number) => {
    setCreated(id)
    void advance({ board: id }, '/b/' + id)
  }
  return (
    <Dialog open>
      <DialogContent showCloseButton={false} className="max-h-[92dvh] overflow-auto sm:max-w-md"
        onInteractOutside={event => event.preventDefault()} onEscapeKeyDown={event => event.preventDefault()}>
        <div className="flex items-center gap-3 text-sm font-medium text-muted-foreground">
          <SparklesIcon className="size-4" /> Slate
          <div className="ml-auto flex gap-1" aria-hidden>{[1,2,3,4,5].map(i =>
            <div key={i} className={'h-1 w-6 rounded-full ' + (i <= step ? 'bg-primary' : 'bg-muted')} />)}</div>
          {step} / 5
        </div>
        <div className="space-y-2">
          <DialogTitle>{titles[step-1]}</DialogTitle>
          <DialogDescription>{hints[step-1]}</DialogDescription>
        </div>
        {step === 1 && <>
          <div className="flex flex-wrap gap-1.5">{state.engineers.filter(e => state.config.setup?.ids.includes(e.id)).map(e =>
            <span key={e.id} className="rounded-full bg-muted px-2 py-1 text-xs">{e.name} · {e.kind === 'review' ? t('settings.engineers.kindReview') : t('settings.engineers.kindDev')}</span>)}</div>
          <EngineerDispatchFields setup bridge={bridge} hosts={state.hosts} profile={profile} onChange={setProfile} />
          {host && !host.available && <p className="text-xs text-muted-foreground">{t('setup.offline')}</p>}
        </>}
        {step === 2 && !available && <p className="text-xs text-muted-foreground">{labels.errorHost}</p>}
        {step === 3 && !created && <fieldset disabled={pending}><CreateBoardForm onDone={() => void advance()} onCreated={enter} /></fieldset>}
        {step === 4 && <div className="space-y-3">
          {team.isError && <Button variant="outline" onClick={() => void team.refetch()}>{t('common.retry')}</Button>}
          {team.data && <>
            <p className="text-sm">{team.data.engineers.map(e => e.name + ' · ' + (e.kind === 'review' ? t('settings.engineers.kindReview') : t('settings.engineers.kindDev'))).join('、')}</p>
            {team.data.engineers.filter(e => e.kind === 'dev').length < 2 &&
              state.engineers.filter(e => e.kind === 'dev' && progress.ids.includes(e.id) && !team.data.engineers.some(m => m.id === e.id)).map(e =>
                <Button key={e.id} className="w-full" variant="outline" disabled={pending}
                  onClick={() => recruit.mutate(e.id, {onSuccess: () => void advance()})}>
                  + {e.name} · {t('settings.engineers.kindDev')}
                </Button>)}
          </>}
        </div>}
        {problem && <p role="alert" className="text-sm text-destructive">{problem}</p>}
        <div className="flex justify-end gap-2">
          {step > 1 && (step !== 3 || created) && <Button variant="ghost" disabled={pending} onClick={() => void advance()}>{t('setup.skip')}</Button>}
          {step === 1 && <Button disabled={pending || !profile.model || !validDispatchProfile(profile, host)}
            onClick={() => void advance({ profile })}>{t('setup.apply')}</Button>}
          {step === 2 && <Button disabled={pending || !available} onClick={() => void advance({ enable: true })}>{t('setup.enable')}</Button>}
          {step === 3 && created && <Button disabled={pending} onClick={() => enter(created)}>{t('common.retry')}</Button>}
          {step === 5 && <Button disabled={pending} onClick={() => void advance({}, '/chat?board=' + board + '&task=1')}>
            <MessageSquarePlusIcon />{t('setup.chat')}
          </Button>}
        </div>
      </DialogContent>
    </Dialog>
  )
}
