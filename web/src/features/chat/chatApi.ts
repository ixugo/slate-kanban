import type { DispatchHost, DispatchModel, DispatchProfile } from '@/features/agents/useDispatchSettings'

export interface ChatHost extends DispatchHost {}
export type { DispatchModel, DispatchProfile }
export interface ChatHistoryItem {
  id: string
  host: string
  native_id: string
  title: string
  directory?: string
  updated: string
  resumable: boolean
  task_key?:string
  task_phase?:string
}
export interface ChatMessage { role: 'user' | 'assistant'; text: string }
export interface ChatHistoryPage { items: ChatHistoryItem[]; more: boolean }
export interface ChatMessagesPage { item: ChatHistoryItem; messages: ChatMessage[]; more: boolean }
export interface ChatTurnResult { id: string; native_id: string; reply: string }

async function request<T>(bridge: string, params: Record<string, string>, signal?: AbortSignal, body?: object) {
  const url = new URL(bridge, window.location.origin)
  Object.entries(params).forEach(([k,v]) => url.searchParams.set(k,v))
  const response = await fetch(url, {
    headers: { 'X-Slate-Desktop': 'chat', 'Content-Type': 'application/json' },
    method: body ? 'POST' : 'GET', body: body ? JSON.stringify(body) : undefined, signal,
  })
  if (!response.ok) throw new Error((await response.text()).slice(0, 500) || response.statusText)
  return response.json() as Promise<T>
}
export const chatHosts = (bridge: string, signal?: AbortSignal) => request<ChatHost[]>(bridge, { action: 'hosts' }, signal)
export const chatModels = (bridge: string, host: string, signal?: AbortSignal) => request<DispatchModel[]>(bridge,{action:'models',host},signal)
export const chatHistory = (bridge: string, host: string, search: string, offset: number, signal?: AbortSignal, directory='', refresh=false) =>
  request<ChatHistoryPage>(bridge, { action: 'history', host, search, offset: String(offset), directory, refresh:refresh?'1':'0' }, signal)
export const chatMessages = (bridge: string, id: string, offset: number, signal?: AbortSignal) =>
  request<ChatMessagesPage>(bridge, { action: 'messages', id, offset: String(offset) }, signal)
export const chatTurn = (bridge: string, profile: DispatchProfile, source_id: string, directory: string, prompt: string, signal?: AbortSignal) =>
  request<ChatTurnResult>(bridge, {}, signal, {profile,source_id,directory,prompt})
export interface DispatchMetric {
  board_id:number; card_id:number; phase:string; host:string; model:string; state:string; outcome?:string; started_at:string; duration_ms:number
}
export const chatTaskSessions = (bridge:string,boardId:number,cardId:number,signal?:AbortSignal) =>
  request<ChatHistoryItem[]>(bridge,{action:'task_sessions',board_id:String(boardId),card_id:String(cardId)},signal)
export const chatMetrics = (bridge:string,signal?:AbortSignal) => request<DispatchMetric[]>(bridge,{action:'metrics'},signal)

export interface ChatExportSources { chatgpt: string; claude_web: string }
export interface ChatSourceSettings { selected: ChatExportSources; automatic: Record<'chatgpt'|'claude-web', string[]> }
export const chatSourceSettings = (bridge: string, signal?: AbortSignal) =>
  request<ChatSourceSettings>(bridge, { action: 'sources' }, signal)
export const saveChatSources = (bridge: string, sources: ChatExportSources) =>
  request<ChatSourceSettings>(bridge, { action: 'sources' }, undefined, sources)
