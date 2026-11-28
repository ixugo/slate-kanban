// 工程师的本机执行设置，只在桌面私有桥接可用时显示。

import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { useDispatchLabels } from '@/features/agents/dispatchLabels'
import { DISPATCH_MODEL_MAX, EMPTY_PROFILE, useDispatchModels, type DispatchHost, type DispatchProfile } from '@/features/agents/useDispatchSettings'

interface Props {
  bridge: string
  hosts: DispatchHost[]
  profile: DispatchProfile
  onChange: (profile: DispatchProfile) => void
}

/** 按工具加载模型建议和 effort 档位，并支持配置自建供应商的完整模型 ID。 */
export function EngineerDispatchFields({ bridge, hosts, profile, onChange }: Props) {
  const label = useDispatchLabels()
  const host = hosts.find((item) => item.id === profile.host)
  const { data: models, isError } = useDispatchModels(bridge, host)
  const model = models?.find((item) => item.id === profile.model)
  const efforts = model?.efforts?.length ? model.efforts : (host?.efforts ?? [])
  // 保留旧档位的显示，用户可换成目录中当前支持的值。
  const choices = profile.effort && !efforts.includes(profile.effort) ? [...efforts, profile.effort] : efforts
  const selectClass = 'h-9 w-full rounded-lg border border-input bg-field px-2 text-ui'
  return (
    <div className="space-y-3">
      <div className="space-y-1.5">
        <Label htmlFor="eng-tool">{label.tool}</Label>
        <select id="eng-tool" className={selectClass} value={profile.host} onChange={(event) => onChange({ ...EMPTY_PROFILE, host: event.target.value })}>
          <option value="">{label.noHost}</option>
          {profile.host && !host && <option value={profile.host} disabled>{profile.host} · {label.notInstalled}</option>}
          {hosts.map((item) => <option key={item.id} value={item.id} disabled={!item.available}>{item.name}{item.available ? '' : ` · ${label.notInstalled}`}</option>)}
        </select>
      </div>
      <div className="space-y-1.5">
        <Label htmlFor="eng-model">{label.model}</Label>
        <Input id="eng-model" list="eng-model-options" maxLength={DISPATCH_MODEL_MAX} placeholder={label.modelHint}
          disabled={!host} value={profile.model} onChange={(event) => onChange({ ...profile, model: event.target.value, effort: '' })} />
        <datalist id="eng-model-options">
          {models?.map((item) => <option key={item.id} value={item.id} />)}
        </datalist>
        {host?.available && (isError || models?.length === 0) && <p className="text-xs text-muted-foreground">{label.catalogUnavailable}</p>}
      </div>
      <div className="space-y-1.5">
        <Label htmlFor="eng-effort">{label.effort}</Label>
        <select id="eng-effort" className={selectClass} disabled={!host || !profile.model} value={profile.effort} onChange={(event) => onChange({ ...profile, effort: event.target.value })}>
          <option value="">{label.defaultEffort}</option>
          {choices.map((value) => <option key={value} value={value}>{value}</option>)}
        </select>
      </div>
    </div>
  )
}
