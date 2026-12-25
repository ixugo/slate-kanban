import { modelLabel, skillParts } from './chatLabels'
import { isPicture, maxFiles, maxFileBytes } from './chatAttachments'
import { useEffect, useLayoutEffect, useId, useRef, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Popover } from 'radix-ui'
import { FileIcon, ArrowUpIcon, PlusIcon, FolderIcon, ListChecksIcon, SquareIcon, XIcon } from 'lucide-react'
import { Button } from '@/components/ui/button'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Tooltip, TooltipContent, TooltipProvider, TooltipTrigger } from '@/components/ui/tooltip'
import { Textarea } from '@/components/ui/textarea'
import { useTranslation } from '@/i18n/react'
import type { Board } from '@/lib/api/types'
import { cn } from '@/lib/utils'
import { formatTokenCount } from '@/lib/format'
import { chatSkills, type ChatHost, type ChatSkill, type ChatUsage, type DispatchModel, type DispatchProfile } from './chatApi'

const levels = ['none', 'off', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max', 'ultra', 'auto'] as const
const field = 'h-9 w-full min-w-0 rounded-lg border bg-field px-2 text-ui outline-none focus-visible:ring-2 focus-visible:ring-ring'

interface Props {
  autoFocus?: boolean
  bridge: string
  prompt: string
  setPrompt: (prompt: string) => void
  tools: ChatHost[]
  models: DispatchModel[]
  profile: DispatchProfile
  setProfile: (profile: DispatchProfile, editing?: boolean) => void
  efforts: string[]
  files: File[]
  setFiles: (files: File[]) => void
  skills: ChatSkill[]
  setSkills: (skills: ChatSkill[]) => void
  boards: Board[]
  boardId: number
  setBoardId: (id: number) => void
  busy: boolean
  refreshHosts: () => Promise<ChatHost[] | undefined>
  canSend: boolean
  send: (hostAvailable?: boolean) => void
  guideSession: () => void
  stop: () => void
  usage?: ChatUsage
}

function FilePreview({ file }: { file: File }) {
  const [url, setURL] = useState('')
  useEffect(() => {
    if (!isPicture(file)) return
    const src = URL.createObjectURL(file)
    setURL(src)
    return () => URL.revokeObjectURL(src)
  }, [file])
  return isPicture(file) && url
    ? <img src={url} alt="" className="size-9 rounded-lg object-cover" />
    : <FileIcon className="size-5 shrink-0 text-muted-foreground" />
}

export function ChatComposer(p: Props) {
  const { t, i18n } = useTranslation()
  const listId = useId()
  const picker = useRef<HTMLInputElement>(null)
  const [overLimit, setOverLimit] = useState(false)
  useEffect(() => setOverLimit(false), [p.files])
  function attach(files: FileList) {
    if (p.busy || !files.length) return
    const next = [...p.files, ...Array.from(files)]
    if (next.length > maxFiles || next.reduce((n, file) => n + file.size, 0) > maxFileBytes) {
      setOverLimit(true)
      return
    }
    p.setFiles(next)
    input.current?.focus()
  }
  const input = useRef<HTMLTextAreaElement>(null)
  const [caret, setCaret] = useState(0)
  const [suppressed, setSuppressed] = useState(false)
  const [active, setActive] = useState(0)
  const editingModel = useRef(false)
  const [modelOpen, setModelOpen] = useState(false)
  const [projectOpen, setProjectOpen] = useState(false)
  const validatingHost = useRef(false)
  const current = useRef(p)
  useLayoutEffect(() => { current.current = p }, [p])
  const [checkingHost, setCheckingHost] = useState(false)
  function commitProfile(profile: DispatchProfile) {
    editingModel.current = false
    p.setProfile({ ...profile, model: profile.model.trim() })
  }
  const slash = /(?:^|\s)\/([\p{L}\p{N}_.-]*)$/u.exec(p.prompt.slice(0, caret))
  const showSkills = Boolean(slash && !suppressed && !p.busy)
  const catalog = useQuery({
    queryKey: ['chat-skills', p.bridge],
    queryFn: ({ signal }) => chatSkills(p.bridge, signal),
    enabled: showSkills,
    staleTime: 15000,
  })
  const matches = (catalog.data ?? []).filter(skill =>
    !p.skills.some(selected => selected.name === skill.name) &&
    (skill.name + ' ' + (skill.description ?? '')).toLowerCase().includes(slash?.[1]?.toLowerCase() ?? ''),
  )
  const activeIndex = Math.min(active, Math.max(0, matches.length - 1))
  const list = useRef<HTMLDivElement>(null)
  const mirror = useRef<HTMLDivElement>(null)
  const mirrorText = useRef<HTMLDivElement>(null)
  const names = p.skills.map(skill => skill.name)
  const parts = skillParts(p.prompt, names)
  useLayoutEffect(() => {
    const menu = list.current
    const row = menu?.children[activeIndex]
    if (!menu || !row) return
    const bounds = menu.getBoundingClientRect()
    const rect = row.getBoundingClientRect()
    if (rect.bottom > bounds.bottom) menu.scrollTop += rect.bottom - bounds.bottom
    else if (rect.top < bounds.top) menu.scrollTop -= bounds.top - rect.top
  }, [showSkills, activeIndex, matches.length])

  // Only the native textarea paints glyphs, preserving IME, selection and
  // undo. The clipped layer behind it paints skill backgrounds, not text.
  // Translate the content instead of scrolling a second element: its scroll
  // height can differ from a native textarea and clamp to the wrong offset.
  function scrollMirror() {
    const area = input.current
    const content = mirrorText.current
    if (area && content) content.style.transform = 'translate(' + -area.scrollLeft + 'px, ' + -area.scrollTop + 'px)'
  }
  function alignMirror() {
    const area = input.current
    const layer = mirror.current
    const content = mirrorText.current
    if (!area || !layer || !content) return
    const style = getComputedStyle(area)
    layer.style.width = area.clientWidth + 'px'
    layer.style.height = area.clientHeight + 'px'
    Object.assign(content.style, {
      boxSizing: 'border-box', width: layer.style.width, padding: style.padding,
      fontFamily: style.fontFamily, fontSize: style.fontSize, fontWeight: style.fontWeight,
      fontStyle: style.fontStyle, fontVariant: style.fontVariant,
      lineHeight: style.lineHeight, letterSpacing: style.letterSpacing, wordSpacing: style.wordSpacing,
      whiteSpace: 'pre-wrap', overflowWrap: style.overflowWrap, wordBreak: style.wordBreak,
      tabSize: style.tabSize, textIndent: style.textIndent, textAlign: style.textAlign, direction: style.direction,
    })
    scrollMirror()
  }
  useLayoutEffect(() => {
    if (!mirror.current || !input.current) return
    alignMirror()
    const resize = new ResizeObserver(alignMirror)
    resize.observe(input.current)
    return () => resize.disconnect()
  }, [p.prompt, p.skills.length])

  // Restore selection as soon as React commits the token. Waiting a frame
  // can move the caret backwards after the next keystroke.
  const skillCaret = useRef<number | null>(null)
  useLayoutEffect(() => {
    const next = skillCaret.current
    if (next === null) return
    skillCaret.current = null
    input.current?.focus()
    input.current?.setSelectionRange(next, next)
  }, [p.prompt, p.skills.length])

  function chooseSkill(skill: ChatSkill) {
    if (!slash || p.skills.length >= 4) return
    const start = caret - slash[1].length - 1
    const token = '/' + skill.name + ' '
    const next = start + token.length
    p.setPrompt(p.prompt.slice(0, start) + token + p.prompt.slice(caret))
    p.setSkills([...p.skills, skill])
    setCaret(next)
    setSuppressed(true)
    skillCaret.current = next
  }

  const progress = p.usage?.limit ? Math.min(100, p.usage.used / p.usage.limit * 100) : undefined
  const remaining = p.usage?.limit && progress !== undefined
    ? t('chat.contextRemaining', {
        percent: 100 - Math.round(progress),
        used: Math.round(progress),
      })
    : undefined
  function effortLabel(value: string) {
    const level = levels.find(key => key === value)
    return level ? t(`chat.effortLevels.${level}`) : value
  }
  const projectName = p.boards.find(board => board.id === p.boardId)?.name ?? t('chat.selectProject')
  const selectedTool = p.tools.find(tool => tool.id === p.profile.host)
  const toolAvailable = !!selectedTool?.available
  const unavailable = selectedTool && !toolAvailable ? t('chat.agentUnavailable', { name: selectedTool.name }) : ''
  function hasInput() {
    return !!p.prompt.trim() || (!p.busy && p.files.length > 0)
  }
  async function attemptSend() {
    if (!hasInput() || validatingHost.current) return
    if (p.busy) {
      if (p.canSend) p.send()
      return
    }
    if (!p.boards.some(board => board.id === p.boardId)) {
      setProjectOpen(true)
      return
    }
    if (!p.profile.host || !p.profile.model.trim()) {
      setModelOpen(true)
      if (p.profile.host) void p.refreshHosts()
      return
    }
    if (!p.canSend) {
      p.guideSession()
      return
    }
    validatingHost.current = true
    setCheckingHost(true)
    try {
      const fresh = await p.refreshHosts()
      const latest = current.current
      if (!input.current || latest.prompt !== p.prompt || latest.files !== p.files || latest.boardId !== p.boardId ||
          latest.profile.host !== p.profile.host || latest.profile.model !== p.profile.model || latest.profile.effort !== p.profile.effort || latest.busy || !latest.canSend) return
      if (fresh?.some(tool => tool.id === p.profile.host && tool.available)) latest.send(true)
      else setModelOpen(true)
    } catch {
      if (input.current) setModelOpen(true)
    } finally {
      validatingHost.current = false
      setCheckingHost(false)
    }
  }
  const usageLabel = p.usage
    ? (p.usage.limit ? t('chat.tokenBudget', { used: p.usage.used.toLocaleString(), limit: p.usage.limit.toLocaleString() }) : t('chat.tokensUsed', { used: p.usage.used.toLocaleString() }))
    : t('chat.tokensUnknown')

  return <form className="relative rounded-[26px] border border-border/60 bg-card px-3 py-2.5 shadow-card dark:bg-[#303030]"
    onDragOver={event => event.preventDefault()}
    onDrop={event => { event.preventDefault(); attach(event.dataTransfer.files) }}
    onSubmit={event => { event.preventDefault(); void attemptSend() }}>
    {showSkills && <div className="absolute inset-x-0 bottom-[calc(100%+8px)] z-20 overflow-hidden rounded-2xl border bg-popover p-1.5 shadow-float">
      <div className="px-2.5 py-1.5 text-xs font-medium text-muted-foreground">{t('chat.localSkills')}</div>
      {catalog.isPending && <p className="px-2.5 py-2 text-xs text-muted-foreground">{t('common.loading')}</p>}
      {catalog.isError && <p className="px-2.5 py-2 text-xs text-destructive">{t('chat.failed')}</p>}
      {catalog.isSuccess && !matches.length && <p className="px-2.5 py-2 text-xs text-muted-foreground">{t('chat.noSkills')}</p>}
      {p.skills.length >= 4 && <p className="px-2.5 py-2 text-xs text-muted-foreground">{t('chat.skillLimit')}</p>}
      <div ref={list} id={listId} role="listbox" aria-label={t('chat.localSkills')} className="max-h-[min(36dvh,20rem)] overflow-auto overscroll-contain">
        {p.skills.length < 4 && matches.map((skill, index) => <button key={skill.name} id={listId+'-'+index}
          type="button" role="option" aria-selected={index === activeIndex} onMouseDown={event => event.preventDefault()}
          onMouseMove={() => setActive(index)} onClick={() => chooseSkill(skill)}
          className={cn('flex w-full items-center justify-between gap-3 rounded-lg px-2.5 py-2 text-left', index === activeIndex && 'bg-secondary text-blue-600 dark:text-blue-300')}>
          <span className="min-w-0"><span className="block truncate text-ui font-medium">{skill.name}</span>
            {skill.description && <span className="block truncate text-xs text-muted-foreground">{skill.description}</span>}</span>
          <span className="shrink-0 text-xs text-muted-foreground">~/.{skill.source}</span>
        </button>)}
      </div>
    </div>}
    {overLimit && <p role="alert" className="px-2 py-1 text-xs text-destructive">{t('chat.fileLimit')}</p>}
    {p.files.length > 0 && <div className="mb-1 space-y-1 px-1">
      <div className="flex flex-wrap gap-2">{p.files.map((file, i) =>
        <div key={i + file.name} className="flex max-w-full items-center gap-2 rounded-xl border bg-secondary/50 p-1.5">
          <FilePreview file={file}/>
          <div className="min-w-0 text-xs">
            <div className="max-w-36 truncate font-medium" title={file.name}>{file.name}</div>
            <div className="text-muted-foreground">{file.size >= 1048576 ? (file.size / 1048576).toFixed(1) + ' MiB' : Math.ceil(file.size / 1024) + ' KiB'}</div>
          </div>
          <Button type="button" variant="ghost" size="icon-sm" disabled={p.busy}
            aria-label={t('chat.removeFile', {name: file.name})} onClick={() => p.setFiles(p.files.filter((_, j) => j !== i))}><XIcon/></Button>
        </div>)}</div>
    </div>}
    <div className="relative">
      {names.length > 0 && <div ref={mirror} aria-hidden className="pointer-events-none absolute left-0 top-0 overflow-hidden">
        <div ref={mirrorText} className="absolute left-0 top-0 text-transparent">
          {parts.map((part, i) => i % 2
            ? <span key={i} className="rounded bg-blue-500/15">{part}</span>
            : part)}{'\u200b'}
        </div>
      </div>}
    <Textarea autoFocus={p.autoFocus} ref={input} onScroll={scrollMirror}
      onPaste={event => {
        if (event.clipboardData.files.length) {
          event.preventDefault()
          attach(event.clipboardData.files)
        }
      }} rows={2} className="relative z-10 max-h-48 min-h-14 resize-none border-0 bg-transparent px-2 pt-1.5 shadow-none focus-visible:ring-0 text-body md:text-body leading-6 font-[450]"
      placeholder={t(p.busy ? 'chat.steer' : 'chat.prompt')} aria-label={t('chat.prompt')} value={p.prompt}
      aria-controls={showSkills ? listId : undefined} aria-activedescendant={showSkills && matches.length && p.skills.length < 4 ? listId+'-'+activeIndex : undefined}
      onSelect={event => setCaret(event.currentTarget.selectionStart)}
      onChange={event => {
        const value = event.target.value
        if (!p.busy && names.length) {
          const tokens = skillParts(value, names).filter((_, i) => i % 2)
          const selected = p.skills.filter(skill => tokens.includes('/' + skill.name))
          if (selected.length !== names.length) p.setSkills(selected)
        }
        p.setPrompt(value)
        setCaret(event.target.selectionStart)
        setActive(0)
        setSuppressed(false)
      }}
      onKeyDown={event => {
        if (event.nativeEvent.isComposing || event.keyCode === 229) return
        if (showSkills && event.key === 'Escape') {
          event.preventDefault(); setSuppressed(true); return
        }
        if (showSkills && matches.length && p.skills.length < 4) {
          if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
            event.preventDefault()
            setActive((activeIndex + (event.key === 'ArrowDown' ? 1 : matches.length - 1)) % matches.length)
            return
          }
          if (event.key === 'Enter' && !event.shiftKey) {
            event.preventDefault(); chooseSkill(matches[activeIndex]); return
          }
        }
        if (event.key === 'Enter' && !event.shiftKey) {
          event.preventDefault()
          if (!showSkills) void attemptSend()
        }
      }} />
    </div>
    <div className="flex flex-wrap items-center gap-1.5">
      <input hidden type="file" multiple ref={picker} onChange={event => {
        if (event.target.files) attach(event.target.files)
        event.target.value = ''
      }}/>
      <Button type="button" size="icon-sm" variant="ghost" className="rounded-full" disabled={p.busy}
        title={t('chat.attach')} aria-label={t('chat.attach')} onClick={() => picker.current?.click()}><PlusIcon className="size-5"/></Button>
      <span className="inline-flex items-center gap-1.5 rounded-full bg-blue-500/10 px-2.5 py-1.5 text-ui text-blue-700 dark:text-blue-300">
        <ListChecksIcon className="size-4" aria-hidden />{t('chat.taskMode')}
      </span>
      <Select open={projectOpen} onOpenChange={setProjectOpen} value={p.boardId ? String(p.boardId) : ''} disabled={p.busy || checkingHost} onValueChange={value => p.setBoardId(Number(value))}>
        <SelectTrigger size="sm" aria-label={t('chat.selectProject')}
          className="max-w-48 min-w-0 justify-start gap-1.5 rounded-full border-transparent bg-transparent px-2.5 py-0 font-medium hover:bg-secondary data-[state=open]:bg-secondary [&>svg:last-child]:size-3">
          <FolderIcon className="size-3.5 text-muted-foreground" aria-hidden />
          <SelectValue placeholder={t('chat.selectProject')}><span className="truncate">{projectName}</span></SelectValue>
        </SelectTrigger>
        <SelectContent position="popper" side="top" align="start" sideOffset={8} className="w-60 max-w-[calc(100vw-24px)] border bg-popover">
          {p.boards.map(board => <SelectItem key={board.id} value={String(board.id)}>
            <span className="min-w-0 break-words">{board.name}</span>
          </SelectItem>)}
        </SelectContent>
      </Select>
      <div className="ml-auto flex items-center gap-1.5">
        <TooltipProvider delayDuration={150}>
          <Tooltip>
            <TooltipTrigger asChild>
              <span className="grid size-8 cursor-help place-items-center rounded-full text-muted-foreground focus-visible:ring-2 focus-visible:ring-ring"
                tabIndex={0} role="img" aria-label={usageLabel}>
                <svg viewBox="0 0 24 24" className="size-5" aria-hidden>
                  <circle cx="12" cy="12" r="8" fill="none" stroke="currentColor" strokeWidth="2.4" opacity=".24" />
                  {p.usage && progress !== 0 && <circle cx="12" cy="12" r="8" fill="none" stroke="currentColor" strokeWidth="2.4" pathLength="100"
                    strokeDasharray={progress === undefined ? '3 5' : `${progress} 100`} strokeLinecap="round"
                    transform="rotate(-90 12 12)" className="text-foreground/80" />}
                </svg>
              </span>
            </TooltipTrigger>
            <TooltipContent showArrow={false} side="top" sideOffset={8} className="flex-col gap-1 rounded-2xl border border-white/10 bg-[#2f2f2f] px-4 py-2.5 text-center text-ui text-white shadow-float">
              <span className="opacity-75">{t('chat.contextWindow')}</span>
              {remaining && <strong className="font-medium tabular-nums">{remaining}</strong>}
              <span className="tabular-nums">{p.usage?.limit
                ? t('chat.contextBudget', { used: formatTokenCount(p.usage.used, i18n.language, false), limit: formatTokenCount(p.usage.limit, i18n.language, false) })
                : p.usage ? t('chat.tokensUsed', { used: formatTokenCount(p.usage.used, i18n.language, false) }) : usageLabel}</span>
            </TooltipContent>
          </Tooltip>
        </TooltipProvider>
        <Popover.Root open={modelOpen} onOpenChange={open => {
          if (!open && editingModel.current) {
            commitProfile(p.profile)
          }
          setModelOpen(open)
        }}>
          <Popover.Trigger asChild>
            <Button type="button" size="sm" variant="ghost" className="max-w-60 gap-1 rounded-full px-1.5 text-ui font-medium" disabled={p.busy || checkingHost} aria-label={t('chat.model')}>
              <span className="truncate">{modelLabel(p.profile.model) || t('chat.chooseModel')}</span>
              {p.profile.model && p.profile.effort && <span className="text-muted-foreground">{effortLabel(p.profile.effort)}</span>}
            </Button>
          </Popover.Trigger>
          <Popover.Portal>
            <Popover.Content side="top" align="end" sideOffset={10} collisionPadding={12}
              className="z-50 w-64 space-y-2.5 rounded-2xl border bg-popover p-3 shadow-float">
              {unavailable && <p role="alert" className="text-xs text-destructive">{unavailable}</p>}
              <div className="grid gap-1 text-xs font-medium">{t('chat.tool')}
                <Select value={p.profile.host} onValueChange={host => commitProfile({ host, model: '', effort: '' })}>
                  <SelectTrigger aria-label={t('chat.tool')} className="w-full rounded-xl">
                    <SelectValue placeholder={t('chat.chooseTool')} />
                  </SelectTrigger>
                  <SelectContent position="popper" className="border bg-popover">
                    {p.tools.map(tool => <SelectItem key={tool.id} value={tool.id} disabled={!tool.available}>
                      {tool.name}{!tool.available ? ' · ' + t('chat.unavailable') : ''}
                    </SelectItem>)}
                  </SelectContent>
                </Select>
              </div>
              <label className="grid gap-1 text-xs font-medium">{t('chat.model')}
                <input className={cn(field, 'disabled:opacity-50')} value={p.profile.model} placeholder={t('chat.chooseModel')} disabled={!toolAvailable}
                  onChange={event => {
                    editingModel.current = true
                    p.setProfile({ ...p.profile, model: event.target.value, effort: '' }, true)
                  }} />
              </label>
              {p.models.length > 0 && <div className="max-h-36 overflow-y-auto rounded-lg border p-1">
                {p.models.map(model => <button key={model.id} type="button" title={model.id}
                  aria-pressed={p.profile.model===model.id} className={cn('block w-full truncate rounded-md px-2 py-1.5 text-left text-ui hover:bg-secondary', p.profile.model===model.id && 'bg-secondary')}
                  onClick={()=>commitProfile({...p.profile,model:model.id,effort:''})}>{modelLabel(model.id)}</button>)}
              </div>}
              {p.efforts.length > 0 && <div className="grid gap-1 text-xs font-medium">{t('chat.effort')}
                <Select value={p.profile.effort || 'default'} disabled={!p.profile.model.trim()}
                  onValueChange={effort => commitProfile({ ...p.profile, effort: effort === 'default' ? '' : effort })}>
                  <SelectTrigger aria-label={t('chat.effort')} className="w-full rounded-xl"><SelectValue /></SelectTrigger>
                  <SelectContent position="popper" className="border bg-popover">
                    <SelectItem value="default">{t('chat.effortDefault')}</SelectItem>
                    {p.efforts.map(effort => <SelectItem key={effort} value={effort}>{effortLabel(effort)}</SelectItem>)}
                  </SelectContent>
                </Select>
              </div>}
            </Popover.Content>
          </Popover.Portal>
        </Popover.Root>
        {p.busy && <Button size="icon" variant="secondary" type="button" className="size-9 rounded-full" aria-label={t('chat.stop')} onClick={p.stop}><SquareIcon /></Button>}
        <Button size={p.busy ? 'sm' : 'icon'} type="submit"
          className={cn('h-9 rounded-full bg-[#1677ff] text-white hover:bg-[#0067f5] disabled:bg-[#549bff] disabled:opacity-100', !p.busy && 'w-9')}
          aria-label={t(p.busy ? 'chat.steer' : 'chat.send')} disabled={checkingHost || !hasInput() || (p.busy && !p.canSend)}>
          {p.busy ? t('chat.steer') : <ArrowUpIcon />}
        </Button>
      </div>
    </div>
  </form>
}
