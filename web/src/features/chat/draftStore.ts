import { useSyncExternalStore } from 'react'
import type { TaskDraft } from './chatDrafts'

export interface DraftSet { boardId: number; columnId: number; host: string; drafts: TaskDraft[] }
type DraftSets = Record<string,DraftSet>
const KEY='slate.chat.drafts.v1'
function read():DraftSets {
  try {
    const value:unknown=JSON.parse(localStorage.getItem(KEY)??'{}')
    return value&&typeof value==='object'&&!Array.isArray(value)?value as DraftSets:{}
  } catch {return {}}
}
let sets:DraftSets=read()
const listeners=new Set<()=>void>()
function subscribe(fn:()=>void) {listeners.add(fn);return()=>{listeners.delete(fn)}}
export function useDraftSets() {return useSyncExternalStore(subscribe,()=>sets)}
function set(next:DraftSets) {
  sets=next
  try {localStorage.setItem(KEY,JSON.stringify(sets))} catch { /* in-memory drafts remain available */ }
  listeners.forEach(fn=>fn())
}
export function saveDraftSet(id:string, updater:(old:DraftSet|undefined)=>DraftSet) {
  set({...sets,[id]:updater(sets[id])})
}
export function moveDraftSet(from:string,to:string) {
  if(from===to||!sets[from])return
  const next={...sets}
  const source=next[from]
  next[to]=next[to]?{...next[to],drafts:[...next[to].drafts,...source.drafts]}:source
  delete next[from];set(next)
}
export function pendingDraftCount(set:DraftSet) {return set.drafts.filter(d=>!d.createdId).length}
