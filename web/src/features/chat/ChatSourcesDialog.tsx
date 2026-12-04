import { useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { useTranslation } from '@/i18n/react'
import { chatSourceSettings, saveChatSources, type ChatExportSources, type ChatSourceSettings } from './chatApi'

export function ChatSourcesDialog({ bridge, onClose, onSaved }: { bridge: string; onClose: () => void; onSaved: () => void }) {
  const { t } = useTranslation()
  const settings = useQuery({
    queryKey: ['chat-sources', bridge],
    queryFn: ({ signal }) => chatSourceSettings(bridge, signal),
    refetchOnWindowFocus: false,
  })
  return <Dialog open onOpenChange={open => { if (!open) onClose() }}>
    <DialogContent className="sm:max-w-xl">
      <DialogHeader>
        <DialogTitle>{t('chat.sourceSettings')}</DialogTitle>
        <DialogDescription>{t('chat.sourceSettingsHint')}</DialogDescription>
      </DialogHeader>
      {settings.isPending && <p className="text-muted-foreground text-ui">{t('common.loading')}</p>}
      {settings.isError && <div className="space-y-2"><p role="alert" className="text-destructive text-ui">{t('chat.failed')}</p><Button variant="outline" onClick={() => void settings.refetch()}>{t('common.retry')}</Button></div>}
      {settings.data && <SourceForm bridge={bridge} settings={settings.data} onClose={onClose} onSaved={onSaved} />}
    </DialogContent>
  </Dialog>
}

function SourceForm({bridge, settings, onClose, onSaved}: {bridge:string;settings:ChatSourceSettings;onClose:()=>void;onSaved:()=>void}) {
  const {t}=useTranslation()
  const [sources,setSources]=useState(settings.selected)
  const [busy,setBusy]=useState(false)
  const [problem,setProblem]=useState('')
  async function save() {
    if(busy)return
    setBusy(true);setProblem('')
    try {
      await saveChatSources(bridge,sources)
      onSaved()
      onClose()
    } catch(e) {setProblem(e instanceof Error?e.message:t('chat.failed'))}
    finally {setBusy(false)}
  }
  return <form className="space-y-4" onSubmit={e=>{e.preventDefault();void save()}}>
    {([{key:'chatgpt',host:'chatgpt',label:'ChatGPT'},{key:'claude_web',host:'claude-web',label:'Claude (web)'}] as const).map(source=>
      <section key={source.key} className="space-y-2 rounded-xl border p-3">
        <div className="font-medium">{source.label}</div>
        <label className="grid gap-1 text-ui">
          {source.label} · {t('chat.sourcePath')}
          <Input value={sources[source.key]} disabled={busy} placeholder={t('chat.sourcePlaceholder')} onChange={e=>setSources(old=>({...old,[source.key]:e.target.value}) as ChatExportSources)}/>
        </label>
        {settings.automatic[source.host]?.length>0 && <div className="text-xs text-muted-foreground">
          {t('chat.sourceDefaults')}
          <ul className="mt-1 space-y-1">{settings.automatic[source.host].map((path,i)=><li key={i} className="break-all font-mono">{path}</li>)}</ul>
        </div>}
      </section>
    )}
    {problem&&<p role="alert" className="text-xs text-destructive">{problem}</p>}
    <DialogFooter><Button variant="outline" type="button" disabled={busy} onClick={onClose}>{t('common.cancel')}</Button><Button type="submit" disabled={busy}>{t('common.save')}</Button></DialogFooter>
  </form>
}
