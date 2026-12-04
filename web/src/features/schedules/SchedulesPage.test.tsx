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

it('shows the business result and original failed attempt, and permits reviewing a candidate without exposing an edit form', async () => {
  const task = { id: 4, name: 'Report', title: 'Report', description: '', expression: '0 9 * * *', timezone: 'UTC', board_id: 1, enabled: true, next_run: '2099-01-01T09:00:00Z', last_error: '', updated_by: 'codex', mode: 'script', recipe_id: 2 }
  const run = { id: 7, schedule_id: 4, schedule_name: 'Report', board_id: 1, ran_at: '2026-12-01T09:00:00Z', card_id: 0, repair_card_id: 9, status: 'repaired', success: true, repaired: true, execution_state: 'completed', validation_state: 'passed', delivery_state: 'stored', report: 'Verified report', attempt_count: 2, recipe_id: 2, error: '' }
  const recipe = { id: 2, name: 'Fixed script', board_id: 1, kind: 'script', script_path: 'report.py', project_path: '/project', script_digest: 'abc', script: 'print("reviewed script")', contract: { true_field: 'ready' }, allow_repair: true, timeout_seconds: 30, max_attempts: 1, repair_run_id: 7, created_by: 'codex', approved_at: '2026-12-01T09:01:00Z', test_passed: true }
  const api = installFakeApi({
    'GET /api/v1/boards': [],
    'GET /api/v1/schedules': [task],
    'GET /api/v1/schedule-runs': [run],
    'GET /api/v1/schedule-recipes': [recipe],
    'GET /api/v1/schedule-recipes/2': recipe,
    'GET /api/v1/schedule-runs/7': { ...run, attempts: [
      { id: 1, number: 1, recipe_id: 1, status: 'failed', success: false, error: 'Boolean check: ready', started_at: run.ran_at },
      { id: 2, number: 2, recipe_id: 2, status: 'success', success: true, report: 'Verified report', evidence: ['ready = true'], started_at: run.ran_at },
    ] },
  })
  renderApp(<SchedulesPage />, { route: '/schedules?run=7' })
  const dialog = await screen.findByRole('dialog')
  expect(await within(dialog).findByText('Boolean check: ready')).toBeInTheDocument()
  expect(within(dialog).getByText('ready = true')).toBeInTheDocument()
  expect(within(dialog).getByRole('link', { name: 'Repair card #9' })).toHaveAttribute('href', '/b/1?card=9')
  await userEvent.click(within(dialog).getByRole('button', { name: 'Execution definition #2' }))
  const candidate = await screen.findByRole('dialog', { name: 'Fixed script · #2' })
  expect(within(candidate).getByText('ready = true')).toBeInTheDocument()
  expect(within(candidate).getByText('print("reviewed script")')).toBeInTheDocument()
  expect(within(candidate).getByRole('button', { name: en.schedules.applyRepair })).toBeEnabled()
  api.expectNoUnmatched()
})
