// 接入 Agent 页的「培养工程师」：工程师独立于项目，在这里培养、修改和雪藏，没有删除。

import { CardTerminal } from '@/features/card/CardTerminal'
import { ArchiveIcon, ArchiveRestoreIcon, PencilIcon, PlusIcon } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from '@/i18n/react'
import { Button } from '@/components/ui/button'
import { Skeleton } from '@/components/ui/skeleton'
import { EngineerCard } from '@/features/engineers/EngineerCard'
import { EngineerDialog } from '@/features/engineers/EngineerDialog'
import { newEngineerDraft } from '@/features/engineers/engineerDraft'
import { useEngineerMutations, useEngineers } from '@/features/engineers/useEngineers'
import { EngineerAvatar } from '@/features/settings/EngineerAvatar'
import type { Draft } from '@/features/settings/validation'
import { describeError } from '@/lib/errors'
import { dispatchErrorText, dispatchProfileText, useDispatchLabels } from './dispatchLabels'
import { DispatchAvailability } from './DesktopDispatch'
import { EMPTY_PROFILE, type DispatchProfile, type DispatchSettings } from './useDispatchSettings'

/** 培养工程师区块 */
export function CultivateSection({ dispatch }: { dispatch?: DispatchSettings }) {
  const { t } = useTranslation()
  const label = useDispatchLabels()
  const { data, error, isPending } = useEngineers()
  const { cultivate, update } = useEngineerMutations()
  const [editing, setEditing] = useState<Draft | null>(null)
  const [saving, setSaving] = useState(false)
  const [profileError, setProfileError] = useState('')
  const engineers = data ?? []
  const state = dispatch?.state
  function activity(id: number) {
    const status = state?.status[id]
    if (!state?.config.enabled || !status?.available) return null
    const members = state.members?.filter(member => member.role_id === id)
    return (members?.length ? members : [status]).map(member => {
      const runtime = ({ working: label.working, unstable: label.unstable, blocked: label.blocked } as Record<string, string>)[member.state] ?? label.idle
      return <div className="flex items-center gap-2" key={member.card_id ?? member.nickname ?? id}>{[member.nickname, runtime, member.card_key, member.retry_at && new Date(member.retry_at).toLocaleTimeString()].filter(Boolean).join(' · ')}
        {member.state === 'working' && !!member.card_id && !!member.board_id && <CardTerminal card={{id:member.card_id,board_id:member.board_id,key:member.card_key ?? String(member.card_id)}} />}
      </div>
    })
  }

  // 工程师资料先保存到服务端，再按返回的 ID 写入本机配置；后一步失败时保留对话框与已创建 ID。
  const submit = async (d: Draft, profile?: DispatchProfile) => {
    setSaving(true)
    setProfileError('')
    const input = { name: d.name, kind: d.kind, prompt: d.prompt, avatar: d.avatar }
    try {
      const engineer = d.id === 0
        ? await cultivate.mutateAsync(input)
        : await update.mutateAsync({ id: d.id, input })
      if (profile && dispatch) {
        setEditing({ ...d, id: engineer.id })
        try {
          await dispatch.saveProfile(engineer.id, profile)
        } catch (error) {
          setProfileError(dispatchErrorText(error, label))
          return
        }
      }
      setEditing(null)
    } catch {
      // 工程师接口失败由 useEngineerMutations 显示错误提示。
    } finally {
      setSaving(false)
    }
  }

  /** 打开新的培养或编辑表单时清理上一次保存错误。 */
  const edit = (draft: Draft) => {
    setProfileError('')
    setEditing(draft)
  }

  return (
    <section className="space-y-4 rounded-2xl bg-card p-5 shadow-card">
      <header className="flex flex-wrap items-center justify-between gap-2">
        <h2 className="text-body font-semibold tracking-tight">{t('agents.cultivate.title')}</h2>
        <Button type="button" size="sm" onClick={() => edit(newEngineerDraft())}>
          <PlusIcon />
          {t('agents.cultivate.action')}
        </Button>
      </header>
      <p className="text-ui text-muted-foreground">{t('agents.cultivate.subtitle')}</p>
      {isPending && <Skeleton className="h-20 w-full" />}
      {error && (
        <p role="alert" className="text-ui text-destructive">
          {describeError(error, t).message}
        </p>
      )}
      {!isPending && !error && engineers.length === 0 && (
        <div className="flex flex-col items-center gap-3 px-4 py-8 text-center">
          <EngineerAvatar seed="slate-empty" size={56} />
          <p className="text-ui text-muted-foreground">{t('agents.cultivate.empty')}</p>
        </div>
      )}
      {engineers.length > 0 && (
        <ul className="grid gap-3 sm:grid-cols-2">
          {engineers.map((e) => (
            <EngineerCard
              key={e.id}
              engineer={e}
              details={state && (
                <div className="space-y-1 text-xs text-muted-foreground">
                  {activity(e.id)}
                  <DispatchAvailability available={Boolean(state.status[e.id]?.available)} />
                  <p className="wrap-anywhere">{dispatchProfileText(state.config.profiles?.[e.id], state.hosts, label)}</p>
                </div>
              )}
              actions={
                <>
                  <Button type="button" size="icon-sm" variant="ghost" aria-label={t('common.edit')} onClick={() => edit({ id: e.id, name: e.name, kind: e.kind, prompt: e.prompt, avatar: e.avatar })}>
                    <PencilIcon />
                  </Button>
                  <Button
                    type="button"
                    size="icon-sm"
                    variant="ghost"
                    disabled={update.isPending}
                    aria-label={e.shelved ? t('agents.cultivate.unshelve') : t('agents.cultivate.shelve')}
                    title={e.shelved ? t('agents.cultivate.unshelve') : t('agents.cultivate.shelve')}
                    onClick={() => update.mutate({ id: e.id, input: { shelved: !e.shelved } })}
                  >
                    {e.shelved ? <ArchiveRestoreIcon /> : <ArchiveIcon />}
                  </Button>
                </>
              }
            />
          ))}
        </ul>
      )}
      {editing && (
        <EngineerDialog
          draft={editing}
          all={engineers}
          busy={saving || cultivate.isPending || update.isPending || Boolean(dispatch?.pending)}
          desktop={state && dispatch?.bridge ? { bridge: dispatch.bridge, hosts: state.hosts, profile: state.config.profiles?.[editing.id] ?? EMPTY_PROFILE } : undefined}
          submitError={profileError}
          onClose={() => setEditing(null)}
          onSubmit={(draft, profile) => void submit(draft, profile)}
        />
      )}
    </section>
  )
}
