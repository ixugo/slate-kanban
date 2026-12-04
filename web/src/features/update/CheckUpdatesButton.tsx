import { useMutation } from '@tanstack/react-query'
import { lazy, Suspense, useRef, useState } from 'react'
import { DownloadIcon, Loader2Icon } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { useDesktopChat } from '@/lib/useDesktopChat'
import { useTranslation } from '@/i18n/react'
import { getUpdateInfo } from '@/lib/api/endpoints'
import type { UpdateInfo } from '@/lib/api/types'
const UpdateDialog = lazy(() => import('./UpdateDialog'))

/** Desktop sidebar shortcut, with an explicit result even when there is no update. */
export function CheckUpdatesButton() {
  const desktop = useDesktopChat()
  const { t } = useTranslation()
  const trigger = useRef<HTMLButtonElement>(null)
  const [info, setInfo] = useState<UpdateInfo | null>(null)
  const check = useMutation({
    mutationFn: () => getUpdateInfo(undefined, true),
    onSuccess: data => { if (data.has_update) setInfo(data) },
  })
  if (!desktop) return null
  return <>
    <Button ref={trigger} type="button" variant="ghost" className="h-9 w-full justify-start gap-2.5 rounded-lg px-3"
      disabled={check.isPending} onClick={() => check.mutate()}>
      {check.isPending ? <Loader2Icon className="animate-spin" /> : <DownloadIcon />}
      {t(check.isPending ? 'update.checking' : 'update.check')}
    </Button>
    {check.isError && <p role="status" className="px-3 py-1 text-xs text-muted-foreground">{t('update.checkUnavailable')}</p>}
    {check.isSuccess && !check.data.has_update && <p role="status" className="px-3 py-1 text-xs text-muted-foreground">
      {t(check.data.check_state === 'unreachable' || !check.data.latest ? 'update.checkUnavailable' : 'update.current')}
    </p>}
    {info && <Suspense fallback={null}><UpdateDialog info={info} onClose={() => setInfo(null)}
      onCloseAutoFocus={event => { event.preventDefault(); trigger.current?.focus() }} /></Suspense>}
  </>
}
