// 一位工程师的卡片：头像、名称、类型、雪藏标记和角色提示词，右侧的操作由调用方传入。

import type { ReactNode } from 'react'
import { useTranslation } from '@/i18n/react'
import { Badge } from '@/components/ui/badge'
import { EngineerAvatar } from '@/features/settings/EngineerAvatar'
import { KIND_META } from '@/features/settings/engineerKinds'
import type { Engineer } from '@/lib/api/types'

/** 工程师卡片；雪藏的工程师整体变淡并带「已雪藏」标记 */
export function EngineerCard({ engineer, actions, details }: { engineer: Engineer; actions?: ReactNode; details?: ReactNode }) {
  const { t } = useTranslation()
  return (
    <li className={`flex items-start gap-3 rounded-2xl bg-card p-4 shadow-card ${engineer.shelved ? 'opacity-60' : ''}`}>
      <EngineerAvatar seed={engineer.avatar || `e${engineer.id}`} size={44} />
      <div className="min-w-0 flex-1 space-y-1.5">
        <p className="flex flex-wrap items-center gap-2 font-medium">
          <span className="truncate">{engineer.name}</span>
          <Badge className={KIND_META[engineer.kind].color}>{t(KIND_META[engineer.kind].label)}</Badge>
          {engineer.shelved && <Badge variant="outline">{t('settings.engineers.shelved')}</Badge>}
        </p>
        {details}
        <p className="line-clamp-3 text-xs leading-relaxed text-muted-foreground">{engineer.prompt}</p>
      </div>
      {actions && <div className="flex shrink-0 gap-0.5">{actions}</div>}
    </li>
  )
}
