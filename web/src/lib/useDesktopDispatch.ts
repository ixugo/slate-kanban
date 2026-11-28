import { useSyncExternalStore } from 'react'

declare global {
  interface Window {
    slateDesktopDispatch?: string
  }
}

function subscribe(onChange: () => void) {
  window.addEventListener('slate-desktop-dispatch', onChange)
  return () => window.removeEventListener('slate-desktop-dispatch', onChange)
}

export function useDesktopDispatch() {
  return useSyncExternalStore(subscribe, () => window.slateDesktopDispatch)
}
