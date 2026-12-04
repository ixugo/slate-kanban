import { describe, it, expect } from 'vitest'
import i18n from '@/i18n'
import { describeSchedule, formatScheduleDate } from './scheduleFormat'
describe('readable scheduled tasks', () => {
  const describeZH = (expression: string) => describeSchedule({ expression, timezone: 'Asia/Shanghai' }, 'zh-CN', i18n.getFixedT('zh-CN'))
  it('describes daily, weekly, monthly, weekdays and aliases explicitly', () => {
    expect(describeZH('0 9 * * *')).toBe('每天 09:00')
    expect(describeZH('0 9 * * MON-FRI')).toBe('每个工作日 09:00')
    expect(describeZH('0 17 * * 5')).toBe('每周五 17:00')
    expect(describeZH('0 10 1 * *')).toBe('每月 1 日 10:00')
    expect(describeZH('@daily')).toBe('每天 00:00')
    expect(describeZH('0 9 * * 1,3,5')).toContain('周三')
  })
  it('uses the schedule timezone for one-time dates, not the browser timezone', () => {
    const timing = { run_at: '2026-12-05T01:00:00Z', timezone: 'Asia/Shanghai' }
    expect(describeSchedule(timing, 'zh-CN', i18n.getFixedT('zh-CN'))).toContain('一次性')
    expect(formatScheduleDate(timing.run_at, 'zh-CN', timing.timezone)).toContain('09:00')
    expect(describeSchedule(timing, 'en', i18n.getFixedT('en'))).toContain('One time')
  })
  it('describes custom expressions and intervals without exposing syntax', () => {
    expect(describeZH('*/15 9-17 * * 1-5')).toContain('15 分钟')
    expect(describeZH('0 9 1 * MON')).toContain('或者')
    expect(describeZH('@every 1h30m')).toContain('30')
    expect(describeZH('bad schedule')).toBe('自定义重复计划')
  })
})
