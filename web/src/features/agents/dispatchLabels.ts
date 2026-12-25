import { useTranslation } from '@/i18n/react'
import type { DispatchProfile, DispatchHost } from './useDispatchSettings'

const copy = {
  'zh-CN': {
    tool: 'Agent', noHost: '未选择 Agent', notInstalled: '未检测到', model: '模型', modelHint: '选择或输入模型 ID',
    effort: 'Effort', defaultEffort: '默认', effortHint: '规划 High · 开发 Medium · 测试 High', available: '可用', unavailable: '不可用', noModel: '未选择模型', catalogUnavailable: '模型列表暂不可用，可直接输入模型 ID。',
    start: '启用', stop: '停用', ready: '未启动', idle: '空闲', working: '执行中', unstable: '不稳定', blocked: '待核对', active: '已启用',
    error: '无法保存或读取桌面调度设置。',
    errorHost: '请先为至少一位工程师选择本机已安装的 Agent 和模型。',
    errorProfile: '请检查模型 ID 和所选 Agent 支持的 effort。',
    errorSave: '无法写入桌面调度设置。请检查 Slate 配置目录的写入权限。',
    configure: '在定向岗位培养中选择 Agent、模型和 effort。',
    tech: '研发', review: '审查',
    dualSession: '双会话实验模式',
    dualSessionHint: '仅适用于研发、审查均支持 Codex app-server 的项目。只对新领取且尚未开始的任务生效，已有任务及原验收规则不变。',
    dualSessionUnavailable: '当前项目不满足条件：研发和审查均须使用支持 Codex app-server 的本机 Agent。',
    dualSessionClear: '清除已保存的偏好',
  },
  'zh-TW': {
    tool: 'Agent', noHost: '未選擇 Agent', notInstalled: '未偵測到', model: '模型', modelHint: '選擇或輸入模型 ID',
    effort: 'Effort', defaultEffort: '預設', effortHint: '規劃 High · 開發 Medium · 測試 High', available: '可用', unavailable: '不可用', noModel: '未選擇模型', catalogUnavailable: '模型清單暫不可用，可以直接輸入模型 ID。',
    start: '啟用', stop: '停用', ready: '未啟動', idle: '閒置', working: '執行中', unstable: '不穩定', blocked: '待確認', active: '已啟用',
    error: '無法儲存或讀取桌面調度設定。',
    errorHost: '請先為至少一位工程師選擇本機已安裝的 Agent 和模型。',
    errorProfile: '請檢查模型 ID 和所選 Agent 支援的 effort。',
    errorSave: '無法寫入桌面調度設定。請檢查 Slate 設定目錄的寫入權限。',
    configure: '在培養工程師中選擇 Agent、模型和 effort。',
    tech: '研發', review: '審查',
    dualSession: '雙會話實驗模式',
    dualSessionHint: '僅適用於研發、審查均支援 Codex app-server 的專案。只對新領取且尚未開始的任務生效，既有任務及原驗收規則不變。',
    dualSessionUnavailable: '目前專案不符合條件：研發和審查均須使用支援 Codex app-server 的本機 Agent。',
    dualSessionClear: '清除已儲存的偏好',
  },
  ja: {
    tool: 'Agent', noHost: 'Agent未選択', notInstalled: '未検出', model: 'モデル', modelHint: 'モデル ID を選択、または入力',
    effort: 'Effort', defaultEffort: '既定', effortHint: '計画 High · 開発 Medium · テスト High', available: '利用可能', unavailable: '利用不可', noModel: 'モデル未選択', catalogUnavailable: 'モデル一覧を取得できません。モデル ID を直接入力できます。',
    start: '有効化', stop: '無効化', ready: '未起動', idle: '待機中', working: '実行中', unstable: '不安定', blocked: '確認待ち', active: '有効',
    error: 'デスクトップの設定を読み込み、または保存できません。',
    errorHost: '少なくとも 1 人の担当者にインストール済みのAgentとモデルを選択してください。',
    errorProfile: 'モデル ID とAgentが対応する effort を確認してください。',
    errorSave: 'デスクトップの設定を書き込めません。Slate の設定ディレクトリの書き込み権限を確認してください。',
    configure: '担当者の育成画面でAgent、モデル、effort を選択します。',
    tech: '開発', review: 'レビュー',
    dualSession: 'デュアルセッション実験モード',
    dualSessionHint: '開発・レビューの両方が Codex app-server に対応するプロジェクト専用です。新規取得・未開始のタスクにのみ適用し、既存タスクと検収ルールは変更しません。',
    dualSessionUnavailable: '現在のプロジェクトでは利用できません。開発・レビューの両方に Codex app-server 対応のローカル Agent が必要です。',
    dualSessionClear: '保存済みの設定を解除',
  },
  en: {
    tool: 'Agent', noHost: 'No Agent selected', notInstalled: 'Not found', model: 'Model', modelHint: 'Choose or enter a model ID',
    effort: 'Effort', defaultEffort: 'Default', effortHint: 'Plan High · Develop Medium · Test High', available: 'Available', unavailable: 'Unavailable', noModel: 'No model selected', catalogUnavailable: 'Model list unavailable. Enter a model ID directly.',
    start: 'Enable', stop: 'Disable', ready: 'Disabled', idle: 'Idle', working: 'Working', unstable: 'Unstable', blocked: 'Needs attention', active: 'Enabled',
    error: 'Could not load or save desktop dispatch settings.',
    errorHost: 'Select an installed local Agent and a model for at least one engineer first.',
    errorProfile: 'Check the model ID and the effort supported by the selected Agent.',
    errorSave: 'Could not write the dispatch settings. Check write access to the Slate configuration directory.',
    configure: 'Choose an Agent, model, and effort when cultivating an engineer.',
    tech: 'Development', review: 'Review',
    dualSession: 'Dual-session experimental mode',
    dualSessionHint: 'Only for projects where both development and review support Codex app-server. Applies to newly claimed, unstarted tasks only. Existing tasks and acceptance rules remain unchanged.',
    dualSessionUnavailable: 'This project requires Codex app-server support for both development and review on this device.',
    dualSessionClear: 'Clear saved preference',
  },
}

/** 桌面调度使用与当前界面一致的语言。 */
export function useDispatchLabels() {
  const { i18n } = useTranslation()
  return copy[i18n.language as keyof typeof copy] ?? copy.en
}

export type DispatchLabels = ReturnType<typeof useDispatchLabels>

/**  Agent 与模型配置的简要展示。配置尚未完成时仍显示当前选择。 */
export function dispatchProfileText(profile: DispatchProfile | undefined, hosts: DispatchHost[], label: DispatchLabels) {
  if (!profile?.host) return label.noHost
  const tool = hosts.find((host) => host.id === profile.host)?.name ?? profile.host
  return [tool, profile.model || label.noModel, profile.effort || label.defaultEffort].join(' · ')
}

/** 根据桌面桥接返回的原因展示对应的设置错误。 */
export function dispatchErrorText(error: unknown, label: DispatchLabels) {
  const code = error instanceof Error ? error.message : ''
  return ({ host: label.errorHost, profile: label.errorProfile, save: label.errorSave, dual_session_unavailable: label.dualSessionUnavailable } as Record<string, string>)[code] ?? label.error
}
