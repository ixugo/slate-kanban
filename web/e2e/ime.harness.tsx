// Playwright 专用：只挂描述编辑器和评论编辑器，不依赖看板接口。

import { QueryClientProvider } from '@tanstack/react-query'
import { StrictMode, useState } from 'react'
import { createRoot } from 'react-dom/client'
import { DescriptionEditor } from '@/features/card/DescriptionEditor'
import { LazyEditor, type LiveEditorDraft } from '@/features/editor/LazyEditor'
import { readValue } from '@/features/editor/dom'
import { initialLanguage, loadLanguage } from '@/i18n'
import { en } from '@/i18n/locales/en'
import { createQueryClient } from '@/lib/queryClient'
import { ThemeProvider } from '@/lib/theme'
import '@/index.css'

/** 从页面上的 contenteditable 根节点读出 Markdown 原文，给断言脚本用 */
function readEditorMarkdown(selector: string): string {
  const root = document.querySelector<HTMLElement>(selector)
  return root ? readValue(root) : ''
}

;(window as unknown as { __readEditorMarkdown: typeof readEditorMarkdown }).__readEditorMarkdown = readEditorMarkdown

function CommentHarness() {
  const [draft, setDraft] = useState<LiveEditorDraft>({ value: '- [ ] ' })
  return (
    <LazyEditor
      compact
      {...draft}
      onChange={setDraft}
      max={4000}
      placeholder={en.card.comment.placeholder}
      label={en.card.comment.title}
      toolbarOnFocus
      boardId={1}
    />
  )
}

function HarnessApp() {
  const [desc, setDesc] = useState(new URLSearchParams(location.search).get('description') ?? '- [ ] ')
  return (
    <main className="mx-auto max-w-xl space-y-10 p-6 font-sans">
      <section data-testid="desc-section">
        <DescriptionEditor boardId={1} value={desc} onSave={setDesc} />
      </section>
      <section data-testid="comment-section">
        <h2 className="mb-2 text-sm font-semibold">{en.card.comment.title}</h2>
        <div data-editor="comment">
          <CommentHarness />
        </div>
      </section>
    </main>
  )
}

const mount = document.getElementById('root')
if (!mount) throw new Error('缺少 #root')

const queryClient = createQueryClient()

void loadLanguage(initialLanguage()).then(() => {
  createRoot(mount).render(
    <StrictMode>
      <ThemeProvider>
        <QueryClientProvider client={queryClient}>
          <HarnessApp />
        </QueryClientProvider>
      </ThemeProvider>
    </StrictMode>,
  )
})