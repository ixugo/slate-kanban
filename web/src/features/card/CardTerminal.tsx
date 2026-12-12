import { useQuery } from '@tanstack/react-query'
import { TerminalIcon } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogTitle, DialogTrigger } from '@/components/ui/dialog'
import { useTranslation } from '@/i18n/react'
import { displayKey } from '@/lib/cardKey'
import { useDesktopDispatch } from '@/lib/useDesktopDispatch'
import type { CardDetail } from '@/lib/api/types'

const phaseKeys = {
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
        {open && <TerminalOutput bridge={bridge} boardId={card.board_id} cardId={card.id} />}
      </DialogContent>
    </Dialog>
  )
}

function TerminalOutput({ bridge, boardId, cardId }: { bridge: string; boardId: number; cardId: number }) {
  const { t } = useTranslation()
  const [runId, setRunId] = useState(0)
  const output = useRef<HTMLPreElement>(null)
  const following = useRef(true)
  const { data, isPending, isError, isPlaceholderData } = useQuery({
    queryKey: ['desktop-transcript', bridge, boardId, cardId, runId],
    queryFn: async ({ signal }): Promise<Transcript> => {
      const response = await fetch(`${bridge}?board_id=${boardId}&card_id=${cardId}&run_id=${runId}`, {
        headers: { 'X-Slate-Desktop': 'dispatch' },
        signal,
      })
      if (!response.ok) throw new Error('Could not read the desktop transcript')
      return response.json()
    },
    refetchInterval: 1000,
    gcTime: 0,
    retry: false,
    placeholderData: (previous) => previous,
  })
  const current = isPlaceholderData ? undefined : data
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
              <option key={run.id} value={run.id}>#{run.id} · {t(phaseKeys[run.phase])} · {run.host}</option>
            ))}
          </select>
          {selected && (
            <span className="text-muted-foreground" role="status">
              {t(phaseKeys[selected.phase])} · {selected.host} · {t(statusKeys[selected.state])}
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
          isPending || isPlaceholderData ? t('card.terminal.loading')
            : selected ? t('card.terminal.noOutput') : t('card.terminal.empty')
        ))}
      </pre>
      {current?.diagnostics && (
        <details className="shrink-0 rounded-lg border p-2 text-xs">
          <summary className="cursor-pointer text-muted-foreground">{t('card.terminal.diagnostics')}</summary>
          <pre className="mt-2 max-h-40 overflow-auto whitespace-pre-wrap break-words font-mono">{current.diagnostics}</pre>
        </details>
      )}
    </>
  )
}
