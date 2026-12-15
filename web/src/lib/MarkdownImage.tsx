import { useState } from 'react'
import { Dialog } from 'radix-ui'
import { XIcon } from 'lucide-react'
import { useTranslation } from '@/i18n/react'

/** Only parsed Slate attachments reach this component. Keep the task dialog underneath. */
export function MarkdownImage({ src, alt }: { src: string; alt: string }) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const label = alt || t('delivery.openPreview')
  return (
    <Dialog.Root open={open} onOpenChange={setOpen}>
      <Dialog.Trigger
        type="button"
        aria-label={label}
        title={t('delivery.openPreview')}
        className="inline-block max-w-full cursor-zoom-in rounded-lg align-bottom focus-visible:ring-2 focus-visible:ring-ring"
        onClick={event => event.stopPropagation()}
      >
        <img src={src} alt={alt} loading="lazy" className="max-h-96 max-w-full rounded-lg object-contain" />
      </Dialog.Trigger>
      <Dialog.Portal>
        <Dialog.Overlay
          data-slot="image-overlay"
          onPointerDown={event => event.stopPropagation()}
          className="fixed inset-0 z-[55] bg-black/80 backdrop-blur-sm"
          onClick={event => {
            event.stopPropagation()
            setOpen(false)
          }}
        />
        <Dialog.Content
          onKeyDown={event => {
            if (event.key === 'Escape' && !event.nativeEvent.isComposing) {
              event.preventDefault()
              event.stopPropagation()
              setOpen(false)
            }
          }}
          data-escape-cancel=""
          aria-describedby={undefined}
          className="fixed left-1/2 top-1/2 z-[55] w-max max-w-[94vw] -translate-x-1/2 -translate-y-1/2 outline-none"
          onClick={event => event.stopPropagation()}
        >
          <Dialog.Title className="sr-only">{label}</Dialog.Title>
          <img src={src} alt={alt} className="max-h-[calc(100dvh-6rem)] max-w-[94vw] rounded-lg object-contain shadow-2xl" />
          <Dialog.Close
            aria-label={t('common.close')}
            className="absolute -top-10 right-0 grid size-8 place-items-center rounded-full bg-white/15 text-white hover:bg-white/25 focus-visible:ring-2 focus-visible:ring-white"
          >
            <XIcon className="size-5" />
          </Dialog.Close>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  )
}
