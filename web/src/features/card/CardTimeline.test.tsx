import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { readSelection, readValue, writeSelection } from '@/features/editor/dom'
import { en } from '@/i18n/locales/en'
import { installFakeApi, type FakeCall } from '@/test/fakeApi'
import type { Comment } from '@/lib/api/types'
import { QueryClientProvider } from '@tanstack/react-query'
import { MemoryRouter } from 'react-router-dom'
import { Toaster } from '@/components/ui/sonner'
import { ThemeProvider } from '@/lib/theme'
import { renderApp } from '@/test/renderApp'
import { CardTimeline } from './CardTimeline'

/** 在可编辑区发一段 beforeinput 文字 */
function insertText(editor: HTMLElement, data: string): void {
  editor.dispatchEvent(new InputEvent('beforeinput', { inputType: 'insertText', data, cancelable: true, bubbles: true }))
}

/** 模拟拼音组合：composition 期间由浏览器改 DOM，结束后用 insertText 上屏 */
function composeCjk(editor: HTMLElement, pinyin: string, committed: string, afterMarker: string): void {
  fireEvent.compositionStart(editor)
  fireEvent.compositionUpdate(editor, { data: pinyin })
  const line = editor.querySelector('[data-task]') as HTMLElement
  line.textContent = afterMarker + committed
  writeSelection(editor, afterMarker.length + committed.length, afterMarker.length + committed.length)
  fireEvent.compositionEnd(editor, { data: committed })
}

describe('CardTimeline 评论框', () => {
  it('空任务项中文上屏、回车续项、发布后原文与复选框渲染正确', async () => {
    const posted: string[] = []
    let comments: Comment[] = []
    installFakeApi({
      'GET /api/v1/boards/:id/activity': { events: [], has_more: false, latest: 0, actors: [] },
      'POST /api/v1/cards/:id/comments': (call: FakeCall) => {
        const body = (call.body as { body: string }).body
        posted.push(body)
        const created: Comment = {
          id: 1,
          board_id: 1,
          card_id: 1,
          author_kind: 'human',
          author: 'human',
          body,
          created_at: '2026-11-18T10:00:00Z',
          updated_at: '2026-11-18T10:00:00Z',
        }
        comments = [created]
        return { body: created }
      },
    })

    const noopRef = () => null
    const { rerender, queryClient } = renderApp(
      <CardTimeline cardId={1} boardId={1} comments={comments} engineers={[]} renderCardReference={noopRef} />,
    )

    const editor = await screen.findByRole('textbox', { name: en.card.comment.title })
    editor.dispatchEvent(new Event('focus'))

    act(() => {
      insertText(editor, '- [ ] ')
      writeSelection(editor, 6, 6)
      composeCjk(editor, 'zhongwen', '中文', '- [ ] ')
    })

    expect(editor.querySelector('[data-task="0"]')).toBeTruthy()
    expect(readValue(editor)).toBe('- [ ] 中文')
    expect(readSelection(editor)).toEqual({ anchor: 8, head: 8 })

    act(() => {
      editor.dispatchEvent(new InputEvent('beforeinput', { inputType: 'insertParagraph', cancelable: true, bubbles: true }))
    })
    expect(readValue(editor)).toBe('- [ ] 中文\n- [ ] ')
    expect(editor.querySelectorAll('[data-task="0"]')).toHaveLength(2)

    act(() => {
      editor.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', code: 'Enter', ctrlKey: true, cancelable: true, bubbles: true }))
    })
    await waitFor(() => expect(posted).toEqual(['- [ ] 中文\n- [ ]']))

    rerender(
      <ThemeProvider>
        <QueryClientProvider client={queryClient}>
          <MemoryRouter initialEntries={['/']}>
            <CardTimeline cardId={1} boardId={1} comments={comments} engineers={[]} renderCardReference={noopRef} />
          </MemoryRouter>
          <Toaster />
        </QueryClientProvider>
      </ThemeProvider>,
    )
    const commentBlock = within(screen.getByText('中文').closest('li.rounded-2xl') as HTMLElement)
    const boxes = commentBlock.getAllByRole('checkbox')
    expect(boxes).toHaveLength(2)
    expect(boxes.every((box) => !(box as HTMLInputElement).checked)).toBe(true)
    expect(commentBlock.getByText('中文')).toBeInTheDocument()
  })
})