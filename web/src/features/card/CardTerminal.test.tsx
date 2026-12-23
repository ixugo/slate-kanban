import { render, screen, within, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it, vi } from 'vitest'
import { TerminalOutput } from './CardTerminal'
import { ChatTranscript } from '@/features/chat/ChatActivity'
import type { ChatMessage } from '@/features/chat/chatApi'
import { en } from '@/i18n/locales/en'
import '@/i18n'

const events: ChatMessage[] = [
  { sequence: 1, role: 'progress', text: '**Checking tests**' },
  { sequence: 2, role: 'tool', tool: 'exec_command', call_id: 'cmd1', text: 'git status' },
  { sequence: 3, role: 'tool', call_id: 'cmd1', text: 'clean', exit_code: 0 },
]
const snapshot = (messages?: ChatMessage[], id = 9) => ({
  runs: [{ id, phase: 'development' as const, state: 'running' as const, host: 'codex', truncated: false }],
  run_id: id,
  text: 'retained original output',
  messages,
  diagnostics: 'stderr remains available',
})
const output = (messages?: ChatMessage[], id = 9) => {
  const current = snapshot(messages, id)
  return <TerminalOutput data={current} current={current} runId={id} setRunId={vi.fn()} isError={false}/>
}

describe('task terminal shared chat rendering', () => {
  it('uses chat disclosure and Markdown, keeps command expansion during updates, and retains raw output', async () => {
    const ui = render(<div><section aria-label="chat"><ChatTranscript messages={events}/></section>{output(events)}</div>)
    const chat = screen.getByRole('region', { name: 'chat' })
    const terminal = screen.getByRole('region', { name: en.card.terminal.description })
    for (const pane of [chat, terminal]) {
      expect(within(pane).getByText('Checking tests').tagName).toBe('STRONG')
      expect(within(pane).getByText('Ran git status').closest('details')?.open).toBe(false)
    }
    await userEvent.click(within(terminal).getByText('Ran git status'))
    expect(within(terminal).getByText('Ran git status').closest('details')?.open).toBe(true)
    const next: ChatMessage[] = [
      ...events.slice(0,2),
      { ...events[2], text: 'clean\nmore output' },
      { sequence: 4, role: 'tool', tool: 'exec_command', call_id: 'cmd2', text: 'go test' },
      { sequence: 5, role: 'tool', call_id: 'cmd2', text: 'assertion failed', exit_code: 1 },
      { sequence: 6, role: 'error', text: 'Network problem' },
      { sequence: 7, role: 'assistant', text: 'Final **result**' },
    ]
    ui.rerender(<div><section aria-label="chat"><ChatTranscript messages={events}/></section>{output(next)}</div>)
    const group = within(terminal).getByText('Ran 2 commands').closest('details')!
    expect(group.open).toBe(true)
    let command = within(terminal).getByText('Ran git status').closest('details')!
    expect(command.open).toBe(true)
    expect(command.querySelector('pre')?.textContent).toBe('$ git status\nclean\nmore output')
    expect(within(terminal).getByText('Failed · 1')).toBeVisible()
    expect(within(terminal).getByRole('alert')).toHaveTextContent('Network problem')
    expect(within(terminal).getByText('result').tagName).toBe('STRONG')
    await userEvent.click(screen.getByText(en.chat.rawOutput))
    expect(screen.getByText('retained original output')).toBeVisible()
    await userEvent.click(screen.getByText(en.card.terminal.diagnostics))
    expect(screen.getByText('stderr remains available')).toBeVisible()
    ui.rerender(<div><section aria-label="chat"><ChatTranscript messages={events}/></section>{output(next, 10)}</div>)
    expect(within(terminal).getByText('Ran 2 commands').closest('details')?.open).toBe(false)
    command = within(terminal).getByText('Ran git status').closest('details')!
    expect(command.open).toBe(false)
  })

  it('keeps legacy snapshots readable and does not expose private model reasoning', async () => {
    const ui = render(output())
    expect(screen.getByText('retained original output')).toBeVisible()
    ui.rerender(output([{ sequence: 1, role: 'thinking', text: 'private' },
      { sequence: 2, role: 'progress', text: 'Visible process\n' + 'more '.repeat(110) }]))
    const process = screen.getByText(/Thought process · Visible process/)
    expect(process.closest('details')?.open).toBe(false)
    expect(screen.queryByText('private')).toBeNull()
    await userEvent.click(process)
    await waitFor(() => expect(process.closest('details')?.open).toBe(true))
  })
})
