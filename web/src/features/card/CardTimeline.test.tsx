import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { useState } from 'react'
import userEvent from '@testing-library/user-event'
import { cardEvidence } from './CardEvidence'
import { makeCard } from '@/test/factories'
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

describe('CardTimeline 历史报告', () => {
  const attachment = '/api/v1/attachments/0123456789abcdef0123456789abcdef'
  const at = '2026-11-18T10:00:00Z'
  const item = (id: number, body: string, target?: number): Comment => ({
    id, board_id: 1, card_id: 1, author_kind: 'agent', author: 'Reviewer', body,
    created_at: at, updated_at: at, report_archived_by: target,
  })
  const comments = [
    item(1, 'First review failure\n\n- [x] Initial test evidence\n\n![Original screenshot]('+attachment+')', 3),
    item(2, 'Second review failure', 3),
    item(3, 'Previous consolidated review evidence', 5),
    item(4, 'Repeated test report', 5),
    item(5, 'Current consolidated review'),
    { ...item(6, 'Human requirement: review failed previously'), author_kind: 'human' as const },
    item(7, 'Short unarchived Agent report'),
  ]
  it('folds only marked reports, renders originals and references in descending order when opened', async () => {
    const api = installFakeApi({ 'GET /api/v1/boards/:id/activity': { events: [], has_more: false, latest: 0, actors: [] } })
    renderApp(<CardTimeline cardId={1} boardId={1} comments={comments} engineers={[]} renderCardReference={(_, label) => label} />)
    expect(screen.getByText('Current consolidated review')).toBeVisible()
    expect(screen.getByText('Human requirement: review failed previously')).toBeVisible()
    expect(screen.getByText('Short unarchived Agent report')).toBeVisible()
    expect(screen.queryByText('Repeated test report')).toBeNull()
    expect(screen.queryByRole('img', { name: 'Original screenshot' })).toBeNull()
    const archive = screen.getByRole('button', { name: 'Previous reports and review evidence (4)' })
    expect(archive).toHaveAttribute('aria-expanded', 'false')
    await userEvent.click(archive)
    const history = document.getElementById('report-archive-1')!
    expect(archive).toHaveAttribute('aria-expanded', 'true')
    expect([...history.querySelectorAll('li[id]')].map(node => node.id)).toEqual(['card-comment-1-4', 'card-comment-1-3', 'card-comment-1-2', 'card-comment-1-1'])
    expect(within(history).getByRole('img', { name: 'Original screenshot' })).toHaveAttribute('src', attachment)
    expect(within(history).getByRole('checkbox', { name: 'Initial test evidence' })).toBeChecked()
    expect(within(history).getByText('Comment ID 1')).toBeVisible()
    expect(within(history).queryByRole('button', { name: en.common.delete })).toBeNull()
    expect(document.querySelector('#card-comment-1-1 time')).toHaveAttribute('datetime', at)
    await userEvent.click(within(document.getElementById('card-comment-1-1')!).getByRole('button', { name: 'Consolidated into comment ID 3' }))
    await waitFor(() => expect(document.getElementById('card-comment-1-3')).toHaveClass('ring-2'))
    await userEvent.click(within(document.getElementById('card-comment-1-3')!).getByRole('button', { name: 'Consolidated into comment ID 5' }))
    await waitFor(() => expect(document.getElementById('card-comment-1-5')).toHaveClass('ring-2'))
    await userEvent.click(archive)
    expect(screen.queryByText('First review failure')).toBeNull()
    expect(api.calls.every(call => call.method === 'GET')).toBe(true)
  })
  it('opens historical evidence from a raw delivery source each time, even after re-closing the history', async () => {
    installFakeApi({ 'GET /api/v1/boards/:id/activity': { events: [], has_more: false, latest: 0, actors: [] } })
    function Fixture() {
      const [focus, setFocus] = useState<{ id: number }>()
      return <><button onClick={() => setFocus({ id: 1 })}>View original source</button><CardTimeline readOnly cardId={1} boardId={1} comments={comments} engineers={[]} renderCardReference={(_, label) => label} focusComment={focus} /></>
    }
    renderApp(<Fixture />)
    const archive = screen.getByRole('button', { name: 'Previous reports and review evidence (4)' })
    const raw = screen.getByRole('button', { name: 'View original source' })
    await userEvent.click(raw)
    await waitFor(() => expect(document.getElementById('card-comment-1-1')).toHaveClass('ring-2'))
    await userEvent.click(archive)
    expect(archive).toHaveAttribute('aria-expanded', 'false')
    await userEvent.click(raw)
    await waitFor(() => expect(document.getElementById('card-comment-1-1')).toBeVisible())
  })
  it('does not duplicate folded reports in the current task evidence panel', () => {
    const found = cardEvidence({ ...makeCard({ id: 1 }), column_instruction: '', dependencies: [], comments })
    expect(found.map(c => c.id)).not.toContain(1)
    expect(found.map(c => c.id)).not.toContain(4)
  })
})
