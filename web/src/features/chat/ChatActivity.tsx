import { BrainIcon, ChevronRightIcon, TerminalIcon } from 'lucide-react'
import { useTranslation } from '@/i18n/react'
import { Markdown } from '@/lib/markdown'
import type { ChatMessage } from './chatApi'

function scriptSummary(text: string) {
  const header = /^\s*Script completed\s+Wall time\s+([\d.]+) seconds?\s+Output:\s*/i.exec(text)
  if (!header) return null
  const info = [header[1] + 's']
  try {
    const result = JSON.parse(text.slice(header[0].length))
    if (Number.isInteger(result?.exit_code)) info.push('exit ' + result.exit_code)
  } catch { /* Partial and plain-text results still have a useful timing header. */ }
  return info.join(' · ')
}

export function ChatActivity({ message }: { message: ChatMessage }) {
  const { t } = useTranslation()
  const { role, text } = message
  if (role === 'user') return <div className="ml-auto w-fit max-w-[85%] rounded-[22px] bg-secondary px-4 py-2.5 whitespace-pre-wrap wrap-anywhere text-body">{text}</div>
  if (role === 'thinking') return <p className="flex items-center gap-2 text-ui text-muted-foreground"><BrainIcon className="size-4"/>{t('chat.thought')}</p>
  const timing = scriptSummary(text)
  if (!timing && role === 'assistant') return <Markdown source={text} className="wrap-anywhere"/>
  const progress = role === 'progress'
  const Icon = progress ? BrainIcon : TerminalIcon
  return <details className="group min-w-0 text-ui">
    <summary className="flex cursor-pointer list-none items-center gap-2 text-muted-foreground hover:text-foreground [&::-webkit-details-marker]:hidden">
      <Icon className="size-4 shrink-0"/>
      <span className="truncate">{progress ? t('chat.thought') : timing ? t('chat.script') : t('chat.toolOutput')}</span>
      {timing && <span className="text-xs tabular-nums">{timing}</span>}
      <ChevronRightIcon className="size-3.5 transition-transform group-open:rotate-90"/>
    </summary>
    <div className="mt-2 max-h-72 overflow-auto rounded-xl bg-muted/50 p-3">
      {progress ? <Markdown source={text}/> : <pre className="font-mono text-xs whitespace-pre-wrap wrap-anywhere">{text}</pre>}
    </div>
  </details>
}
