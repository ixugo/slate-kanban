// 桌面私有桥接：全局启停、工程师本机执行配置和按需加载的模型目录。

import { useIsMutating, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import type { Engineer } from '@/lib/api/types'

export interface DispatchProfile {
  host: string
  model: string
  effort: string
}

export interface DispatchHost {
  id: string
  name: string
  available: boolean
  efforts: string[]
}

export interface DispatchModel {
  id: string
  efforts?: string[]
}

interface DispatchStatus {
  role_id?: number
  nickname?: string
  available: boolean
  state: string
  card_id?: number
  card_key?: string
  board_id?: number
  retry_at?: string
}

export interface SetupAction { step: number; profile?: DispatchProfile; enable?: boolean; board?: number }

export interface VerificationPolicy {
  before_script?: string
  project: string
  script: string
  mode: 'auto' | 'always'
  timeout: number
}

export interface DispatchState {
  members?: DispatchStatus[]
  config: { dual_session_projects?: Record<number, boolean>; disabled_projects?: Record<number, boolean>; verification?: Record<number, VerificationPolicy>; setup?: { step: number; ids: number[]; board?: number }; profiles: Record<string, DispatchProfile>; enabled: boolean }
  /** Absent on older desktop bridges. Eligibility is decided by the local host. */
  dual_session_eligible_projects?: Record<number, boolean>
  hosts: DispatchHost[]
  status: Record<string, DispatchStatus>
  engineers: Engineer[]
  failure?: string
}

export const EMPTY_PROFILE: DispatchProfile = { host: '', model: '', effort: '' }
export const DISPATCH_MODEL_MAX = 256

/** 读取桌面桥接；失败时保留可本地化的原因标识。 */
async function dispatchRequest<T>(url: string, init?: RequestInit): Promise<T> {
  const res = await fetch(url, {
    ...init,
    headers: { 'Content-Type': 'application/json', 'X-Slate-Desktop': 'dispatch' },
  })
  if (!res.ok) {
    const body: { code?: string } = await res.json().catch(() => ({}))
    throw new Error(body.code || 'generic')
  }
  return res.json()
}

/** 页面共享一份调度状态。独立保存单个工程师，服务端不会覆盖其他工程师的设置。 */
export function useDispatchSettings(bridge?: string) {
  const client = useQueryClient()
  const key = ['desktop-dispatch', bridge]
  const query = useQuery({
    queryKey: key,
    queryFn: ({ signal }) => dispatchRequest<DispatchState>(bridge ?? '', { signal }),
    enabled: Boolean(bridge),
    refetchInterval: 4000,
    retry: false,
  })
  const pending = useIsMutating({ mutationKey: key }) > 0
  const save = useMutation({
    mutationKey: key,
    mutationFn: (change: SetupAction | { board: number; verification: VerificationPolicy } | { enabled: boolean; project?: number } | { dualSession: number; enabled: boolean } | { id: number; profile: DispatchProfile }) =>
      'step' in change ? dispatchRequest<DispatchState>(bridge ?? '', { method: 'POST', body: JSON.stringify(change) }) :
      'verification' in change ? dispatchRequest<DispatchState>(`${bridge}?verification=${change.board}`, { method: 'PATCH', body: JSON.stringify(change.verification) }) :
      'dualSession' in change ? dispatchRequest<DispatchState>(`${bridge}?dual_session=${change.dualSession}`, { method: 'PATCH', body: JSON.stringify({ enabled: change.enabled }) }) :
      'project' in change ? dispatchRequest<DispatchState>(`${bridge}?project=${change.project}`, { method: 'PATCH', body: JSON.stringify({ enabled: change.enabled }) }) :
      'id' in change
        ? dispatchRequest<DispatchState>(`${bridge}?engineer_id=${change.id}`, { method: 'PATCH', body: JSON.stringify(change.profile) })
        : dispatchRequest<DispatchState>(bridge ?? '', { method: 'PUT', body: JSON.stringify(change) }),
    onMutate: () => client.cancelQueries({ queryKey: key }),
    onSuccess: (next) => client.setQueryData(key, next),
    onSettled: () => void client.invalidateQueries({ queryKey: key }),
  })
  return {
    bridge,
    state: query.data,
    error: query.isError,
    pending,
    advance: (action: SetupAction) => save.mutateAsync(action),
    toggleDualSession: (dualSession: number, enabled: boolean) => save.mutateAsync({ dualSession, enabled }),
    toggleProject: (project: number, enabled: boolean) => save.mutateAsync({ project, enabled }),
    toggle: (enabled: boolean) => save.mutateAsync({ enabled }),
    saveVerification: (board: number, verification: VerificationPolicy) => save.mutateAsync({ board, verification }),
    saveProfile: (id: number, profile: DispatchProfile) => save.mutateAsync({ id, profile }),
  }
}

export type DispatchSettings = ReturnType<typeof useDispatchSettings>

/** 只在编辑时加载所选工具的模型建议，不把查询目录放进状态轮询中。 */
export function useDispatchModels(bridge: string, host?: DispatchHost) {
  return useQuery({
    queryKey: ['desktop-dispatch-models', bridge, host?.id],
    queryFn: ({ signal }) => dispatchRequest<DispatchModel[]>(`${bridge}?host=${encodeURIComponent(host?.id ?? '')}`, { signal }),
    enabled: Boolean(bridge && host?.available),
    staleTime: 60_000,
    retry: false,
    refetchOnWindowFocus: false,
  })
}

/** 根据工具与目录模型条目算出 effort 下拉可选档位。 */
export function dispatchEffortChoices(profile: DispatchProfile, host?: DispatchHost, model?: DispatchModel): string[] {
  if (model?.id === profile.model && model.efforts?.length) return model.efforts
  return host?.efforts ?? []
}

/** 目录里该模型有档位列表时校验所选 effort，自定义模型仍按工具档位校验。 */
export function validDispatchProfile(profile: DispatchProfile, host?: DispatchHost, model?: DispatchModel) {
  if (!profile.host) return !profile.model && !profile.effort
  const catalogEfforts = model?.id === profile.model && model.efforts?.length ? model.efforts : null
  const efforts = catalogEfforts ?? host?.efforts ?? []
  return Boolean(host) &&
    (!profile.model || (profile.model.length <= DISPATCH_MODEL_MAX && /^[A-Za-z0-9][A-Za-z0-9_.:/+@-]*$/.test(profile.model))) &&
    (!profile.effort || efforts.includes(profile.effort))
}
