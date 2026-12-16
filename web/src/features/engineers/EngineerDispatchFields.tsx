// 工程师的本机执行设置，只在桌面私有桥接可用时显示。

import { useEffect, useRef } from 'react'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { useDispatchLabels } from '@/features/agents/dispatchLabels'
import { DISPATCH_MODEL_MAX, dispatchEffortChoices, EMPTY_PROFILE, useDispatchModels, type DispatchHost, type DispatchProfile } from '@/features/agents/useDispatchSettings'

interface Props {
  setup?: boolean
  bridge: string
  hosts: DispatchHost[]
  profile: DispatchProfile
  onChange: (profile: DispatchProfile) => void
}

/** 按工具加载模型建议和 effort 档位，并支持配置自建供应商的完整模型 ID。 */
export function EngineerDispatchFields({ bridge, hosts, profile, onChange, setup }: Props) {
  const label = useDispatchLabels()
  const host = hosts.find((item) => item.id === profile.host)
  const { data: models, isError } = useDispatchModels(bridge, host)
  // A shorter model ID can be a prefix of a longer one while typing.
  const initialEffort = useRef<string | null>(null)
  const model = models?.find((item) => item.id === profile.model)
  const choices = dispatchEffortChoices(profile, host, model)
  const effortInvalid = Boolean(profile.effort && profile.model && choices.length > 0 && !choices.includes(profile.effort))
  // 模型目录加载后发现 effort 不在该模型档位内时，自动清空让用户重选。
  useEffect(() => {
    if (!profile.effort || !model?.efforts?.length || model.efforts.includes(profile.effort)) return
    onChange({ host: profile.host, model: profile.model, effort: '' })
  }, [profile.effort, profile.host, profile.model, model?.efforts, model?.id, onChange])
  const selectClass = 'native-select h-9 w-full border bg-field ps-2 text-ui'
  const effortClass = effortInvalid ? `${selectClass} border-destructive` : `${selectClass} border-input`
  return (
    <div className="space-y-3">
      <div className="space-y-1.5">
        <Label htmlFor="eng-tool">{label.tool}</Label>
        <select id="eng-tool" className={selectClass} value={profile.host} onChange={(event) => onChange({ ...EMPTY_PROFILE, host: event.target.value })}>
          <option value="">{label.noHost}</option>
          {profile.host && !host && <option value={profile.host} disabled>{profile.host} · {label.notInstalled}</option>}
          {hosts.map((item) => <option key={item.id} value={item.id} disabled={!setup && !item.available}>{item.name}{item.available ? '' : ` · ${label.notInstalled}`}</option>)}
        </select>
      </div>
      <div className="space-y-1.5">
        <Label htmlFor="eng-model">{label.model}</Label>
        <Input id="eng-model" list="eng-model-options" maxLength={DISPATCH_MODEL_MAX} placeholder={label.modelHint}
          disabled={!host} value={profile.model} onFocus={() => { initialEffort.current = profile.effort }}
          onBlur={() => { initialEffort.current = null }}
          onChange={(event) => {
            const model = event.target.value
            const effort = initialEffort.current ?? profile.effort
            const supported = models?.find(item => item.id === model)?.efforts
            onChange({ ...profile, model, effort: supported?.length && !supported.includes(effort) ? '' : effort })
          }} />
        <datalist id="eng-model-options">
          {models?.map((item) => <option key={item.id} value={item.id} />)}
        </datalist>
        {host?.available && (isError || models?.length === 0) && <p className="text-xs text-muted-foreground">{label.catalogUnavailable}</p>}
      </div>
      {!setup && <div className="space-y-1.5">
        <Label htmlFor="eng-effort">{label.effort}</Label>
        <select id="eng-effort" className={effortClass} disabled={!host || !profile.model} value={profile.effort} onChange={(event) => onChange({ ...profile, effort: event.target.value })}>
          <option value="" title={label.effortHint}>{label.defaultEffort}</option>
          {choices.map((value) => <option key={value} value={value}>{value}</option>)}
        </select>
      </div>}
    </div>
  )
}
