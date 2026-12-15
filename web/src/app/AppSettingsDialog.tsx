import { createContext, useContext, memo, useEffectEvent, useLayoutEffect, useRef, type RefObject, type ReactNode } from 'react'
import { createPortal } from 'react-dom'
import { Button } from '@/components/ui/button'
import { XIcon, BookOpenIcon, InfoIcon, LayoutTemplateIcon, SlidersHorizontalIcon } from 'lucide-react'
import { Dialog, DialogContent, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { LogoutButton } from '@/features/auth/LogoutButton'
import { LANGUAGES } from '@/i18n/languages'
import { useTranslation } from '@/i18n/react'
import { useLanguage } from '@/i18n/useLanguage'
import { useTheme, type ThemeChoice } from '@/lib/theme-context'
import { AboutSettings } from './AboutSettings'
import { DesktopConnectionSettings } from './DesktopConnectionSettings'
import { TemplatesSettings } from './TemplatesSettings'
import { SkillsSettings } from './SkillsSettings'

interface Props {
  open?: boolean
  tab: string
  native?: boolean
  returnFocus?: RefObject<HTMLButtonElement | null>
  onTabChange: (tab: string) => void
  onClose: () => void
  onCloseAutoFocus: (event: Event) => void
}

const THEME_CHOICES = ['light', 'dark', 'system'] as const satisfies readonly ThemeChoice[]

const controlClass = 'native-select h-9 w-full max-w-56 border border-input bg-field ps-2.5 text-ui outline-none focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/25'

const dimensions = 'flex h-[min(34rem,88dvh)] w-[min(36rem,96vw)] max-w-none flex-col gap-0 overflow-hidden p-0 sm:max-w-none'
const heading = 'shrink-0 border-b border-border px-4 py-4 pr-14 sm:px-6'

export default function AppSettingsDialog({ open = true, tab, native, returnFocus, onTabChange, onClose, onCloseAutoFocus }: Props) {
  const { t } = useTranslation()
  const controls = <OpenContext.Provider value={open}>
    <SettingsTabs tab={tab} onTabChange={onTabChange} />
  </OpenContext.Provider>
  if (native) return <DesktopPanel returnFocus={returnFocus} open={open} onClose={onClose}>{controls}</DesktopPanel>
  return (
    <Dialog open onOpenChange={next => !next && onClose()}>
      <DialogContent aria-describedby={undefined} className={dimensions} onCloseAutoFocus={onCloseAutoFocus}>
        <DialogHeader className={heading}>
          <DialogTitle>{t('nav.settings')}</DialogTitle>
        </DialogHeader>
        {controls}
      </DialogContent>
    </Dialog>
  )
}

// A single persistent sheet for the native settings shortcut. Keep secondary
// Radix dialogs and notifications in the normal body portal stack.
function DesktopPanel({ open, onClose, children, returnFocus }: Pick<Props, 'returnFocus'> & { open: boolean; onClose: () => void; children: ReactNode }) {
  const { t } = useTranslation()
  const panel = useRef<HTMLDivElement>(null)
  const close = useEffectEvent(onClose)
  useLayoutEffect(() => {
    const node = panel.current
    if (!open || !node) return
    const main = document.getElementById('main')
    const trigger = returnFocus?.current
    const shell = main?.closest<HTMLElement>('[data-slate-workspace]')
    if (shell) shell.inert = true
    const first = () => node.querySelector<HTMLElement>('[role=tab][aria-selected=true]')
    const last = () => node.querySelector<HTMLElement>('[data-settings-close]')
    // Give the browser a layout pass before focusing. Never steal a click
    // or focus from a nested dialog while waiting for that frame.
    const frame = requestAnimationFrame(() => {
      if (document.activeElement === document.body || shell?.contains(document.activeElement)) {
        first()?.focus({ preventScroll: true })
      }
    })
    function keyboard(event: KeyboardEvent) {
      if (event.defaultPrevented || event.isComposing) return
      const outside = event.target === document.body
      if (outside && document.querySelector('[role=dialog][data-state=open]:not([data-slate-native-settings]), [role=alertdialog][data-state=open]')) return
      if (!outside && !node?.contains(event.target as Node)) return
      event.stopPropagation()
      if (event.key === 'Escape') {
        event.preventDefault()
        close()
      } else if (event.key === 'Tab' && (outside || event.target === (event.shiftKey ? first() : last()))) {
        event.preventDefault()
        const next = event.shiftKey ? last() : first()
        next?.focus()
      }
    }
    document.addEventListener('keydown', keyboard)
    return () => {
      cancelAnimationFrame(frame)
      document.removeEventListener('keydown', keyboard)
      if (shell) shell.inert = false
      // React restores focus at the end of its commit. Wait for that step,
      // and don't override focus taken by a different modal.
      queueMicrotask(() => {
        if (main?.isConnected && (node.contains(document.activeElement) || document.activeElement === document.body)) {
          const target = trigger && !trigger.closest('[inert]') ? trigger : main
          target.focus({ preventScroll: true })
        }
      })
    }
  }, [open, returnFocus])

  return createPortal(
    <div inert={!open} aria-hidden={!open} className={`fixed inset-0 z-50 isolate will-change-opacity ${open ? '' : 'pointer-events-none opacity-0'}`}>
      <div data-slot="dialog-overlay" data-state={open ? 'open' : 'closed'}
        className="fixed inset-0 z-50 bg-black/30" onClick={onClose} />
      <div ref={panel} role="dialog" aria-modal="true" aria-label={t('nav.settings')}
        data-slate-native-settings="" data-state={open ? 'open' : 'closed'} data-slot="dialog-content"
        className={dimensions + ' fixed top-1/2 left-1/2 z-50 -translate-x-1/2 -translate-y-1/2 rounded-3xl material-panel text-ui/relaxed text-popover-foreground'}>
        <DialogHeader className={heading}>
          <h2 className="font-heading text-[1.0625rem] leading-6 font-semibold tracking-tight">{t('nav.settings')}</h2>
        </DialogHeader>
        {children}
        <Button data-settings-close="" variant="secondary" className="absolute top-4 right-4" size="icon-sm"
          aria-label={t('common.close')} onClick={onClose}><XIcon className="size-3.5" /></Button>
      </div>
    </div>, document.body)
}

// Keep the form mounted. Re-check live permissions on every open without
// re-rendering the tab list, language options and theme controls.
const OpenContext = createContext(false)
function LiveSettings() {
  return useContext(OpenContext) ? <><DesktopConnectionSettings /><LogoutButton /></> : null
}

const SettingsTabs = memo(function SettingsTabs({ tab, onTabChange }: Pick<Props, 'tab' | 'onTabChange'>) {
  const { t } = useTranslation()
  const { lang, setLang } = useLanguage()
  const { theme, setTheme } = useTheme()
  return (
    <Tabs
      value={tab}
      onValueChange={onTabChange}
      orientation="vertical"
      className="flex min-h-0 flex-1 gap-0 overflow-hidden"
    >
      <div className="w-24 shrink-0 border-r border-border bg-secondary/40 p-2 sm:w-40 sm:p-3">
        <TabsList aria-label={t('nav.settings')} className="w-full gap-1 bg-transparent p-0">
          <TabsTrigger value="general" className="min-h-9 justify-start rounded-lg px-2 sm:px-3">
            <SlidersHorizontalIcon aria-hidden className="hidden sm:block" />
            {t('preferences.general')}
          </TabsTrigger>
          <TabsTrigger value="templates" className="min-h-9 justify-start rounded-lg px-2 sm:px-3">
            <LayoutTemplateIcon aria-hidden className="hidden sm:block" />
            {t('preferences.templates')}
          </TabsTrigger>
          <TabsTrigger value="skills" className="min-h-9 justify-start rounded-lg px-2 sm:px-3">
            <BookOpenIcon aria-hidden className="hidden sm:block" />
            {t('preferences.skills')}
          </TabsTrigger>
          <TabsTrigger value="about" className="min-h-9 justify-start rounded-lg px-2 sm:px-3">
            <InfoIcon aria-hidden className="hidden sm:block" />
            {t('nav.about')}
          </TabsTrigger>
        </TabsList>
      </div>
      <TabsContent value="general" className="min-h-0 min-w-0 flex-1 space-y-5 overflow-y-auto p-4 sm:p-6">
        <label className="grid gap-1.5 font-medium">
          {t('language.label')}
          <select
            className={controlClass}
            value={lang}
            onChange={(event) => {
              const next = LANGUAGES.find((language) => language.code === event.target.value)
              if (next) setLang(next.code)
            }}
          >
            {LANGUAGES.map((language) => (
              <option key={language.code} value={language.code} lang={language.code}>
                {language.label}
              </option>
            ))}
          </select>
        </label>
        <label className="grid gap-1.5 font-medium">
          {t('theme.label')}
          <select
            className={controlClass}
            value={theme}
            onChange={(event) => {
              const next = THEME_CHOICES.find((choice) => choice === event.target.value)
              if (next) setTheme(next)
            }}
          >
            {THEME_CHOICES.map((choice) => (
              <option key={choice} value={choice}>{t(`theme.${choice}`)}</option>
            ))}
          </select>
        </label>
        <LiveSettings />
      </TabsContent>
      <TabsContent value="templates" className="min-h-0 min-w-0 flex-1 overflow-y-auto p-4 sm:p-6">
        <TemplatesSettings />
      </TabsContent>
      <TabsContent value="skills" className="min-h-0 min-w-0 flex-1 overflow-y-auto p-4 sm:p-6">
        <SkillsSettings />
      </TabsContent>
      <TabsContent value="about" className="min-h-0 min-w-0 flex-1 overflow-y-auto p-4 sm:p-6">
        <AboutSettings />
      </TabsContent>
    </Tabs>
  )
})
