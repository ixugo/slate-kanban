import { useState } from 'react'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { useDispatchSettings, type VerificationPolicy } from '@/features/agents/useDispatchSettings'
import { useTranslation } from '@/i18n/react'
import type { Board } from '@/lib/api/types'

/** 两个阶段独立配置，只允许通过本机设置授权。 */
export function VerificationSettings({ bridge, board }: { bridge: string; board: Board }) {
  const { t } = useTranslation()
  const dispatch = useDispatchSettings(bridge)
  const saved = dispatch.state?.config.verification?.[board.id]
  const [draft, setDraft] = useState<VerificationPolicy>()
  const [status, setStatus] = useState<'saved' | 'error'>()
  const current: VerificationPolicy = draft ?? saved ?? { project: board.project_path, script: '', mode: 'auto', timeout: 300 }
  // 暂存本次编辑，避免后台刷新覆盖输入。
  function edit(patch: Partial<VerificationPolicy>) {
    setDraft({ ...current, ...patch })
    setStatus(undefined)
  }
  return (
    <form className="mt-4 max-w-xl space-y-3 rounded-2xl bg-card p-5 shadow-card" onSubmit={async event => {
      event.preventDefault()
      try {
        await dispatch.saveVerification(board.id, { ...current, before_script: current.before_script?.trim() ?? '', script: current.script.trim(), project: board.project_path })
        setDraft(undefined)
        setStatus('saved')
      } catch { setStatus('error') }
    }}>
      <h3 className="font-medium">{t('verification.title')}</h3>
      <p className="text-sm text-muted-foreground">{t('verification.hint')}</p>
      {saved && saved.project !== board.project_path && <p role="alert">{t('verification.changed')}</p>}
      <fieldset disabled={!dispatch.state || dispatch.pending} className="grid gap-3 text-ui sm:grid-cols-2">
        <label className="grid gap-1.5 sm:col-span-2">{t('verification.before')}
          <Input value={current.before_script ?? ''} placeholder="scripts/check.sh" maxLength={512} onChange={e => edit({ before_script: e.target.value })}/>
        </label>
        <label className="grid gap-1.5 sm:col-span-2">{t('verification.path')}
          <Input value={current.script} placeholder="scripts/verify.sh" maxLength={512} onChange={e => edit({ script: e.target.value })}/>
        </label>
        <label className="grid gap-1.5">{t('verification.mode')}
          <select className="native-select h-9 border bg-field ps-2" value={current.mode} onChange={e => edit({ mode: e.target.value === 'always' ? 'always' : 'auto' })}>
            <option value="auto">{t('verification.auto')}</option>
            <option value="always">{t('verification.always')}</option>
          </select>
        </label>
        <label className="grid gap-1.5">{t('verification.timeout')}
          <Input type="number" required min={1} max={3600} value={current.timeout || ''} onChange={e => edit({ timeout: Number(e.target.value) })}/>
        </label>
        <Button type="submit" className="justify-self-start">{t('common.save')}</Button>
      </fieldset>
      {dispatch.error || status === 'error' ? <p role="alert" className="text-sm text-destructive">{t('verification.error')}</p>
        : status === 'saved' && <p role="status" className="text-sm">{t('verification.saved')}</p>}
    </form>
  )
}
