import { useQuery } from '@tanstack/react-query'
import { lazy, Suspense, useRef, useState } from 'react'
import { MenuIcon } from '@/app/MenuIcon'
import { Button } from '@/components/ui/button'
import { useDesktopChat } from '@/lib/useDesktopChat'
import { useTranslation } from '@/i18n/react'
import { getUpdateInfo } from '@/lib/api/endpoints'
import { queryKeys } from '@/lib/queryKeys'
const UpdateDialog = lazy(() => import('./UpdateDialog'))

/** Share the automatic update check with UpdatePrompt; only show the shortcut for a new version. */
export function CheckUpdatesButton() {
  const desktop = useDesktopChat()
  const { t } = useTranslation()
  const trigger = useRef<HTMLButtonElement>(null)
  const [open, setOpen] = useState(false)
  const { data } = useQuery({
    queryKey: queryKeys.update,
    queryFn: ({ signal }) => getUpdateInfo(signal),
    enabled: !!desktop,
    staleTime: Infinity,
    retry: false,
  })
  if (!desktop || !data?.has_update) return null
  return <>
    <Button ref={trigger} type="button" variant="ghost" className="h-9 w-full justify-start gap-2.5 rounded-lg px-3"
      onClick={() => setOpen(true)}>
      <MenuIcon name="update" />
      {t('update.check')}
    </Button>
    {open && <Suspense fallback={null}><UpdateDialog info={data} onClose={() => setOpen(false)}
      onCloseAutoFocus={event => { event.preventDefault(); trigger.current?.focus() }} /></Suspense>}
  </>
}
