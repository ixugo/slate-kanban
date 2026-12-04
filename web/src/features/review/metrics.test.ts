import { describe, expect, it } from 'vitest'
import { modelStats, failureRuns } from './metrics'
import type { DispatchMetric } from '@/features/chat/chatApi'
const run:DispatchMetric={board_id:1,card_id:2,phase:'development',host:'codex',model:'model',state:'finished',outcome:'ready',started_at:'2026-12-03T00:00:00Z',duration_ms:1000}
describe('agent stats',()=>{
  it('distinguishes positive receipts, failed attempts, canceled runs, review rejects and non-formal calls',()=>{
    const rows=[run,{...run,phase:'review',outcome:'failed'},{...run,state:'canceled'},{...run,phase:'plan',outcome:'plan'}]
    expect(modelStats(rows)).toEqual([{host:'codex',model:'model',attempts:3,successful:1,failed:1,canceled:1,rework:1,duration:3000,tasks:1,delivered:0,reviewAttempts:1}])
    expect(failureRuns(rows)).toEqual([rows[1]])
    expect(modelStats([run],new Set(['1/2']))[0].delivered).toBe(1)
    expect(modelStats([run,{...run,state:'failed',started_at:'2026-12-04T00:00:00Z'}],new Set(['1/2']))[0].delivered).toBe(0)
  })
})
