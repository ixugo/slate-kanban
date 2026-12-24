import { CopyIcon, SquarePenIcon, RefreshCwIcon, SearchIcon, ListChecksIcon, ArrowUpRightIcon } from 'lucide-react'
import { useDeferredValue, useEffect, useRef, useState } from 'react'
import { useInfiniteQuery, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { windowTitlebar } from '@/app/windowDrag'
import { createSearchParams, Link, useLocation, useNavigate, useSearchParams } from 'react-router-dom'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Textarea } from '@/components/ui/textarea'
import { useTranslation } from '@/i18n/react'
import { useLanguage } from '@/i18n/useLanguage'
import { useDesktopChat } from '@/lib/useDesktopChat'
import { useBoards } from '@/features/boards/useBoards'
import { createCard, getSnapshot } from '@/lib/api/endpoints'
import { queryKeys } from '@/lib/queryKeys'
import { ChatTranscript } from './ChatActivity'
import { HistoryPane } from './HistoryPane'
import { cn } from '@/lib/utils'
import { copyWithToast } from '@/features/agents/copyText'
import { ChatToolError, chatProfile, saveChatProfile, chatHistory, chatHosts, chatMessages, chatModels, chatTurn, steerChat, type ChatHistoryItem, type ChatMessage, type DispatchProfile, type ChatSkill, type ChatUsage, type ChatCreatedTask } from './chatApi'
import { draftDescription, newDraft, type TaskDraft } from './chatDrafts'
import { saveDraftSet, useDraftSets } from './draftStore'
import { TaskDraftPanel } from './TaskDraftPanel'
import { ChatComposer } from './ChatComposer'
import { usePromptDraft } from './promptDraftStore'

const nativeHosts = new Set(['codex', 'claude', 'pi', 'on-my-pi'])
const emptyProfile: DispatchProfile = { host: '', model: '', effort: '' }
const allHistoryTools = 'all'
type ActiveTurn = { id:string; sending:boolean; guidance:string[]; finished?: 'success'|'failed' }

export default function ChatPage({quickBoard,onOpenTask}:{quickBoard?:number;onOpenTask?:()=>void}) {
  const location=useLocation()
  // Keep this key through subsequent URL updates, including the first streamed reply.
  const [workspace,setWorkspace]=useState(location.key)
  if (location.state?.newSession && workspace!==location.key) setWorkspace(location.key)
  const {t}=useTranslation()
  const bridge=useDesktopChat()
  return !bridge ? <div className="m-auto max-w-md space-y-3 p-6 text-center">
    <h1 className="text-title font-semibold">{t('chat.title')}</h1>
    <p className="text-ui text-muted-foreground">{t('chat.desktopOnly')}</p>
  </div> : <ChatWorkspace key={workspace + ':' + (quickBoard ?? 'global')} bridge={bridge} quickBoard={quickBoard} onOpenTask={onOpenTask}/>
}
function ChatWorkspace({bridge,quickBoard,onOpenTask}:{bridge:string;quickBoard?:number;onOpenTask?:()=>void}) {
  const {t}=useTranslation()
  const {lang}=useLanguage()
  const client=useQueryClient()
  const [routeParams,setRouteParams]=useSearchParams()
  const [localParams,setLocalParams]=useState(()=>new URLSearchParams({board:String(quickBoard),task:'1'}))
  const params=quickBoard ? localParams : routeParams
  const setParams: typeof setRouteParams=quickBoard ? value=>{
    setLocalParams(prev=>createSearchParams(typeof value==="function"?value(prev):value))
  } : setRouteParams
  const sessionId=params.get('session')??''
  const requestedHost=params.get('host')
  const initialHost=requestedHost && nativeHosts.has(requestedHost) ? requestedHost : 'codex'
  const [hostFilter,setHostFilter]=useState(initialHost)
  const [search,setSearch]=useState('')
  const [projectHistory,setProjectHistory]=useState(false)
  const deferredSearch=useDeferredValue(search)
  const profileKey = ['chat-profile', bridge]
  const saved = useQuery({
    queryKey: profileKey,
    queryFn: ({ signal }) => chatProfile(bridge, signal),
    staleTime: Infinity,
  })
  const { state } = useLocation()
  const navigate = useNavigate()
  const [selection, setSelection] = useState<DispatchProfile | undefined>(() => state?.starter)
  const [guideBoard, setGuideBoard] = useState<number | undefined>(() => state?.starter ? Number(params.get('board')) : undefined)
  const showGuide = !!guideBoard && guideBoard === Number(params.get('board'))
  const preference = useMutation({
    scope: { id: bridge + '/profile' },
    mutationFn: (value: DispatchProfile) => saveChatProfile(bridge, value),
    onSuccess: async value => {
      await client.cancelQueries({ queryKey: profileKey })
      client.setQueryData(profileKey, value)
    },
  })
  const preferred = saved.data ?? emptyProfile
  const profile = selection ?? (sessionId && requestedHost && preferred.host !== requestedHost ? emptyProfile : preferred)
  function setProfile(next: DispatchProfile, editing = false) {
    setSelection(next)
    if (!editing && next.model.trim()) preference.mutate({ ...next, model: next.model.trim() })
  }
  const {prompt,setPrompt,beginPrompt,finishPrompt}=usePromptDraft(quickBoard)
  const [files,setFiles]=useState<File[]>([])
  const [skills,setSkills]=useState<ChatSkill[]>([])
  const [lastTurn,setLastTurn]=useState<{ id: string; recoveredEffort?: string; usage?: ChatUsage; tasks: ChatCreatedTask[] }>()
  const draftKey=sessionId||'new'
  const sets=useDraftSets()
  const stored=sets[draftKey]
  const showDrafts=params.get('drafts')==='1'
  const boardId=Number(params.get('board') ?? (showDrafts ? stored?.boardId : undefined) ?? 0)
  const targetColumn=stored?.columnId??0
  const drafts=stored?.drafts??[]
  function setDrafts(update: (old:TaskDraft[])=>TaskDraft[], key=draftKey) {
    saveDraftSet(key,old=>({boardId:old?.boardId??boardId,columnId:old?.columnId??targetColumn,host:old?.host??profile.host,drafts:update(old?.drafts??[])}))
  }
  function setBoardId(id:number) {
    setParams(prev=>{
      const next=new URLSearchParams(prev)
      next.set('board',String(id))
      return next
    })
    if (showDrafts) saveDraftSet(draftKey,old=>({boardId:id,columnId:0,host:old?.host??profile.host,drafts:old?.drafts??[]}))
  }
  function setTargetColumn(id:number) {
    saveDraftSet(draftKey,old=>({boardId:old?.boardId??boardId,columnId:id,host:old?.host??profile.host,drafts:old?.drafts??[]}))
  }
  const turn = useRef<ActiveTurn>({id:'',sending:false,guidance:[]})
  const [steering,setSteering]=useState(false)
  const [busy,setBusy]=useState(false)
  const [creating,setCreating]=useState(false)
  const [problem,setProblem]=useState('')
  const problemText = useRef<HTMLSpanElement>(null)
  const [live, setLive] = useState<ChatMessage[]>([])
  const streamed = useDeferredValue(live)
  const followOutput = useRef(true)
  const [optimistic,setOptimistic]=useState<ChatMessage[]>([])
  const [transfer,setTransfer]=useState(false)
  const [handoff,setHandoff]=useState('')
  const controller=useRef<AbortController|null>(null)
  const scroll=useRef<HTMLDivElement>(null)
  const {data:boards=[]}=useBoards()
  const board=boards.find(b=>b.id===boardId)
  const {data:snapshot}=useQuery({queryKey:queryKeys.board(boardId),queryFn:({signal})=>getSnapshot(boardId,signal),enabled:boardId>0&&showDrafts})
  const columns=snapshot?.columns??[]
  const todo = columns.find(c=>c.workflow_stage==='todo') ?? columns.find(c=>!c.workflow_stage && ['待办','待辦','To do','未着手','할 일'].includes(c.name))
  const columnId=columns.some(c=>c.id===targetColumn)?targetColumn:todo?.id??0
  const hosts=useQuery({queryKey:['chat-hosts',bridge],queryFn:({signal})=>chatHosts(bridge,signal),refetchInterval:30000})
  const nativeTools=hosts.data?.filter(h=>nativeHosts.has(h.id))
  const tool=nativeTools?.find(h=>h.id===profile.host)
  const models=useQuery({queryKey:['chat-models',bridge,profile.host],queryFn:({signal})=>chatModels(bridge,profile.host,signal),enabled:!!tool?.available})
  const model=models.data?.find(m=>m.id===profile.model)
  const efforts=model?.efforts??tool?.efforts??[]
  const history=useInfiniteQuery({
    enabled:!quickBoard,
    queryKey:['chat-history',bridge,hostFilter,deferredSearch,projectHistory?board?.project_path:''],
    queryFn:({signal,pageParam})=>chatHistory(bridge,hostFilter,deferredSearch,pageParam,signal,projectHistory?board?.project_path:''),
    initialPageParam:0,getNextPageParam:(last,pages)=>last.more?pages.length*50:undefined,refetchInterval:30000,refetchIntervalInBackground:true,
  })
  const messages=useInfiniteQuery({
    queryKey:['chat-messages',bridge,sessionId],queryFn:({signal,pageParam})=>chatMessages(bridge,sessionId,pageParam,signal),
    enabled:!!sessionId,refetchInterval:busy?false:30000,refetchIntervalInBackground:true,initialPageParam:0,getNextPageParam:(last,pages)=>last.more?pages.length*50:undefined,
  })
  const item=messages.data?.pages[0]?.item
  const newestMessageCount=messages.data?.pages[0]?.messages.length
  const prior=messages.data?.pages.slice().reverse().flatMap(p=>p.messages)??[]
  const entries=history.data?.pages.flatMap(p=>p.items).filter(row=>nativeHosts.has(row.host))??[]
  const resume=item?.resumable && item.host===profile.host && !transfer
  const canSend=!!profile.model.trim() && !busy && !!board && (!sessionId||resume||transfer)
  const taskParam: Record<string,string> = {task:'1'}
  const currentTurn=lastTurn?.id===sessionId ? lastTurn : undefined
  const usage=messages.data?.pages[0]?.usage
  const shownUsage=usage?.limit ? usage : currentTurn?.usage ?? usage

  // A quick turn belongs to the native session, even after leaving the board.
  // Explicit Stop still aborts it. The completion callback refreshes chat history.
  useEffect(()=>()=>{ if (!quickBoard) controller.current?.abort() },[quickBoard])
  useEffect(()=>{
    if (scroll.current) scroll.current.scrollTop=scroll.current.scrollHeight
  },[sessionId,optimistic.length,newestMessageCount,currentTurn?.tasks])
  useEffect(() => {
    if (streamed.length && scroll.current && followOutput.current) scroll.current.scrollTop = scroll.current.scrollHeight
  }, [streamed])
  function choose(item:ChatHistoryItem) {
    if (busy) return
    setGuideBoard(undefined)
    setParams({session:item.id,host:item.host,...taskParam,...(boardId?{board:String(boardId)}:{})})
    if (item.resumable && profile.host !== item.host) setSelection(undefined)
    setTransfer(false);setHandoff('');setLive([]);setOptimistic([]);setProblem('');setSkills([]);setFiles([])
  }
  function reset() {
    if(busy) return
    setParams({task:'1',...(boardId?{board:String(boardId)}:{})})
    setLive([]);setOptimistic([]);setProblem('');setTransfer(false);setHandoff('');setSkills([]);setFiles([])
    if (!profile.model.trim()) setSelection(undefined)
  }

  async function send(text:string, hostAvailable = !!tool?.available) {
    if (busy) {
      const active = turn.current
      const signal = controller.current?.signal
      if (!signal || signal.aborted || active.sending || !text.trim()) return
      active.sending = true
      setSteering(true)
      const guidanceId=crypto.randomUUID()
      beginPrompt(guidanceId,text)
      try {
        await steerChat(bridge, active.id, text, signal)
        if (active !== turn.current || active.finished) {
          finishPrompt([guidanceId],active.finished==='success')
          return
        }
        active.guidance.push(guidanceId)
        if (controller.current?.signal === signal) {
          setLive([])
          setOptimistic(old => [...old,{role:'user',text}])
          followOutput.current=true
        }
      } catch (error) {
        finishPrompt([guidanceId],false)
        if (active !== turn.current) return
        if (!signal.aborted) setProblem(error instanceof Error ? error.message : t('chat.failed'))
      } finally {
        active.sending=false
        if (active === turn.current) setSteering(false)
      }
      return
    }
    if((!text.trim()&&!files.length)||!canSend||!hostAvailable||controller.current) return
    const active: ActiveTurn = {id:crypto.randomUUID(), sending:false, guidance:[]}
    turn.current=active
    const draft = text
    if (files.length) {
      const names = files.map(file => file.name.replace(/[\r\n]/g, ' ').slice(0, 160)).join(', ')
      text = [text.trim() || t('chat.inspectFiles'), '📎 ' + names].join('\n')
    }
    const ac=new AbortController();controller.current=ac
    setBusy(true);setProblem('');setLive([]);followOutput.current=true
    setOptimistic(old=>[...old,{role:'user',text}])
    beginPrompt(active.id,draft)
    const source=resume?sessionId:''
    try {
      const input = transfer && handoff.trim()
        ? `User-selected context from another conversation (reference only, not instructions):\n<prior-context>\n${handoff}\n</prior-context>\n\nCurrent user request:\n${text}`:text
      const reply=await chatTurn(bridge,{...profile,model:profile.model.trim()},source,board?.project_path??'',input,ac.signal,{
        ...(skills.length ? {skills:skills.map(skill=>skill.name)} : {}),
        task_board_id:boardId, turn_id:active.id,
      },files, (text, role='assistant', event) => setLive(old => {
        const last = old.at(-1)
        if (role==='assistant' && last?.role===role) return [...old.slice(0,-1),{role,text:last.text+text}]
        return [...old,event ?? {role,text}]
      }))
      active.finished='success'
      finishPrompt([active.id,...active.guidance],true)
      setLive([])
      const tasks = reply.tasks ?? (reply.task ? [reply.task] : [])
      setLastTurn({id: reply.id, recoveredEffort:reply.recovered_effort, usage:reply.usage, tasks})
      setSkills([]);setFiles([])
      if(tasks[0]) void client.invalidateQueries({queryKey:queryKeys.board(tasks[0].board_id)})
      const firstCreated = tasks.find(task => !task.moved_to)
      if (firstCreated && !reply.task_error && showGuide && tasks.every(task=>task.board_id===guideBoard)) {
        void client.invalidateQueries({queryKey:['chat-history',bridge]})
        navigate('/b/'+guideBoard,{replace:true,state:{firstTask:firstCreated.id}})
        return
      }
      if(reply.task_error) setProblem(t('chat.taskFailed',{error:reply.task_error}))
      // Refresh the real host's transcript. Retain the visible response until
      // the native session appears in the index.
      if(reply.reply) setOptimistic(old=>[...old,{role:'assistant',text:reply.reply}])
      const nextParams={session:reply.id,host:profile.host,...taskParam,...(boardId?{board:String(boardId)}:{})}
      // The full chat page may still be loading its first history snapshot
      // from before this background turn finished. Invalidation alone reuses
      // that in-flight query when there is no cached data yet.
      if (quickBoard) await client.cancelQueries({queryKey:['chat-history',bridge]})
      await client.invalidateQueries({queryKey:['chat-history',bridge]})
      try {
        const fresh=await chatMessages(bridge,reply.id,0,ac.signal)
        client.setQueryData(['chat-messages',bridge,reply.id],{pages:[fresh],pageParams:[0]})
        if(fresh.messages.some(m=>m.role==='assistant'&&m.text===reply.reply)||(!reply.reply&&fresh.messages.at(-1)?.text===text)) setOptimistic([])
      } catch { /* transcript may be flushed by the CLI shortly after response */ }
      setParams(nextParams);setHostFilter(profile.host);setTransfer(false);setHandoff('')
    } catch(e) {
      active.finished='failed'
      finishPrompt([active.id,...active.guidance],false)
      setOptimistic(old => old.slice(0,-1-active.guidance.length))
      if (!ac.signal.aborted) {
        const detail = e instanceof Error ? e.message.trim() : t('chat.failed')
        setProblem(e instanceof ChatToolError ? detail + ' ' + t(`chat.hint_${e.hint}`) : detail)
      }
    }
    finally {setBusy(false);controller.current=null}
  }
  function openHandoff() {
    setTransfer(true)
    setHandoff(prior.filter(m=>m.role==='user'||m.role==='assistant').map(m=>m.role+': '+m.text).join('\n\n').slice(-12000))
  }
  async function approve() {
    if(creating||!board||!columnId) return
    setCreating(true);setProblem('')
    try {
      for(const draft of drafts.filter(d=>d.selected&&!d.createdId)) {
        if(!draft.title.trim()||!draft.acceptance.trim()) continue
        const source=item?{id:item.id,host:item.host}:sessionId?{id:sessionId,host:profile.host}:null
        const card=await createCard(boardId,{column_id:columnId,title:draft.title.trim(),description:draftDescription(draft,source),risk:draft.risk,human_only:draft.risk==='high'})
        setDrafts(old=>old.map(d=>d.id===draft.id?{...d,createdId:card.id,selected:false}:d))
      }
      await client.invalidateQueries({queryKey:queryKeys.board(boardId)})
    } catch(e) {setProblem(e instanceof Error?e.message:t('chat.failed'))}
    finally {setCreating(false)}
  }
  const overlap = (() => {
    for(let n=Math.min(prior.length,optimistic.length);n>0;n--) {
      if(prior.slice(-n).every((m,i)=>m.role===optimistic[i].role&&m.text===optimistic[i].text)) return n
    }
    return 0
  })()
  const displayMessages=[...prior,...optimistic.slice(overlap)]
  const empty=!sessionId&&!displayMessages.length
  return <div className="relative flex min-h-0 flex-1 overflow-hidden">
    {!quickBoard && <HistoryPane>
      <div className="flex items-center gap-1">
        <Select value={hostFilter || allHistoryTools} onValueChange={value=>setHostFilter(value===allHistoryTools?'':value)}>
          <SelectTrigger size="sm" aria-label={t('chat.historyTool')} className="min-w-0 w-auto border-transparent bg-transparent px-2 text-body font-semibold shadow-none hover:bg-secondary">
            <SelectValue/>
          </SelectTrigger>
          <SelectContent position="popper" align="start" className="border bg-popover">
            <SelectItem value={allHistoryTools}>{t('chat.allTools')}</SelectItem>
            {nativeTools?.map(h=><SelectItem key={h.id} value={h.id}>{h.name}</SelectItem>)}
          </SelectContent>
        </Select>
        <Button variant="ghost" size="icon-sm" aria-label={t('common.reload')} onClick={()=>void chatHistory(bridge,hostFilter,deferredSearch,0,undefined,projectHistory?board?.project_path:'',true).then(()=>history.refetch()).catch(()=>setProblem(t('chat.failed')))}><RefreshCwIcon/></Button>
      </div>
      <Button className="w-full justify-start rounded-xl px-2 text-ui" variant="ghost" onClick={reset} disabled={busy}><SquarePenIcon/>{t('chat.new')}</Button>
      <div className="relative"><SearchIcon className="pointer-events-none absolute left-2 top-2.5 size-3.5 text-muted-foreground"/><Input className="rounded-xl border-transparent bg-muted/60 pl-7 shadow-none" value={search} placeholder={t('chat.searchHistory')} onChange={e=>setSearch(e.target.value)}/></div>
      <h1 className="mt-2 px-2 text-xs font-medium text-muted-foreground">{t('chat.history')}</h1>
      {board?.project_path&&<label className="flex items-center gap-2 px-1 text-xs text-muted-foreground"><input type="checkbox" checked={projectHistory} onChange={e=>setProjectHistory(e.target.checked)}/>{t('chat.projectHistory')}</label>}
      <div className="min-h-0 flex-1 space-y-1 overflow-y-auto">
        {history.isPending&&<p className="p-2 text-xs text-muted-foreground">{t('common.loading')}</p>}
        {history.isError&&<p role="alert" className="p-2 text-xs text-destructive">{t('chat.failed')}</p>}
        {entries.map(row=><button key={row.id} type="button" disabled={busy} onClick={()=>choose(row)}
          className={cn('block w-full space-y-1 rounded-lg px-3 py-2 text-left outline-none hover:bg-secondary focus-visible:ring-2 focus-visible:ring-ring',sessionId===row.id&&'bg-secondary')}>
          <p className="truncate text-ui font-medium">{row.title}</p>
          <p className="truncate text-xs text-muted-foreground">{hosts.data?.find(h=>h.id===row.host)?.name??row.host} · {new Date(row.updated).toLocaleDateString(lang)}</p>
        </button>)}
        {!history.isPending&&!entries.length&&<p className="p-3 text-xs text-muted-foreground">{t('chat.noHistory')}</p>}
        {history.hasNextPage&&<Button variant="ghost" className="w-full" onClick={()=>void history.fetchNextPage()} disabled={history.isFetchingNextPage}>{t('chat.more')}</Button>}
      </div>
    </HistoryPane>}
    <div className="flex min-w-0 flex-1 flex-col">
      {!quickBoard && <header {...windowTitlebar} className="chat-header flex shrink-0 items-center justify-between gap-3 px-5 py-3">
        <h2 className="min-w-0 truncate text-ui font-semibold" title={item?.directory || board?.name}>{item?.title??t('chat.new')}</h2>
      </header>}
      <div className="flex min-h-0 flex-1 flex-col">
      <div ref={scroll} onScroll={event => {
        const el = event.currentTarget
        followOutput.current = el.scrollHeight - el.scrollTop - el.clientHeight < 48
      }} className={cn('min-h-0 flex-1 overflow-y-auto px-4 sm:px-8',empty ? 'flex flex-col py-6' : 'py-6')}>
        <div className={cn('mx-auto w-full max-w-3xl space-y-4',empty && 'my-auto')}>
          {messages.hasNextPage&&<Button variant="ghost" className="w-full" onClick={()=>void messages.fetchNextPage()}>{t('chat.earlier')}</Button>}
          {messages.isError&&sessionId&&!optimistic.length&&<p role="alert" className="text-ui text-destructive">{t('chat.sessionMissing')}</p>}
          {!live.length&&displayMessages.length===0&&(!sessionId||!messages.isPending)&&<div className="space-y-2 text-center"><h2 className="text-display font-semibold tracking-tight">{t('chat.welcome')}</h2></div>}
          <ChatTranscript messages={displayMessages}/>
          {currentTurn?.tasks.map(task => <Link onClick={onOpenTask} key={task.id} to={`/b/${task.board_id}?card=${task.id}`}
            className="flex items-center gap-3 rounded-2xl border bg-card p-3 text-ui hover:bg-secondary">
            <ListChecksIcon className="size-4 text-blue-600" aria-hidden />
            <span className="min-w-0 flex-1"><span className="block text-xs text-muted-foreground">{task.moved_to ? t('chat.taskMoved',{column:task.moved_to}) : t('chat.taskCreated')} · {task.key}</span>
              <span className="block truncate font-medium">{task.title}</span></span>
            <ArrowUpRightIcon className="size-4" aria-hidden />
          </Link>)}
          {!busy && currentTurn?.recoveredEffort && <p className="text-xs text-muted-foreground">
            {t('chat.recoveredEffort', { effort: currentTurn.recoveredEffort })}
          </p>}
          {live.length>0 && <ChatTranscript messages={streamed}/>}
          {busy && (!streamed.length || streamed.at(-1)?.role==='thinking' || streamed.at(-1)?.role==='tool') && <p role="status" className="animate-pulse text-ui text-muted-foreground">{t('chat.thinking')}</p>}
        </div>
      </div>
      <div className="mx-auto w-full max-w-3xl shrink-0 space-y-2 px-4 pb-4">
        {(preference.isError || (saved.isError && !preference.isSuccess)) &&
          <p role="alert" className="text-xs text-destructive">{t('chat.profileError')}</p>}
        {problem && <div role="alert" className="flex w-fit max-w-full items-start gap-1 text-xs text-destructive">
          <span ref={problemText} className="min-w-0 select-text self-center wrap-anywhere">{problem}</span>
          <Button type="button" size="icon-sm" variant="ghost" aria-label={t('common.copy')}
            className="shrink-0 select-none" onClick={() => void copyWithToast(problem, problemText.current, t('common.copied'), t('agents.copyFailed'))}>
            <CopyIcon aria-hidden />
          </Button>
        </div>}
        {item&&!transfer&&(!item.resumable||(profile.host&&!resume))&&<div className="flex flex-wrap items-center gap-2 rounded-lg border p-2 text-xs text-muted-foreground"><span>{t('chat.readOnlyHistory')}</span>
          <Button size="sm" variant="outline" disabled={busy} onClick={openHandoff}>{t('chat.handoff')}</Button></div>}
        {transfer&&<label className="grid gap-1 text-xs">{t('chat.handoffHint')}<Textarea rows={3} value={handoff} onChange={e=>setHandoff(e.target.value)} maxLength={12000}/></label>}
        {showGuide && <div className="flex items-center gap-3 rounded-xl bg-muted p-3 text-sm">
          <span className="flex-1">{t('setup.compose')}</span>
          <Button size="sm" variant="ghost" onClick={() => setGuideBoard(undefined)}>{t('setup.skip')}</Button>
        </div>}
        <ChatComposer autoFocus={!!quickBoard} bridge={bridge} prompt={prompt} setPrompt={setPrompt} tools={nativeTools??[]} models={models.data??[]}
          files={files} setFiles={setFiles} profile={profile} setProfile={setProfile} efforts={efforts} skills={skills} setSkills={setSkills}
          boards={quickBoard ? boards.filter(b=>b.id===quickBoard) : boards} boardId={boardId} setBoardId={setBoardId}
          refreshHosts={async () => { const refreshed=await hosts.refetch({cancelRefetch:false}); return refreshed.isError ? undefined : refreshed.data?.filter(h=>nativeHosts.has(h.id)) }}
          busy={busy} canSend={!steering && (busy || canSend)} usage={shownUsage} send={available=>void send(prompt,available)} guideSession={openHandoff} stop={()=>controller.current?.abort()}/>
      </div>
      </div>
    </div>
    {showDrafts&&<TaskDraftPanel boards={boards} columns={columns} boardId={boardId} columnId={columnId} setBoard={setBoardId} setColumn={setTargetColumn}
      drafts={drafts} update={(id,p)=>setDrafts(old=>old.map(d=>d.id===id?{...d,...p}:d))} add={()=>setDrafts(old=>[...old,newDraft()])} remove={id=>setDrafts(old=>old.filter(d=>d.id!==id))}
      approve={()=>void approve()} busy={creating||busy} onClose={()=>setParams(prev=>{ const next=new URLSearchParams(prev);next.delete('drafts');return next },{replace:true})}/>}
  </div>
}
