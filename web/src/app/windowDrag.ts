import type { MouseEvent } from 'react'

declare global {
  interface Window {
    _wails?: { invoke?: (message: string) => void }
  }
}

function titlebarBridge(event: MouseEvent<HTMLElement>) {
  const target = event.target
  if (event.button !== 0 || event.defaultPrevented || !document.documentElement.hasAttribute('data-slate-mac')) return
  // 排除通过 Portal 冒泡的事件及顶栏内的交互控件。
  if (!(target instanceof Element) || !event.currentTarget.contains(target)) return
  if (target.closest('button, a, input, textarea, select, label, [contenteditable], [role="button"], [role="combobox"], [role="separator"]')) return
  return window._wails
}

export const windowTitlebar = {
  onMouseDown: startWindowDrag,
  onDoubleClick(event: MouseEvent<HTMLElement>) {
    titlebarBridge(event)?.invoke?.('wails:drag:doubleclick')
  },
}

function startWindowDrag(event: MouseEvent<HTMLElement>) {
  const bridge = titlebarBridge(event)
  if (!bridge?.invoke) return
  event.preventDefault()

  // 复用原生拖动：只有左键仍按着的首次移动才发送消息；普通点击、失焦和下一次按键取消候选手势。
  // 监听窗口而不是顶栏，鼠标从空白区移入正文或控件时也能继续这次拖动。
  const gesture = new AbortController()
  const cancel = () => gesture.abort()
  const options = { capture: true, once: true, signal: gesture.signal }
  window.addEventListener('mousemove', (move) => {
    cancel()
    if (move.buttons & 1) bridge.invoke?.('wails:drag')
  }, options)
  window.addEventListener('mouseup', cancel, options)
  window.addEventListener('mousedown', cancel, options)
  window.addEventListener('blur', cancel, options)
}
