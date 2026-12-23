import { HireNickname } from '@/features/engineers/HireNickname'
// 设置页「团队」：项目的团队成员列表。工程师在接入 Agent 页培养，这里只能招募已有的工程师或解绑，不能修改。

import { Loader2Icon, PlusIcon, UserMinusIcon } from 'lucide-react'
import { useEffect, useState } from 'react'
import { Link } from 'react-router-dom'
import { useTranslation } from '@/i18n/react'
import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { ProjectDispatchToggle } from '@/features/agents/DesktopDispatch'
import { useDesktopDispatch } from '@/lib/useDesktopDispatch'
import { useDispatchSettings, type DispatchProfile, type DispatchHost } from '@/features/agents/useDispatchSettings'
import { EngineerCard } from '@/features/engineers/EngineerCard'
import { useEngineers, useTeamMutations } from '@/features/engineers/useEngineers'
import { ENGINEER_KINDS, KIND_META } from './engineerKinds'
import type { Engineer, EngineerKind } from '@/lib/api/types'
import { EngineerAvatar } from './EngineerAvatar'

interface Props {
  boardId: number
  /** 项目当前的团队成员 */
  team: Engineer[]
}

/** 团队管理区块：招募和解绑 */
export function TeamSection({ boardId, team }: Props) {
  const { t } = useTranslation()
  const bridge = useDesktopDispatch()
  const settings = useDispatchSettings(bridge)
  const profiles = settings.state?.config.profiles
  const { recruit, unbind } = useTeamMutations(boardId)
  const [recruiting, setRecruiting] = useState(false)
  const [unbinding, setUnbinding] = useState<Engineer | null>(null)

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <p className="text-ui text-muted-foreground">{t('settings.team.subtitle')}</p>
        <div className="flex items-center gap-4">
          <ProjectDispatchToggle settings={settings} id={boardId} />
          <Button size="sm" onClick={() => setRecruiting(true)}>
            <PlusIcon />
            {t('settings.team.recruit')}
          </Button>
        </div>
      </div>
      {team.length === 0 ? (
        <div className="flex flex-col items-center gap-3 rounded-2xl bg-card px-4 py-10 text-center shadow-card">
          <EngineerAvatar seed="slate-empty" size={56} />
          <p className="text-ui text-muted-foreground">{t('settings.team.empty')}</p>
        </div>
      ) : (
        ENGINEER_KINDS.map(kind => {
          const members = team.filter(member => member.kind === kind)
          return members.length ? <section key={kind}>
          <h3 className="mb-2 text-sm font-medium">{t(KIND_META[kind].label)} · {members.length}</h3>
          <ul className="grid gap-2">
          {members.map((e) => (
            <EngineerCard
              key={e.id}
              engineer={e}
              details={e.role_name && <span className="text-xs text-muted-foreground">{e.role_name}</span>}
              profile={profiles?.[e.role_id || e.id]}
              actions={
                <Popover open={unbinding?.id === e.id} onOpenChange={open => setUnbinding(open ? e : null)}>
                  <PopoverTrigger asChild>
                    <Button type="button" size="icon-sm" variant="ghost" disabled={unbind.isPending} aria-label={t('settings.team.unbind')} title={t('settings.team.unbind')}>
                      <UserMinusIcon />
                    </Button>
                  </PopoverTrigger>
                  <PopoverContent align="end" sideOffset={6} role="alertdialog" aria-labelledby={`unbind-${e.id}`}>
                    <p id={`unbind-${e.id}`} className="font-medium break-words">{t('settings.team.unbindTitle', { name: e.name })}</p>
                    <p className="text-xs text-muted-foreground">{t('settings.team.unbindBody')}</p>
                    <div className="flex justify-end gap-2">
                      <Button type="button" size="sm" variant="ghost" onClick={() => setUnbinding(null)}>{t('common.cancel')}</Button>
                      <Button type="button" size="sm" variant="destructive" disabled={unbind.isPending}
                        onClick={() => unbind.mutate(e.id, { onSuccess: () => setUnbinding(null) })}>
                        {unbind.isPending && <Loader2Icon className="animate-spin" />}
                        {t('settings.team.unbind')}
                      </Button>
                    </div>
                  </PopoverContent>
                </Popover>
              }
            />
          ))}
        </ul></section> : null
        })
      )}
      {recruiting && <RecruitDialog hosts={settings.state?.hosts} profiles={profiles} team={team} busy={recruit.isPending} onClose={() => setRecruiting(false)} onPick={(engineerId, nickname, onSuccess) => recruit.mutate({ engineerId, nickname }, { onSuccess })} />}
    </div>
  )
}

/** 招募对话框：同一岗位可重复招募，每次保存新增一名成员 */
function RecruitDialog({ hosts, profiles, team, busy, onClose, onPick }: { hosts?: DispatchHost[]; profiles?: Record<string, DispatchProfile>; team: Engineer[]; busy: boolean; onClose: () => void; onPick: (id: number, nickname: string, onSuccess: () => void) => void }) {
  const { t } = useTranslation()
  const { data, isPending } = useEngineers()
  const [kind, setKind] = useState<EngineerKind | 'all'>('all')
  const [selected, setSelected] = useState<number>()
  const available = data ?? []
  const [host, setHost] = useState('')
  const profileOf = (e: Engineer) => profiles?.[e.role_id || e.id]
  const tools = [...new Set(available.map(e => profileOf(e)?.host).filter((id): id is string => !!id))]
  const activeHost = tools.includes(host) ? host : ''
  const candidates = available.filter(e => (kind === 'all' || e.kind === kind) && (!activeHost || profileOf(e)?.host === activeHost))
  const counts = new Map<number, number>()
  for (const member of team) {
    const role = member.role_id || member.id
    counts.set(role, (counts.get(role) ?? 0) + 1)
  }

  return (
    <Dialog open onOpenChange={(v) => !v && onClose()}>
      <DialogContent className="max-h-[90dvh] overflow-y-auto sm:max-w-xl" aria-describedby={undefined}>
        <DialogHeader>
          <DialogTitle>{t('settings.team.recruitTitle')}</DialogTitle>
        </DialogHeader>
        <div className="flex flex-wrap items-center gap-1" role="group" aria-label={t('settings.engineers.kind')}>
          {(['all', ...ENGINEER_KINDS] as const).map(value => (
            <Button key={value} size="sm" variant={kind === value ? 'secondary' : 'ghost'}
              className="rounded-full" aria-pressed={kind === value} disabled={busy} onClick={() => { setKind(value); setSelected(undefined) }}>
              {value === 'all' ? t('settings.team.allKinds') : t(KIND_META[value].label)}
            </Button>
          ))}
        </div>
        {tools.length > 0 && (
          <div className="flex flex-wrap items-center gap-1" role="group" aria-label={t('chat.tool')}>
            {['', ...tools].map(id => (
              <Button key={id} size="sm" variant={activeHost === id ? 'secondary' : 'ghost'}
                className="rounded-full" aria-pressed={activeHost === id} disabled={busy}
                onClick={() => { setHost(id); setSelected(undefined) }}>
                {id ? hosts?.find(tool => tool.id === id)?.name ?? id : t('chat.allTools')}
              </Button>
            ))}
          </div>
        )}
        {isPending ? <Loader2Icon className="mx-auto animate-spin" />
        : !candidates.length && available.length ? (
          <p className="py-4 text-ui text-muted-foreground">{t('settings.team.noKindMatch')}</p>
        ) : candidates.length === 0 ? (
          <p className="py-4 text-ui text-muted-foreground">
            {t('settings.team.recruitEmpty')} <Link className="underline" to="/agents">{t('agents.title')}</Link>
          </p>
        ) : (
          <ul className="grid max-h-96 gap-2 overflow-y-auto">
            {candidates.map((e) => (
              <EngineerCard
                key={e.id}
                engineer={e}
                profile={profileOf(e)}
                details={selected === e.id && <HireNickname team={team} busy={busy}
                  onSave={nickname => onPick(e.id, nickname, () => setSelected(undefined))} />}
                actions={
                  <Button type="button" size="sm" variant={selected === e.id ? 'ghost' : 'default'} disabled={busy}
                    onClick={() => setSelected(selected === e.id ? undefined : e.id)}>
                    {selected === e.id ? t('common.cancel') : t('settings.team.recruit')}
                    <HireCount count={counts.get(e.role_id || e.id) ?? 0} />
                  </Button>
                }
              />
            ))}
          </ul>
        )}
      </DialogContent>
    </Dialog>
  )
}

function HireCount({ count }: { count: number }) {
  const [previous, setPrevious] = useState(count)
  useEffect(() => {
    const timer = setTimeout(() => setPrevious(count), 300)
    return () => clearTimeout(timer)
  }, [count])
  return <span aria-hidden className="h-5 overflow-hidden tabular-nums leading-5">
    <span key={count} className={count > previous ? 'block hire-count' : 'block'}>
      {count > previous && <span className="block">{previous}</span>}{count}
    </span>
  </span>
}
