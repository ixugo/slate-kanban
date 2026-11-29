import { describe, expect, it } from 'vitest'
import {
  dispatchEffortChoices,
  validDispatchProfile,
  type DispatchHost,
  type DispatchModel,
  type DispatchProfile,
} from './useDispatchSettings'

const codexHost: DispatchHost = {
  id: 'codex',
  name: 'Codex',
  available: true,
  efforts: ['none', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max', 'ultra'],
}

const luna: DispatchModel = {
  id: 'gpt-5.6-luna',
  efforts: ['low', 'medium', 'high', 'xhigh', 'max'],
}

const customModel = (id: string): DispatchModel => ({ id })

describe('dispatchEffortChoices', () => {
  it('目录里该模型有档位时只用模型档位', () => {
    expect(dispatchEffortChoices({ host: 'codex', model: luna.id, effort: '' }, codexHost, luna)).toEqual(luna.efforts)
  })

  it('自定义模型或目录无档位时回退到工具档位', () => {
    expect(dispatchEffortChoices({ host: 'codex', model: 'vendor/custom', effort: '' }, codexHost, customModel('vendor/custom'))).toEqual(codexHost.efforts)
    expect(dispatchEffortChoices({ host: 'codex', model: 'unknown', effort: '' }, codexHost)).toEqual(codexHost.efforts)
  })
})

describe('validDispatchProfile', () => {
  const base: DispatchProfile = { host: 'codex', model: luna.id, effort: 'low' }

  it('模型目录已知时拒绝不在模型档位内的 effort', () => {
    expect(validDispatchProfile({ ...base, effort: 'none' }, codexHost, luna)).toBe(false)
    expect(validDispatchProfile(base, codexHost, luna)).toBe(true)
  })

  it('自定义模型仍按工具档位校验', () => {
    expect(validDispatchProfile({ host: 'codex', model: 'my/custom', effort: 'none' }, codexHost)).toBe(true)
    expect(validDispatchProfile({ host: 'codex', model: 'my/custom', effort: 'bogus' }, codexHost)).toBe(false)
  })

  it('空 effort 始终合法', () => {
    expect(validDispatchProfile({ ...base, effort: '' }, codexHost, luna)).toBe(true)
  })
})