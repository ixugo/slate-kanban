import { expect, it, vi } from 'vitest'
import { getToastsSnapshot } from '@/lib/toast-store'
import { deferRemoval } from './deferRemoval'

it('同时删除和归档，撤销其中一项，另一项两秒后独立提交', async () => {
  vi.useFakeTimers()
  try {
    const remove = vi.fn(async () => {})
    const archive = vi.fn(async () => {})
    deferRemoval(11, 'delete', 'undo', remove)
    deferRemoval(12, 'archive', 'undo', archive)
    await vi.advanceTimersByTimeAsync(1999)
    expect(archive).not.toHaveBeenCalled()
    getToastsSnapshot().find(t => t.title === 'delete')!.action!.run()
    await vi.advanceTimersByTimeAsync(1)
    expect(remove).not.toHaveBeenCalled()
    expect(archive).toHaveBeenCalledTimes(1)
    expect(getToastsSnapshot()).toHaveLength(0)
  } finally {
    vi.useRealTimers()
  }
})
