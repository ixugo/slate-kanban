// 设置页「团队」：项目的团队成员列表。工程师在接入 Agent 页培养，这里只能招募已有的工程师或解绑，不能修改。

import { Loader2Icon, PlusIcon, UserMinusIcon } from 'lucide-react'
import { useState } from 'react'
import { Link } from 'react-router-dom'
import { useTranslation } from '@/i18n/react'
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from '@/components/ui/alert-dialog'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { EngineerCard } from '@/features/engineers/EngineerCard'
import { useEngineers, useTeamMutations } from '@/features/engineers/useEngineers'
import type { Engineer } from '@/lib/api/types'
import { ENGINEERS_PER_BOARD_MAX } from '@/lib/limits'
import { EngineerAvatar } from './EngineerAvatar'

interface Props {
  boardId: number
  /** 项目当前的团队成员 */
  team: Engineer[]
}

/** 团队管理区块：招募和解绑 */
export function TeamSection({ boardId, team }: Props) {
  const { t } = useTranslation()
  const { recruit, unbind } = useTeamMutations(boardId)
  const [recruiting, setRecruiting] = useState(false)
  const [unbinding, setUnbinding] = useState<Engineer | null>(null)
  const full = team.length >= ENGINEERS_PER_BOARD_MAX

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <p className="text-ui text-muted-foreground">{t('settings.team.subtitle')}</p>
        <Button size="sm" disabled={full} title={full ? t('settings.team.full') : undefined} onClick={() => setRecruiting(true)}>
          <PlusIcon />
          {t('settings.team.recruit')}
        </Button>
      </div>
      {team.length === 0 ? (
        <div className="flex flex-col items-center gap-3 rounded-2xl bg-card px-4 py-10 text-center shadow-card">
          <EngineerAvatar seed="slate-empty" size={56} />
          <p className="text-ui text-muted-foreground">{t('settings.team.empty')}</p>
        </div>
      ) : (
        <ul className="grid gap-3 sm:grid-cols-2">
          {team.map((e) => (
            <EngineerCard
              key={e.id}
              engineer={e}
              actions={
                <Button type="button" size="icon-sm" variant="ghost" aria-label={t('settings.team.unbind')} title={t('settings.team.unbind')} onClick={() => setUnbinding(e)}>
                  <UserMinusIcon />
                </Button>
              }
            />
          ))}
        </ul>
      )}
      {recruiting && <RecruitDialog team={team} busy={recruit.isPending} onClose={() => setRecruiting(false)} onPick={(id) => recruit.mutate(id, { onSuccess: () => setRecruiting(false) })} />}
      <AlertDialog open={unbinding !== null} onOpenChange={(v) => !v && setUnbinding(null)}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t('settings.team.unbindTitle', { name: unbinding?.name ?? '' })}</AlertDialogTitle>
            <AlertDialogDescription>{t('settings.team.unbindBody')}</AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>{t('common.cancel')}</AlertDialogCancel>
            <AlertDialogAction
              onClick={(ev) => {
                ev.preventDefault()
                if (unbinding) unbind.mutate(unbinding.id, { onSuccess: () => setUnbinding(null) })
              }}
            >
              {unbind.isPending && <Loader2Icon className="animate-spin" />}
              {t('settings.team.unbind')}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  )
}

/** 招募对话框：列出还没在团队里的工程师，点一位就招募 */
function RecruitDialog({ team, busy, onClose, onPick }: { team: Engineer[]; busy: boolean; onClose: () => void; onPick: (id: number) => void }) {
  const { t } = useTranslation()
  const { data } = useEngineers()
  const inTeam = new Set(team.map((e) => e.id))
  const candidates = (data ?? []).filter((e) => !inTeam.has(e.id))

  return (
    <Dialog open onOpenChange={(v) => !v && onClose()}>
      <DialogContent className="sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>{t('settings.team.recruitTitle')}</DialogTitle>
          <DialogDescription>{t('settings.team.recruitHint')}</DialogDescription>
        </DialogHeader>
        {candidates.length === 0 ? (
          <p className="py-4 text-ui text-muted-foreground">
            {t('settings.team.recruitEmpty')} <Link className="underline" to="/agents">{t('agents.title')}</Link>
          </p>
        ) : (
          <ul className="grid max-h-96 gap-2 overflow-y-auto">
            {candidates.map((e) => (
              <EngineerCard
                key={e.id}
                engineer={e}
                actions={
                  <Button type="button" size="sm" disabled={busy} onClick={() => onPick(e.id)}>
                    {t('settings.team.recruit')}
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
