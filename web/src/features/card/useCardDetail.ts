// 按主键加载任务详情。

import { useQuery } from '@tanstack/react-query'
import { getCardDetail } from '@/lib/api/endpoints'
import { queryKeys } from '@/lib/queryKeys'

/** 读取单个任务详情 */
export function useCardDetail(cardId: number) {
  return useQuery({
    queryKey: queryKeys.card(cardId),
    queryFn: ({ signal }) => getCardDetail(cardId, signal),
    refetchInterval: (query) => (query.state.data?.claim_active || query.state.data?.peer_lane) ? 5000 : false,
  })
}