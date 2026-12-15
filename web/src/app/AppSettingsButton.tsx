// 原生桌面端预加载设置，浏览器按需加载。

import { useDesktopApp } from './desktopApp'
import { MenuIcon } from '@/app/MenuIcon'
import { memo, lazy, Suspense, useEffect, useRef, useState } from 'react'
import { Button } from '@/components/ui/button'
import { useTranslation } from '@/i18n/react'

const AppSettingsDialog = lazy(() => import('./AppSettingsDialog'))

export const AppSettingsButton = memo(function AppSettingsButton({ sidebar = false, native = false, onOpenChange }: {
  sidebar?: boolean
  native?: boolean
  onOpenChange?: (open: boolean) => void
}) {
  const { t } = useTranslation()
  // Wails owns the window but keeps its navigation and settings in React.
  const desktop = useDesktopApp() || native
  // Use the resolved component for the first native click too. Rendering a
  // newly suspended dialog behind a null fallback can delay its first paint.
  const [dialog, setDialog] = useState<typeof import('./AppSettingsDialog')>()
  useEffect(() => {
    if (!desktop) return
    const id = window.setTimeout(() => {
      void import('./AppSettingsDialog').then(setDialog).catch(() => {})
    }, 30)
    return () => window.clearTimeout(id)
  }, [desktop])
  const SettingsDialog = dialog?.default ?? AppSettingsDialog
  const trigger = useRef<HTMLButtonElement>(null)
  const [stacked, setStacked] = useState(false)
  const [tab, setTab] = useState<string | null>(null)

  useEffect(() => {
    const html = document.documentElement
    const attribute = 'data-slate-settings-tab'
    const openRequestedTab = () => {
      const requestedTab = html.getAttribute(attribute)
      if (requestedTab !== 'general' && requestedTab !== 'about') return
      html.removeAttribute(attribute)
      // A system menu command can also arrive over a card editor. Let
      // Radix coordinate the focus scopes when stacking over another modal.
      if (desktop && !document.querySelector('[data-slate-native-settings][data-state=open]')) {
        setStacked(!!document.querySelector('[role=dialog][data-state=open], [role=alertdialog][data-state=open]'))
      }
      setTab(requestedTab)
    }
    const observer = new MutationObserver(openRequestedTab)
    observer.observe(html, { attributeFilter: [attribute] })
    openRequestedTab()
    return () => observer.disconnect()
  }, [desktop])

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
        title={sidebar ? undefined : t('nav.settings')}
        onClick={() => { setStacked(false); setTab('general') }}
      >
        <MenuIcon name="settings" />
        {sidebar && <span>{t('nav.settings')}</span>}
      </Button>}
      {(open || (desktop && dialog && !stacked)) && (
        <Suspense fallback={null}>
          <SettingsDialog
            open={open}
            tab={tab ?? 'general'}
            native={desktop && !stacked}
            returnFocus={trigger}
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
})
