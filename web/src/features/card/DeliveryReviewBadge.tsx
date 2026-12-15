import { ClipboardCheckIcon } from 'lucide-react'
import { useTranslation } from '@/i18n/react'

export function DeliveryReviewBadge() {
  const { t } = useTranslation()
  return (
    <span className="inline-flex shrink-0 items-center gap-1 whitespace-nowrap rounded-md bg-amber-100 px-1.5 py-0.5 font-sans text-[0.6875rem] font-medium text-amber-900 dark:bg-amber-400/15 dark:text-amber-300">
      <ClipboardCheckIcon className="size-3" aria-hidden />
      {t('delivery.reviewAction')}
    </span>
  )
}
