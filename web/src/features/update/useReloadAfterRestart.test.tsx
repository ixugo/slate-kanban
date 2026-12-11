import { act, renderHook } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { getUpdateInfo } from '@/lib/api/endpoints'
import { useReloadAfterRestart } from './useReloadAfterRestart'

vi.mock('@/lib/api/endpoints', () => ({ getUpdateInfo: vi.fn() }))
afterEach(() => {
  vi.useRealTimers()
  vi.clearAllMocks()
})

it('bounds a hung restart probe by wall-clock time and aborts without sending overlapping requests', async () => {
  vi.useFakeTimers()
  let signal: AbortSignal | undefined
  vi.mocked(getUpdateInfo).mockImplementation(s => {
    signal = s
    return new Promise(() => {})
  })
  const {result,unmount} = renderHook(()=>useReloadAfterRestart(true,'v2.0.0'))
  await act(async()=>{await vi.advanceTimersByTimeAsync(59_000)})
  expect(getUpdateInfo).toHaveBeenCalledTimes(1)
  expect(result.current).toBe(false)
  expect(signal?.aborted).toBe(false)
  await act(async()=>{await vi.advanceTimersByTimeAsync(1000)})
  expect(result.current).toBe(true)
  expect(signal?.aborted).toBe(true)
  await act(async()=>{await vi.advanceTimersByTimeAsync(120_000)})
  expect(getUpdateInfo).toHaveBeenCalledTimes(1)
  unmount()
})
