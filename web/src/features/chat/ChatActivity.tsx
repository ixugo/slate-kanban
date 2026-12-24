import { BlocksIcon, ChevronRightIcon, TerminalSquareIcon, BrainIcon, CircleAlertIcon } from 'lucide-react'
import { useRef } from 'react'
import { useTranslation } from '@/i18n/react'
import { Markdown } from '@/lib/markdown'
import type { ChatMessage } from './chatApi'

type Activity = ChatMessage & { command?: string }

// Pair by ID, not adjacency. Parallel calls can finish in any order.
function transcript(messages: ChatMessage[], showThinking: boolean) {
  const rows: (ChatMessage | Activity[])[] = []
  const pending = new Map<string, Activity>()
  for (const message of messages) {
    if (message.role === 'thinking' && !showThinking) continue
    if (message.role !== 'tool') {
      if (message.role === 'user') pending.clear()
      rows.push(message)
      continue
    }
    const { call_id, tool } = message
    const invocation = call_id && pending.get(call_id)
    if (call_id && !tool && invocation) {
      invocation.text = message.text
      invocation.exit_code = message.exit_code
      invocation.failed = message.failed
      pending.delete(call_id)
      continue
    }
    const activity: Activity = { ...message }
    if (tool) {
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

const summaryStyle = (compact: boolean) => 'flex cursor-pointer list-none items-center gap-2 text-muted-foreground hover:text-foreground [&::-webkit-details-marker]:hidden [details[open]>&>svg:last-child]:rotate-90 ' + (compact ? 'text-ui' : 'text-sm leading-6')
const arrow = <ChevronRightIcon className="size-3.5 shrink-0 transition-transform"/>

type Expansion = { open: boolean; onToggle: (event: React.SyntheticEvent<HTMLDetailsElement>) => void }

function messageKey(message: ChatMessage, index: number) {
  return message.sequence !== undefined ? `event:${message.sequence}`
    : message.call_id ? `call:${message.call_id}` : `row:${index}`
}

export function ChatTranscript({ messages, showThinking = false, compact = false }: { messages: ChatMessage[]; showThinking?: boolean; compact?: boolean }) {
  const { t } = useTranslation()
  // Native details are normally uncontrolled. Remember their state by stable
  // event identity so a second adjacent command or cumulative result cannot
  // collapse an already expanded row during streaming.
  const expanded = useRef(new Map<string, boolean>())
  const disclosure = (key: string, initiallyOpen = false): Expansion => ({
    open: expanded.current.get(key) ?? initiallyOpen,
    onToggle: (event) => { expanded.current.set(key, event.currentTarget.open) },
  })
  return transcript(messages, showThinking).map((row, i) => {
    const first = Array.isArray(row) ? row[0] : row
    const key = messageKey(first, i)
    if (!Array.isArray(row)) return <ChatActivity key={key} message={row} expansion={disclosure(key)} showThinking={showThinking} compact={compact}/>
    if (row.length === 1) return <ChatActivity key={key} message={first} expansion={disclosure(key)} compact={compact}/>
    const failed = row.some(event => {
      const exit = event.exit_code ?? scriptResult(event.text)?.exit
      return event.failed || (exit !== undefined && exit !== 0)
    })
    return <details key={key} className="min-w-0" {...disclosure('group:'+key, row.some((event, index) => expanded.current.get(messageKey(event, index + i)) === true))}>
      <summary className={summaryStyle(compact)}>
        <TerminalSquareIcon className="size-4"/>{t('chat.commands', { count: row.length })}{failed && <span className="flex items-center gap-1 text-destructive"><CircleAlertIcon className="size-3.5"/>{t('chat.commandFailed')}</span>}{arrow}
      </summary>
      <div className="mt-3 ml-2 space-y-3 border-l pl-4">
        {row.map((event, index) => {
          const id = messageKey(event, index + i)
          return <ChatActivity key={id} message={event} expansion={disclosure(id)} compact={compact}/>
        })}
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

export function ChatActivity({ message, expansion, showThinking, compact = false }: { message: Activity; expansion?: Expansion; showThinking?: boolean; compact?: boolean }) {
  const { t } = useTranslation()
  const { role, text, command, tool } = message
  const prose = compact ? 'wrap-anywhere' : 'wrap-anywhere text-body leading-6 font-[450]'
  if (role === 'user') return <div className={'ml-auto w-fit max-w-[85%] rounded-[22px] bg-secondary px-4 py-2.5 whitespace-pre-wrap wrap-anywhere text-body' + (compact ? '' : ' leading-6 font-[450]')}>{text}</div>
  // Model-private reasoning has never been exposed by chat or terminal.
  // The terminal may show a neutral activity marker, not private content.
  if (role === 'thinking') return showThinking ? <div className={'flex items-center gap-2 text-muted-foreground ' + (compact ? 'text-ui' : 'text-sm leading-6')}><BrainIcon className="size-4"/>{t('chat.thought')}</div> : null
  if (role === 'error') return <div role="alert" className="flex min-w-0 items-start gap-2 text-destructive"><CircleAlertIcon className="mt-0.5 size-4 shrink-0"/><Markdown source={text} className={'min-w-0 ' + prose}/></div>
  if (role === 'progress' && (text.length > 500 || text.split('\n').length > 6)) return <details className="min-w-0" {...expansion}>
    <summary className={summaryStyle(compact)}><BrainIcon className="size-4 shrink-0"/><span className="truncate">{t('chat.thought')} · {text.trim().split('\n')[0].slice(0, 120)}</span>{arrow}</summary>
    <div className="mt-2 ml-2 border-l pl-4"><Markdown source={text} className={prose}/></div>
  </details>
  if (role !== 'tool') return <Markdown source={text} className={prose}/>
  const result = scriptResult(text)
  const exit = message.exit_code ?? result?.exit
  const failed = message.failed || (exit !== undefined && exit !== 0)
  const server = tool?.startsWith('mcp__') ? tool.split('__')[1] : ''
  const label = server ? t('chat.integration', { name: server.toLowerCase() === 'slate' ? 'Slate' : server })
    : command ? t('chat.ran') + ' ' + command : result ? t('chat.script') : t('chat.toolOutput')
  const Icon = server ? BlocksIcon : TerminalSquareIcon
  return <details className="min-w-0 text-ui" {...expansion}>
    <summary className={summaryStyle(compact)}>
      <Icon className="size-4 shrink-0"/>
      <span className="truncate">{label}</span>
      {result && <span className="shrink-0 text-xs tabular-nums">{result.time}</span>}
      {failed && <span className="flex items-center gap-1 text-destructive"><CircleAlertIcon className="size-3.5"/>{t('chat.commandFailed')}{exit !== undefined && ' · ' + exit}</span>}
      {arrow}
    </summary>
    <div className="mt-2 rounded-xl border bg-muted/60 p-3 text-xs">
      {command && <div className="mb-2 text-muted-foreground">Shell</div>}
      {server && <div className="mb-2 text-muted-foreground">{tool}</div>}
      <pre className="max-h-64 overflow-auto font-mono whitespace-pre">{command && (server ? command : '$ ' + command) + '\n'}{result?.output ?? text}</pre>
      {exit === 0 && <div className="mt-1 text-right text-muted-foreground">✓ {t('chat.commandOK')}</div>}
      {result && <details className="mt-2 text-muted-foreground"><summary className="cursor-pointer">{t('chat.rawOutput')}</summary>
        <pre className="max-h-48 overflow-auto whitespace-pre-wrap wrap-anywhere">{text}</pre></details>}
    </div>
  </details>
}
