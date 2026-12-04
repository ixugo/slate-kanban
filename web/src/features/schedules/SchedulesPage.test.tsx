import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it } from 'vitest'
import { en } from '@/i18n/locales/en'
import { installFakeApi, type FakeCall } from '@/test/fakeApi'
import { renderApp } from '@/test/renderApp'
import SchedulesPage from './SchedulesPage'

describe('scheduled-task controls', () => {
  it('toggles only enabled, cancels deletion, then removes a plan while retaining history', async () => {
    const task = { id: 1, name: 'Daily report', title: 'Prepare report', description: '', expression: '0 9 * * *', timezone: 'UTC', board_id: 1, enabled: true, next_run: '2099-01-01T09:00:00Z', last_run: null, last_error: '', updated_by: 'codex' }
    let rows = [task]
    const api = installFakeApi({
      'GET /api/v1/boards': [],
      'GET /api/v1/schedules': () => ({ body: rows }),
      'GET /api/v1/schedule-runs': [{ id: 1, schedule_id: 1, schedule_name: task.name, ran_at: '2026-12-01T09:00:00Z', card_id: 20, error: '' }],
      'PATCH /api/v1/schedules/1/enabled': (call: FakeCall) => {
        const enabled = (call.body as { enabled: boolean }).enabled
        rows = [{ ...task, enabled, next_run: enabled ? task.next_run : '0001-01-01T00:00:00Z' }]
        return { body: rows[0] }
      },
      'DELETE /api/v1/schedules/1': () => { rows = []; return { body: {} } },
    })
    renderApp(<SchedulesPage />)
    const user = userEvent.setup()
    const toggle = await screen.findByRole('switch', { name: 'Enable or disable Daily report' })
    expect(toggle).toBeChecked()
    await user.click(toggle)
    await waitFor(() => expect(toggle).not.toBeChecked())
    expect(api.calls.find(c => c.method === 'PATCH')?.body).toEqual({ enabled: false })
    await waitFor(() => expect(toggle).toBeEnabled())
    await user.click(toggle)
    await waitFor(() => expect(toggle).toBeChecked())
    await waitFor(() => expect(toggle).toBeEnabled())
    await user.click(screen.getByRole('button', { name: 'Delete Daily report' }))
    let dialog = await screen.findByRole('alertdialog')
    await user.click(within(dialog).getByRole('button', { name: en.common.cancel }))
    expect(api.count('DELETE /api/v1/schedules/1')).toBe(0)
    await user.click(screen.getByRole('button', { name: 'Delete Daily report' }))
    dialog = await screen.findByRole('alertdialog')
    await user.click(within(dialog).getByRole('button', { name: en.common.delete }))
    await screen.findByText(en.schedules.empty)
    expect(api.count('DELETE /api/v1/schedules/1')).toBe(1)
    expect(screen.getByText('Created task #20')).toBeInTheDocument()
    api.expectNoUnmatched()
  })
})
