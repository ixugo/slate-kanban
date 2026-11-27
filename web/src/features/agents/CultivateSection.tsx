// 接入 Agent 页的「培养工程师」：工程师独立于项目，在这里培养、修改和雪藏，没有删除。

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

/** 培养工程师区块 */
export function CultivateSection() {
  const { t } = useTranslation()
  const { data, error, isPending } = useEngineers()
  const { cultivate, update } = useEngineerMutations()
  const [editing, setEditing] = useState<Draft | null>(null)
  const engineers = data ?? []

  const submit = (d: Draft) => {
    const done = { onSuccess: () => setEditing(null) }
    if (d.id === 0) cultivate.mutate({ name: d.name, kind: d.kind, prompt: d.prompt, avatar: d.avatar }, done)
    else update.mutate({ id: d.id, input: { name: d.name, kind: d.kind, prompt: d.prompt, avatar: d.avatar } }, done)
  }

  return (
    <section className="space-y-4 rounded-2xl bg-card p-5 shadow-card">
      <header className="flex flex-wrap items-center justify-between gap-2">
        <h2 className="text-body font-semibold tracking-tight">{t('agents.cultivate.title')}</h2>
        <Button type="button" size="sm" onClick={() => setEditing(newEngineerDraft())}>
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
              actions={
                <>
                  <Button type="button" size="icon-sm" variant="ghost" aria-label={t('common.edit')} onClick={() => setEditing({ id: e.id, name: e.name, kind: e.kind, prompt: e.prompt, avatar: e.avatar })}>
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
          busy={cultivate.isPending || update.isPending}
          onClose={() => setEditing(null)}
          onSubmit={submit}
        />
      )}
    </section>
  )
}
