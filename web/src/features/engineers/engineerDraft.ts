// 工程师表单的初始值。

import { randomAvatarSeed } from '@/features/settings/avatar'
import type { Draft } from '@/features/settings/validation'

/** 新培养一位工程师时表单的初始值 */
export function newEngineerDraft(): Draft {
  return { id: 0, name: '', kind: 'dev', prompt: '', avatar: randomAvatarSeed() }
}
