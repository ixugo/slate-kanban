// 服务端自动重启后，等新版本起来就刷新页面。

import { useEffect, useState } from 'react'
import { getUpdateInfo } from '@/lib/api/endpoints'

const POLL_INTERVAL_MS = 1000
/** 不论 HTTP 请求是否完成，最多等一分钟。 */
const RESTART_TIMEOUT_MS = 60_000

function bare(version: string): string {
  return version.replace(/^v/, '')
}

/** 一次只发一个检查请求，成功、超时或卸载后彻底停止探测。 */
export function useReloadAfterRestart(enabled: boolean, version: string): boolean {
  const [timedOutVersion, setTimedOutVersion] = useState<string | null>(null)
  useEffect(() => {
    if (!enabled) return
    const controller = new AbortController()
    let stopped = false
    let next: ReturnType<typeof setTimeout>
    const deadline = setTimeout(() => {
      stop()
      setTimedOutVersion(version)
    }, RESTART_TIMEOUT_MS)
    function stop() {
      stopped = true
      clearTimeout(next)
      clearTimeout(deadline)
      controller.abort()
    }
    async function poll() {
      if (stopped) return
      try {
        const info = await getUpdateInfo(controller.signal)
        if (stopped) return
        if (bare(info.current) === bare(version)) {
          stop()
          window.location.reload()
          return
        }
      } catch {
        // Restarting the service normally interrupts in-flight requests.
      }
      if (!stopped) next = setTimeout(poll, POLL_INTERVAL_MS)
    }
    next = setTimeout(poll, POLL_INTERVAL_MS)
    return stop
  }, [enabled, version])
  return enabled && timedOutVersion === version
}
