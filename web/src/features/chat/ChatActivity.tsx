import { BlocksIcon, ChevronRightIcon, TerminalSquareIcon } from 'lucide-react'
import { useTranslation } from '@/i18n/react'
import { Markdown } from '@/lib/markdown'
import type { ChatMessage } from './chatApi'

type Activity = ChatMessage & { command?: string }

// Pair by ID, not adjacency. Parallel calls can finish in any order.
function transcript(messages: ChatMessage[]) {
  const rows: (ChatMessage | Activity[])[] = []
  const pending = new Map<string, Activity>()
  for (const message of messages) {
    if (message.role === 'thinking') continue
    if (message.role !== 'tool') {
      pending.clear()
      rows.push(message)
      continue
    }
    const { call_id, tool } = message
    const invocation = call_id && pending.get(call_id)
    if (call_id && !tool && invocation) {
      invocation.text = message.text
      invocation.exit_code = message.exit_code
      pending.delete(call_id)
      continue
    }
    const activity: Activity = { ...message }
    if (tool && !tool.startsWith('mcp__')) {
      activity.command = message.text
      activity.text = ''
    }
    if (call_id && tool) pending.set(call_id, activity)
    const previous = rows.at(-1)
    if (Array.isArray(previous) && previous[0].tool?.startsWith('mcp__') !== true && !tool?.startsWith('mcp__')) {
      previous.push(activity)
    } else rows.push([activity])
  }
  return rows
}

const summaryStyle = 'flex cursor-pointer list-none items-center gap-2 text-ui text-muted-foreground hover:text-foreground [&::-webkit-details-marker]:hidden [details[open]>&>svg:last-child]:rotate-90'
const arrow = <ChevronRightIcon className="size-3.5 shrink-0 transition-transform"/>

export function ChatTranscript({ messages }: { messages: ChatMessage[] }) {
  const { t } = useTranslation()
  return transcript(messages).map((row, i) => {
    if (!Array.isArray(row)) return <ChatActivity key={i} message={row}/>
    if (row.length === 1) return <ChatActivity key={i} message={row[0]}/>
    return <details key={i} className="min-w-0">
      <summary className={summaryStyle}>
        <TerminalSquareIcon className="size-4"/>{t('chat.commands', { count: row.length })}{arrow}
      </summary>
      <div className="mt-3 ml-2 space-y-3 border-l pl-4">
        {row.map((event, index) => <ChatActivity key={index} message={event}/>)}
      </div>
    </details>
  })
}

function scriptResult(text: string) {
  const header = /^\s*Script completed\s+Wall time\s+([\d.]+) seconds?\s+Output:\s*/i.exec(text)
  if (!header) return
  const output = text.slice(header[0].length)
  const time = header[1] + 's'
  try {
    const result = JSON.parse(output)
    if (Number.isInteger(result?.exit_code)) return {
      time: time + ' · exit ' + result.exit_code, exit: result.exit_code as number,
      output: typeof result.output === 'string' ? result.output : output,
    }
  } catch { /* Some scripts emit ordinary text. */ }
  return { time, output }
}

export function ChatActivity({ message }: { message: Activity }) {
  const { t } = useTranslation()
  const { role, text, command, tool } = message
  if (role === 'user') return <div className="ml-auto w-fit max-w-[85%] rounded-[22px] bg-secondary px-4 py-2.5 whitespace-pre-wrap wrap-anywhere text-body">{text}</div>
  if (role === 'thinking') return null
  if (role !== 'tool') return <Markdown source={text} className="wrap-anywhere"/>
  const result = scriptResult(text)
  const exit = message.exit_code ?? result?.exit
  const server = tool?.startsWith('mcp__') ? tool.split('__')[1] : ''
  const label = server ? t('chat.integration', { name: server.toLowerCase() === 'slate' ? 'Slate' : server })
    : command ? t('chat.ran') + ' ' + command : result ? t('chat.script') : t('chat.toolOutput')
  const Icon = server ? BlocksIcon : TerminalSquareIcon
  return <details className="min-w-0 text-ui">
    <summary className={summaryStyle}>
      <Icon className="size-4 shrink-0"/>
      <span className="truncate">{label}</span>
      {result && <span className="shrink-0 text-xs tabular-nums">{result.time}</span>}
      {arrow}
    </summary>
    <div className="mt-2 rounded-xl border bg-muted/60 p-3 text-xs">
      {command && <div className="mb-2 text-muted-foreground">Shell</div>}
      {server && <div className="mb-2 text-muted-foreground">{tool}</div>}
      <pre className="max-h-64 overflow-auto font-mono whitespace-pre">{command && '$ ' + command + '\n'}{result?.output ?? text}</pre>
      {exit !== undefined && <div className="mt-1 text-right text-muted-foreground">{exit === 0 ? '✓ ' + t('chat.commandOK') : t('chat.commandFailed') + ' · ' + exit}</div>}
      {result && <details className="mt-2 text-muted-foreground"><summary className="cursor-pointer">{t('chat.rawOutput')}</summary>
        <pre className="max-h-48 overflow-auto whitespace-pre-wrap wrap-anywhere">{text}</pre></details>}
    </div>
  </details>
}
