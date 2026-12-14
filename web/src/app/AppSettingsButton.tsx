// 设置只在打开后加载，保持看板首屏轻量。

import { MenuIcon } from '@/app/MenuIcon'
import { lazy, Suspense, useEffect, useRef, useState } from 'react'
import { Button } from '@/components/ui/button'
import { useTranslation } from '@/i18n/react'

const AppSettingsDialog = lazy(() => import('./AppSettingsDialog'))

export function AppSettingsButton({ sidebar = false, native = false, onOpenChange }: {
  sidebar?: boolean
  native?: boolean
  onOpenChange?: (open: boolean) => void
}) {
  const { t } = useTranslation()
  const trigger = useRef<HTMLButtonElement>(null)
  const [tab, setTab] = useState<string | null>(null)

  useEffect(() => {
    const html = document.documentElement
    const attribute = 'data-slate-settings-tab'
    const openRequestedTab = () => {
      const requestedTab = html.getAttribute(attribute)
      if (requestedTab !== 'general' && requestedTab !== 'about') return
      html.removeAttribute(attribute)
      setTab(requestedTab)
    }
    const observer = new MutationObserver(openRequestedTab)
    observer.observe(html, { attributeFilter: [attribute] })
    openRequestedTab()
    return () => observer.disconnect()
  }, [])

  const open = tab !== null
  useEffect(() => { onOpenChange?.(open) }, [open, onOpenChange])

  return (
    <>
      {!native && <Button
        ref={trigger}
        type="button"
        variant="ghost"
        size={sidebar ? "default" : "icon"}
        className={sidebar ? "h-9 w-full justify-start gap-2.5 rounded-lg px-3" : undefined}
        aria-label={t('nav.settings')}
        aria-haspopup="dialog"
        aria-expanded={tab !== null}
        title={t('nav.settings')}
        onClick={() => setTab('general')}
      >
        <MenuIcon name="settings" />
        {sidebar && <span>{t('nav.settings')}</span>}
      </Button>}
      {tab !== null && (
        <Suspense fallback={null}>
          <AppSettingsDialog
            tab={tab}
            native={native}
            onTabChange={setTab}
            onClose={() => setTab(null)}
            onCloseAutoFocus={(event) => {
              event.preventDefault()
              if (native) document.getElementById('main')?.focus()
              else trigger.current?.focus()
            }}
          />
        </Suspense>
      )}
    </>
  )
}
