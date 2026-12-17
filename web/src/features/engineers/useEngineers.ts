// 工程师的查询和变更：培养、修改、雪藏，以及项目团队的招募与解绑。

import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  cultivateEngineer,
  listEngineers,
  recruitEngineer,
  unbindEngineer,
  updateEngineer,
} from '@/lib/api/endpoints'
import type { EngineerInput, Snapshot, UpdateEngineerInput } from '@/lib/api/types'
import { queryKeys } from '@/lib/queryKeys'
import { useErrorToast } from '@/lib/useErrorToast'

/** 读取全部工程师 */
export function useEngineers() {
  return useQuery({ queryKey: queryKeys.engineers, queryFn: ({ signal }) => listEngineers(signal) })
}

/** 培养和修改工程师。工程师同时出现在各项目的团队里，所以改完要让全部看板数据重新取一次 */
export function useEngineerMutations() {
  const queryClient = useQueryClient()
  const toastError = useErrorToast()
  const refresh = () => {
    void queryClient.invalidateQueries({ queryKey: queryKeys.engineers })
    void queryClient.invalidateQueries({ queryKey: ['board'] })
    void queryClient.invalidateQueries({ queryKey: queryKeys.boards })
  }
  const cultivate = useMutation({
    mutationFn: (input: EngineerInput) => cultivateEngineer(input),
    onSuccess: refresh,
    onError: toastError,
  })
  const update = useMutation({
    mutationFn: ({ id, input }: { id: number; input: UpdateEngineerInput }) => updateEngineer(id, input),
    onSuccess: refresh,
    onError: toastError,
  })
  return { cultivate, update }
}

/** 一个项目团队的招募与解绑 */
export function useTeamMutations(boardId: number) {
  const queryClient = useQueryClient()
  const toastError = useErrorToast()
  const refresh = () => {
    void queryClient.invalidateQueries({ queryKey: queryKeys.board(boardId) })
    void queryClient.invalidateQueries({ queryKey: queryKeys.boards })
  }
  const recruit = useMutation({
    mutationFn: ({ engineerId, nickname }: { engineerId: number; nickname: string }) => recruitEngineer(boardId, engineerId, nickname),
    onSuccess: (engineers) => {
      queryClient.setQueryData<Snapshot>(queryKeys.board(boardId), old => old && { ...old, engineers })
      refresh()
    },
    onError: toastError,
  })
  const unbind = useMutation({
    mutationFn: (engineerId: number) => unbindEngineer(boardId, engineerId),
    onSuccess: refresh,
    onError: toastError,
  })
  return { recruit, unbind }
}
