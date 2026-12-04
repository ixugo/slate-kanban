import { request } from '@/lib/api/client'
import type { ScheduleTiming } from './scheduleFormat'

export type ScheduleMode = 'card' | 'function' | 'script' | 'agent'
export type RunStatus = 'legacy' | 'triggered' | 'queued' | 'running' | 'awaiting_agent' | 'retry_wait' | 'repairing' | 'success' | 'repaired' | 'failed' | 'cancelled' | 'interrupted' | 'skipped'
export type Task = ScheduleTiming & {
  id: number; name: string; board_id: number; title: string; description: string; enabled: boolean
  next_run: string; last_run?: string; fired_at?: string; last_error: string; updated_by: string
  mode?: ScheduleMode; recipe_id?: number; revision?: number; circuit_open?: boolean; consecutive_failures?: number
}
export type Run = {
  id: number; schedule_id: number; schedule_name?: string; timezone?: string; ran_at: string; card_id: number; error: string
  board_id?: number; mode?: ScheduleMode; status?: RunStatus; success?: boolean | null; recipe_id?: number; repair_card_id?: number
  repaired?: boolean; recovery_error?: string; manual?: boolean; attempt_count?: number; scheduled_at?: string; started_at?: string; finished_at?: string
  execution_state?: string; validation_state?: string; delivery_state?: string; report?: string; evidence?: string[]; plan_revision?: number; circuit_open?: boolean; consecutive_failures?: number
}
export type Attempt = {
  id: number; number: number; recipe_id: number; status: RunStatus; success?: boolean | null
  started_at: string; finished_at?: string; execution_state?: string; validation_state?: string; delivery_state?: string
  report?: string; evidence?: string[]; error?: string
}
export type RunDetail = Run & { attempts: Attempt[] }
export type Contract = {required_fields?: string[]; true_field?: string; items_field?: string; min_items?: number; freshness_field?: string; max_age_seconds?: number; report_field?: string}
export type Recipe = {
  id: number; name: string; board_id: number; kind: ScheduleMode; script_path?: string; script_digest?: string; script?: string
  function?: string; source?: string; project_path?: string; resolved_root?: string; contract: Contract; allow_repair: boolean
  timeout_seconds: number; max_attempts: number; repair_run_id?: number; created_by: string; approved_by?: string; approved_at?: string
  test_passed?: boolean | null; test_error?: string; tested_at?: string; test_evidence?: string[]
}
export const listRecipes = (signal?: AbortSignal) => request<Recipe[]>('/schedule-recipes', { signal })
export const recipeDetail = (id: number, signal?: AbortSignal) => request<Recipe>('/schedule-recipes/' + id, { signal })
export const approveRecipe = (id: number) => request<Recipe>('/schedule-recipes/' + id + '/approve', { method: 'POST' })
export const testRecipe = (id: number) => request<Recipe>('/schedule-recipes/' + id + '/test', { method: 'POST' })
export const applyRepair = (id: number, recipeId: number) => request<Run>('/schedule-runs/' + id + '/repair', { method: 'POST', body: { recipe_id: recipeId } })
export const getRunDetail = (id: number, signal?: AbortSignal) => request<RunDetail>('/schedule-runs/' + id, { signal })
export const manualRun = (id: number) => request<Run>('/schedules/' + id + '/run', { method: 'POST' })
export const cancelRun = (id: number) => request('/schedule-runs/' + id + '/cancel', { method: 'POST' })
export const activeStatuses = new Set<RunStatus>(['queued','running','awaiting_agent','retry_wait','repairing'])
export const runStatus = (run: Run): RunStatus => run.status ?? 'legacy'
