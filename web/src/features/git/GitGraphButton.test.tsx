import { fireEvent, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { Route, Routes } from 'react-router-dom'
import { afterEach, expect, it, vi } from 'vitest'
import { renderApp } from '@/test/renderApp'
import { GitGraphButton } from './GitGraphButton'
import GitGraphPage from './GitGraphPage'

afterEach(() => vi.unstubAllGlobals())

it('pushes a graph route, renders full refs and returns to the previous page', async () => {
  vi.stubGlobal('slateDesktopServer', { graphPath: '/local/graph' })
  const branch = 'slate/impc-34-stale-async-guard'
  const request = vi.fn(async (url: string) => Response.json(url.includes('/boards') ? [] : {
    current: branch, branches: { [branch]: 'abc123def' },
    commits: [{ id: 'abc123def', parents: [], subject: 'First commit', author: 'Dev', timestamp: 1,
      refs: 'HEAD -> refs/heads/' + branch + ', tag: refs/tags/v1' }],
  }))
  vi.stubGlobal('fetch', request)
  renderApp(<Routes>
    <Route path="/" element={<GitGraphButton board={{ id: 8, name: 'Slate' }} />} />
    <Route path="/b/:boardId/git" element={<GitGraphPage />} />
  </Routes>)
  expect(request).not.toHaveBeenCalled()
  await userEvent.click(screen.getByRole('link', { name: 'Git Graph · Slate' }))
  expect(await screen.findByText('First commit')).toBeVisible()
  expect(screen.getByText(branch, { selector: 'td span' })).not.toHaveClass('truncate')
  expect(screen.getByText('v1')).toBeVisible()
  const writeText = vi.fn().mockResolvedValue(undefined)
  Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true })
  fireEvent.contextMenu(screen.getByText(branch, { selector: 'td span' }))
  expect(writeText).toHaveBeenCalledWith(branch)
  await userEvent.click(screen.getByText('abc123de'))
  expect(writeText).toHaveBeenCalledWith('abc123def')
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(request).toHaveBeenCalledWith('/local/graph?board=8&limit=200', expect.objectContaining({
    method: 'POST', headers: { 'X-Slate-Desktop': 'git-graph' },
  }))
  await userEvent.click(screen.getByRole('button', { name: 'Back' }))
  expect(await screen.findByRole('link')).toBeVisible()
})
