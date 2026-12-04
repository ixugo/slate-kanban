import cronstrue from 'cronstrue'
import 'cronstrue/locales/zh_CN'
import 'cronstrue/locales/zh_TW'
import 'cronstrue/locales/ja'
import type { Lang } from '@/i18n/languages'
import type { TFunction } from '@/i18n/react'

export interface ScheduleTiming {
  expression?: string
  run_at?: string
  timezone: string
}

const localeMap: Record<Lang, string> = { en: 'en', 'zh-CN': 'zh_CN', 'zh-TW': 'zh_TW', ja: 'ja' }
const aliases: Record<string, string> = {
  '@yearly': '0 0 1 1 *', '@annually': '0 0 1 1 *', '@monthly': '0 0 1 * *',
  '@weekly': '0 0 * * 0', '@daily': '0 0 * * *', '@midnight': '0 0 * * *', '@hourly': '0 * * * *',
}
const weekdays = ['SUN', 'MON', 'TUE', 'WED', 'THU', 'FRI', 'SAT']

export function formatScheduleDate(value: string | undefined, lang: Lang, timezone?: string): string {
  if (!value || value.startsWith('0001')) return '—'
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return '—'
  const options: Intl.DateTimeFormatOptions = {
    year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hourCycle: 'h23',
  }
  try {
    return new Intl.DateTimeFormat(lang, { ...options, timeZone: timezone === 'Local' ? undefined : timezone }).format(date)
  } catch {
    return new Intl.DateTimeFormat(lang, options).format(date)
  }
}

// Expand only simple weekday lists and ranges. More complex expressions are
// described by cRonstrue instead of guessing their meaning.
function simpleWeekdays(field: string): number[] | null {
  const dayNumber = (part: string) => weekdays.includes(part) ? weekdays.indexOf(part) : /^[0-6]$/.test(part) ? Number(part) : -1
  const days = new Set<number>()
  for (const part of field.toUpperCase().split(',')) {
    const endpoints = part.split('-')
    if (endpoints.length > 2) return null
    const first = dayNumber(endpoints[0])
    const last = endpoints.length === 2 ? dayNumber(endpoints[1]) : first
    if (first < 0 || last < first) return null
    for (let d = first; d <= last; d++) days.add(d)
  }
  return [...days].sort((a, b) => a - b)
}

function intervalDescription(expression: string, lang: Lang, t: TFunction): string | undefined {
  const duration = expression.match(/^@every\s+(.+)$/)?.[1]
  if (!duration) return undefined
  const scale: Record<string, number> = { h: 3600, m: 60, s: 1, ms: 1e-3, us: 1e-6, 'µs': 1e-6, 'μs': 1e-6, ns: 1e-9 }
  const parts = Array.from(duration.matchAll(/(\d+(?:\.\d+)?|\.\d+)(ms|us|µs|μs|ns|h|m|s)/g))
  if (!parts.length || parts.map(part => part[0]).join('') !== duration) return t('schedules.custom')
  let seconds = Math.max(1, Math.floor(parts.reduce((n, part) => n + Number(part[1]) * scale[part[2]], 0)))
  const values: string[] = []
  for (const [unit, size] of [['hour', 3600], ['minute', 60], ['second', 1]] as const) {
    const n = Math.floor(seconds / size)
    if (n) values.push(new Intl.NumberFormat(lang, { style: 'unit', unit, unitDisplay: 'long' }).format(n))
    seconds %= size
  }
  return t('schedules.interval', { duration: new Intl.ListFormat(lang, { type: 'unit' }).format(values) })
}

/** Translate the stored recurrence, independently of whether it is currently enabled. */
export function describeSchedule(timing: ScheduleTiming, lang: Lang, t: TFunction): string {
  if (timing.run_at) return t('schedules.once', { date: formatScheduleDate(timing.run_at, lang, timing.timezone) })
  const expression = timing.expression?.trim() ?? ''
  const interval = intervalDescription(expression, lang, t)
  if (interval) return interval
  const normalized = (aliases[expression] ?? expression).replace(/\?/g, '*')
  const [minute, hour, day, month, weekday, ...extra] = normalized.split(/\s+/)
  if (!extra.length && /^\d+$/.test(minute) && /^\d+$/.test(hour) && Number(minute) < 60 && Number(hour) < 24 && month === '*') {
    const time = [hour, minute].map(n => String(Number(n)).padStart(2, '0')).join(':')
    if (day === '*' && weekday === '*') return t('schedules.daily', { time })
    if (day === '*' && weekday) {
      const days = simpleWeekdays(weekday)
      if (days?.join(',') === '1,2,3,4,5') return t('schedules.workdays', { time })
      if (days?.length === 7) return t('schedules.daily', { time })
      if (days?.length) {
        const formatter = new Intl.DateTimeFormat(lang, { weekday: lang.startsWith('zh') ? 'short' : 'long', timeZone: 'UTC' })
        const names = days.map(d => formatter.format(new Date(Date.UTC(2024, 0, 7 + d))))
        return t('schedules.weekly', { days: new Intl.ListFormat(lang, { type: 'conjunction' }).format(names), time })
      }
    }
    if (weekday === '*' && /^\d+$/.test(day) && Number(day) >= 1 && Number(day) <= 31) {
      return t('schedules.monthly', { day: Number(day), time })
    }
  }
  try {
    return cronstrue.toString(normalized, { locale: localeMap[lang], use24HourTimeFormat: true, throwExceptionOnParseError: true })
  } catch {
    return t('schedules.custom')
  }
}
