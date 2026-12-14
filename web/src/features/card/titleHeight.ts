/** 让标题输入框的高度跟着内容走，长标题换行后也能完整看到（不依赖浏览器的 field-sizing） */
export function fitTitleHeight(el: HTMLTextAreaElement | null) {
  if (!el) return
  el.style.height = 'auto'
  // border-box 的高度要把上下边框也算进去，否则内容会多出几像素
  const border = el.offsetHeight - el.clientHeight
  el.style.height = `${el.scrollHeight + border}px`
}

/** Also refit when the dialog, sidebar or column changes width. */
export function observeTitle(el: HTMLTextAreaElement | null) {
  if (!el) return
  fitTitleHeight(el)
  if (typeof ResizeObserver === 'undefined') return
  let width = el.clientWidth
  const observer = new ResizeObserver(() => {
    if (el.clientWidth === width) return
    width = el.clientWidth
    fitTitleHeight(el)
  })
  observer.observe(el)
  return () => observer.disconnect()
}
