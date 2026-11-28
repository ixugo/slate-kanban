// 桌面私有桥接：全局启停、工程师本机执行配置和按需加载的模型目录。

import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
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
  available: boolean
  state: string
  card_id?: number
  card_key?: string
  board_id?: number
  retry_at?: string
}

export interface DispatchState {
  config: { profiles: Record<string, DispatchProfile>; enabled: boolean }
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
  const save = useMutation({
    mutationFn: (change: { enabled: boolean } | { id: number; profile: DispatchProfile }) =>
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
    pending: save.isPending,
    toggle: (enabled: boolean) => save.mutateAsync({ enabled }),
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

/** 模型列表可能因自定义供应商不完整，明确填写的合规模型 ID 也可以保存。 */
export function validDispatchProfile(profile: DispatchProfile, host?: DispatchHost) {
  if (!profile.host) return !profile.model && !profile.effort
  return Boolean(host) &&
    (!profile.model || (profile.model.length <= DISPATCH_MODEL_MAX && /^[A-Za-z0-9][A-Za-z0-9_.:/+@-]*$/.test(profile.model))) &&
    (!profile.effort || Boolean(host?.efforts.includes(profile.effort)))
}
