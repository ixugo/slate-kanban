import { TerminalIcon } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogTitle, DialogTrigger } from '@/components/ui/dialog'
import { useTranslation } from '@/i18n/react'
import { displayKey } from '@/lib/cardKey'
import { useDesktopDispatch } from '@/lib/useDesktopDispatch'
import type { CardDetail } from '@/lib/api/types'

const phaseKeys = {
  keywords: 'card.terminal.keywords',
  context: 'card.terminal.context',
  plan: 'card.terminal.plan',
  development: 'card.terminal.development',
  review: 'card.terminal.review',
} as const
const statusKeys = {
  running: 'card.terminal.running',
  finished: 'card.terminal.finished',
  failed: 'card.terminal.failed',
  canceled: 'card.terminal.canceled',
} as const

interface Transcript {
  runs: {
    id: number
    phase: keyof typeof phaseKeys
    host: string
    started_at?: string
    effort?: string
    state: keyof typeof statusKeys
    truncated: boolean
  }[]
  run_id: number
  text: string
  diagnostics?: string
}

export function CardTerminal({ card }: { card: CardDetail }) {
  const { t } = useTranslation()
  const bridge = useDesktopDispatch()
  const [open, setOpen] = useState(false)

  if (!bridge) return null

  return (
    <Dialog open={open} onOpenChange={setOpen}>
      <DialogTrigger asChild>
        <Button type="button" variant="secondary" size="icon-sm" aria-label={t('card.terminal.title')} title={t('card.terminal.title')}>
          <TerminalIcon className="size-3.5" aria-hidden />
        </Button>
      </DialogTrigger>
      <DialogContent className="flex h-[70dvh] flex-col gap-3 p-4 sm:max-w-3xl">
        <DialogTitle className="pr-10">{t('card.terminal.title')} · {displayKey(card.key)}</DialogTitle>
        <DialogDescription className="sr-only">{t('card.terminal.description')}</DialogDescription>
        {open && <TerminalOutput key={card.id} bridge={bridge} boardId={card.board_id} cardId={card.id} />}
      </DialogContent>
    </Dialog>
  )
}

function TerminalOutput({ bridge, boardId, cardId }: { bridge: string; boardId: number; cardId: number }) {
  const { t } = useTranslation()
  const [runId, setRunId] = useState(0)
  const output = useRef<HTMLPreElement>(null)
  const following = useRef(true)
  const [snapshot, setSnapshot] = useState<{ requested: number; data: Transcript }>()
  const [isError, setError] = useState(false)
  const data = snapshot?.data
  const current = snapshot?.requested === runId ? data : undefined

  useEffect(() => {
    const controller = new AbortController()
    const { signal } = controller
    let timer: ReturnType<typeof setTimeout>
    const receive = (frame: Transcript | string) => {
      if (signal.aborted) return
      setError(false)
      setSnapshot((prev) => {
        if (typeof frame !== 'string') return { requested: runId, data: frame }
        if (!frame || prev?.requested !== runId) return prev
        return { requested: runId, data: { ...prev.data, text: prev.data.text + frame } }
      })
    }
    async function connect() {
      try {
        const response = await fetch(`${bridge}?board_id=${boardId}&card_id=${cardId}&run_id=${runId}`, {
          headers: { 'X-Slate-Desktop': 'dispatch', Accept: 'application/x-ndjson' }, signal,
        })
        if (!response.ok) throw new Error('Could not read the desktop transcript')
        if (response.body && response.headers.get('Content-Type')?.includes('application/x-ndjson')) {
          const reader = response.body.getReader()
          const decoder = new TextDecoder()
          let pending = ''
          while (!signal.aborted) {
            const { done, value } = await reader.read()
            if (done) break
            const lines = (pending + decoder.decode(value, { stream: true })).split('\n')
            pending = lines.pop()!
            for (const line of lines) if (line) receive(JSON.parse(line))
          }
        } else {
          receive(await response.json())
        }
      } catch {
        if (!signal.aborted) setError(true)
      }
      if (!signal.aborted) timer = setTimeout(connect, 1000)
    }
    void connect()
    return () => {
      controller.abort()
      clearTimeout(timer)
    }
  }, [bridge, boardId, cardId, runId])
  const selected = current?.runs.find((run) => run.id === current.run_id)

  useEffect(() => {
    if (following.current && output.current) output.current.scrollTop = output.current.scrollHeight
  }, [current?.text, selected?.id])

  return (
    <>
      {!!data?.runs.length && (
        <div className="flex flex-wrap items-center gap-2">
          <select
            className="native-select h-8 min-w-0 max-w-full border bg-background ps-2"
            aria-label={t('card.terminal.run')}
            value={data.runs.some((run) => run.id === runId) ? runId : 0}
            onChange={(event) => {
              following.current = true
              setRunId(Number(event.target.value))
            }}
          >
            <option value={0}>{t('card.terminal.latest')}</option>
            {data.runs.map((run) => (
              <option key={run.id} value={run.id}>{t(phaseKeys[run.phase])} · {run.host}{run.started_at && ` · ${new Date(run.started_at).toLocaleTimeString()}`}</option>
            ))}
          </select>
          {selected && (
            <span className="text-muted-foreground" role="status">
              {t(phaseKeys[selected.phase])} · {selected.host}{selected.effort && ` · ${selected.effort}`} · {t(statusKeys[selected.state])}
            </span>
          )}
        </div>
      )}
      {selected?.truncated && <p className="text-muted-foreground">{t('card.terminal.truncated')}</p>}
      {isError && <p className="text-destructive" role="alert">{t('card.terminal.error')}</p>}
      <pre
        ref={output}
        tabIndex={0}
        aria-label={t('card.terminal.description')}
        className="min-h-0 flex-1 overflow-auto rounded-xl border bg-muted/50 p-3 font-mono text-xs leading-relaxed break-words whitespace-pre-wrap"
        onScroll={(event) => {
          const pane = event.currentTarget
          following.current = pane.scrollHeight - pane.scrollTop - pane.clientHeight < 24
        }}
      >
        {current?.text || (!isError && (
          !current ? t('card.terminal.loading')
            : selected ? t('card.terminal.noOutput') : t('card.terminal.empty')
        ))}
      </pre>
      {current?.diagnostics && (
        <details open={!current.text || undefined} className="shrink-0 rounded-lg border p-2 text-xs">
          <summary className="cursor-pointer text-muted-foreground">{t('card.terminal.diagnostics')}</summary>
          <pre className="mt-2 max-h-40 overflow-auto whitespace-pre-wrap break-words font-mono">{current.diagnostics}</pre>
        </details>
      )}
    </>
  )
}
