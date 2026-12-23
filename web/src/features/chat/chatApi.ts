import { attachmentBody } from './chatAttachments'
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
export interface ChatMessage { sequence?: number; failed?: boolean; call_id?: string; tool?: string; exit_code?: number; role: 'user' | 'assistant' | 'tool' | 'thinking' | 'progress' | 'error'; text: string }
export interface ChatHistoryPage { items: ChatHistoryItem[]; more: boolean }
export interface ChatUsage { used: number; limit?: number }
export interface ChatSkill { name: string; description?: string; source: 'agents' | 'claude' | 'codex' }
export interface ChatCreatedTask { moved_to?: string; id: number; key: string; title: string; board_id: number }
export interface ChatMessagesPage { item: ChatHistoryItem; messages: ChatMessage[]; more: boolean; usage?: ChatUsage }
export interface ChatTurnResult { recovered_effort?: string; id: string; native_id: string; reply: string; usage?: ChatUsage; tasks?: ChatCreatedTask[]; task?: ChatCreatedTask; task_error?: string }

const hints = ['auth', 'quota', 'model', 'network', 'cli'] as const
export class ChatToolError extends Error {
  readonly hint: typeof hints[number]
  constructor(message: string, hint: string) {
    super(message)
    this.hint = hints.find(key => key === hint) ?? 'cli'
  }
}

async function readTurnStream<T>(body: ReadableStream<Uint8Array>, output: (text: string, role?: ChatMessage['role'], event?: ChatMessage) => void): Promise<T> {
  const reader = body.getReader()
  const decoder = new TextDecoder()
  let pending = ''
  try {
    for (;;) {
      const { value, done } = await reader.read()
      pending += decoder.decode(value, { stream: !done })
      const lines = pending.split('\n')
      pending = done ? '' : lines.pop()!
      for (const line of lines) {
        if (!line) continue
        const entry = JSON.parse(line)
        if (typeof entry === 'string') output(entry)
        else if (entry.role === 'tool' || entry.role === 'thinking' || entry.role === 'progress') output(entry.text, entry.role, entry)
        else if (entry.detail) {
          if (entry.hint) throw new ChatToolError(entry.detail, entry.hint)
          throw new Error(entry.detail)
        } else if (entry.id) return entry as T
      }
      if (done) throw new Error('Connection closed before the tool completed.')
    }
  } finally {
    reader.releaseLock()
  }
}

async function request<T>(bridge: string, params: Record<string, string>, signal?: AbortSignal, body?: object, method = body ? 'POST' : 'GET', output?: (text: string, role?: ChatMessage['role'], event?: ChatMessage) => void) {
  const url = new URL(bridge, window.location.origin)
  Object.entries(params).forEach(([k,v]) => url.searchParams.set(k,v))
  const response = await fetch(url, {
    headers: { 'X-Slate-Desktop': 'chat', ...(output ? { Accept: 'application/x-ndjson' } : {}), ...(body instanceof FormData ? {} : { 'Content-Type': 'application/json' }) },
    method, body: body instanceof FormData ? body : JSON.stringify(body), signal,
  })
  if (!response.ok) {
    const raw = (await response.text()).trim()
    if (response.status === 422 && raw.startsWith('{')) {
      const data = JSON.parse(raw) as { detail?: string; hint?: string }
      if (data.detail) throw new ChatToolError(data.detail.trim(), data.hint ?? 'cli')
    }
    throw new Error(raw.slice(0, 500).trim() || response.statusText)
  }
  if (output && response.body && response.headers.get('Content-Type')?.includes('application/x-ndjson')) {
    return readTurnStream<T>(response.body, output)
  }
  return response.json() as Promise<T>
}
export const chatProfile = (bridge: string, signal?: AbortSignal) =>
  request<DispatchProfile>(bridge, { action: 'profile' }, signal)
export const saveChatProfile = (bridge: string, profile: DispatchProfile) =>
  request<DispatchProfile>(bridge, { action: 'profile' }, undefined, profile, 'PUT')
export const chatSkills = (bridge: string, signal?: AbortSignal) => request<ChatSkill[]>(bridge, { action: 'skills' }, signal)
export const chatHosts = (bridge: string, signal?: AbortSignal) => request<ChatHost[]>(bridge, { action: 'hosts' }, signal)
export const chatModels = (bridge: string, host: string, signal?: AbortSignal) => request<DispatchModel[]>(bridge,{action:'models',host},signal)
export const chatHistory = (bridge: string, host: string, search: string, offset: number, signal?: AbortSignal, directory='', refresh=false) =>
  request<ChatHistoryPage>(bridge, { action: 'history', host, search, offset: String(offset), directory, refresh:refresh?'1':'0' }, signal)
export const chatMessages = (bridge: string, id: string, offset: number, signal?: AbortSignal) =>
  request<ChatMessagesPage>(bridge, { action: 'messages', id, offset: String(offset) }, signal)
export const steerChat = (bridge: string, turn_id: string, text: string, signal: AbortSignal) =>
  request<boolean>(bridge, { action: 'steer' }, signal, { turn_id, text })

export const chatTurn = async (bridge: string, profile: DispatchProfile, source_id: string, directory: string, prompt: string, signal: AbortSignal, options?: { turn_id?: string; skills?: string[]; task_board_id?: number }, files: File[] = [], output?: (text: string, role?: ChatMessage['role'], event?: ChatMessage) => void) => {
  const turn = {profile,source_id,directory,prompt,...options}
  const body = files.length ? attachmentBody(turn, files) : turn
  return request<ChatTurnResult>(bridge, {}, signal, body, 'POST', output)
}
export interface DispatchMetric {
  board_id:number; card_id:number; phase:string; host:string; model:string; state:string; outcome?:string; started_at:string; duration_ms:number
}
export const chatTaskSessions = (bridge:string,boardId:number,cardId:number,signal?:AbortSignal) =>
  request<ChatHistoryItem[]>(bridge,{action:'task_sessions',board_id:String(boardId),card_id:String(cardId)},signal)
export const chatMetrics = (bridge:string,signal?:AbortSignal) => request<DispatchMetric[]>(bridge,{action:'metrics'},signal)
