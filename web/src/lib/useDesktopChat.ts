import { useSyncExternalStore } from 'react'

declare global {
  interface Window { slateDesktopChat?: string }
}
function subscribe(onChange: () => void) {
  window.addEventListener('slate-desktop-chat', onChange)
  return () => window.removeEventListener('slate-desktop-chat', onChange)
}
export function useDesktopChat() {
  return useSyncExternalStore(subscribe, () => window.slateDesktopChat)
}
