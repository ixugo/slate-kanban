import type { DispatchMetric } from '@/features/chat/chatApi'
export interface ModelStats { host:string; model:string; attempts:number; successful:number; failed:number; canceled:number; rework:number; duration:number; tasks:number; delivered:number; reviewAttempts:number }
const success = new Set(['ready','reported','passed'])
export function modelStats(rows:DispatchMetric[],completedCards:ReadonlySet<string>=new Set()):ModelStats[] {
  const groups=new Map<string,ModelStats>()
  const tasks=new Map<string,Set<string>>()
  const deliveries=new Map<string,Set<string>>()
  const latest=new Map<string,DispatchMetric>()
  for(const row of rows) {
    // Only formal delivery and review attempts, not context or planning calls.
    if(row.phase!=='development'&&row.phase!=='review')continue
    const key=JSON.stringify([row.host,row.model])
    const stats=groups.get(key)??{host:row.host,model:row.model,attempts:0,successful:0,failed:0,canceled:0,rework:0,duration:0,tasks:0,delivered:0,reviewAttempts:0}
    const cardKey=`${row.board_id}/${row.card_id}`
    const phaseKey=cardKey+'/'+row.phase
    if(!latest.has(phaseKey)||latest.get(phaseKey)!.started_at<=row.started_at)latest.set(phaseKey,row)
    const groupTasks=tasks.get(key)??new Set<string>()
    groupTasks.add(cardKey);tasks.set(key,groupTasks)
    stats.attempts++
    if(row.phase==='review')stats.reviewAttempts++
    stats.duration+=Math.max(0,row.duration_ms)
    if(row.state==='canceled')stats.canceled++
    else if(row.state==='finished'&&success.has(row.outcome??''))stats.successful++
    else stats.failed++
    if(row.phase==='review'&&row.outcome==='failed')stats.rework++
    groups.set(key,stats)
  }
  for(const row of latest.values()) {
    const cardKey=`${row.board_id}/${row.card_id}`
    if(!completedCards.has(cardKey)||row.state!=='finished'||!success.has(row.outcome??''))continue
    const key=JSON.stringify([row.host,row.model])
    const delivered=deliveries.get(key)??new Set<string>()
    delivered.add(cardKey);deliveries.set(key,delivered)
  }
  for(const [key,stats] of groups) {
    stats.tasks=tasks.get(key)?.size??0
    stats.delivered=deliveries.get(key)?.size??0
  }
  return [...groups.values()].sort((a,b)=>b.attempts-a.attempts)
}
export function failureRuns(rows:DispatchMetric[]) {
  return rows.filter(r=>(r.phase==='development'||r.phase==='review')&&(r.state==='failed'||r.outcome==='failed'||r.outcome==='error'||r.outcome==='waiting')).slice().sort((a,b)=>b.started_at.localeCompare(a.started_at))
}
