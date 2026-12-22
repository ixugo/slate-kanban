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
  expect(writeText).not.toHaveBeenCalled()
  expect(await screen.findByRole('menuitem', { name: 'Delete branch' })).toHaveAttribute('aria-disabled', 'true')
  expect(screen.queryByRole('menuitem', { name: 'New branch' })).toBeNull()
  await userEvent.click(screen.getByRole('menuitem', { name: 'Copy branch name' }))
  expect(writeText).toHaveBeenCalledWith(branch)
  expect(screen.queryByText('Copied')).toBeNull()
  expect(screen.getByRole('heading')).not.toHaveTextContent('Git Graph')
  await userEvent.click(screen.getByText('abc123de'))
  expect(writeText).toHaveBeenCalledWith('abc123def')
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(request).toHaveBeenCalledWith('/local/graph?board=8&limit=200', expect.objectContaining({
    method: 'POST', headers: { 'X-Slate-Desktop': 'git-graph' },
  }))
  await userEvent.click(screen.getByRole('button', { name: 'Back' }))
  expect(await screen.findByRole('link')).toBeVisible()
})

it('switches only local branches on double click and creates from the targeted row', async () => {
  vi.stubGlobal('slateDesktopServer', { graphPath: '/local/graph' })
  const changes: unknown[] = []
  vi.stubGlobal('fetch', async (url: string, init: RequestInit) => {
    if (url.includes('/boards')) return Response.json([])
    if (init.body) {
      changes.push(JSON.parse(String(init.body)))
      return new Response(null, { status: 204 })
    }
    return Response.json({
      current: 'main', branches: { main: 'a', feature: 'b' },
      commits: [
        { id: 'a', parents: ['b'], subject: 'Latest', author: 'Dev', timestamp: 2, refs: 'HEAD -> refs/heads/main' },
        { id: 'b', parents: [], subject: 'Earlier', author: 'Dev', timestamp: 1, refs: 'refs/heads/feature, refs/remotes/origin/feature' },
      ],
    })
  })
  renderApp(<Routes><Route path="/b/:boardId/git" element={<GitGraphPage />} /></Routes>, {route:'/b/8/git'})
  const feature = await screen.findByText('feature')
  expect(screen.queryByRole('combobox')).toBeNull()
  await userEvent.dblClick(screen.getByText('main'))
  await userEvent.dblClick(screen.getByText('origin/feature'))
  expect(changes).toHaveLength(0)
  await userEvent.dblClick(feature)
  expect(changes).toEqual([expect.objectContaining({ action:'switch', branch:'feature', commit:'b', current:'main' })])
  fireEvent.contextMenu(screen.getByText('Earlier'))
  await userEvent.click(await screen.findByRole('menuitem', {name:'New branch'}))
  await userEvent.type(screen.getByRole('textbox'), 'new-topic')
  await userEvent.click(screen.getByRole('button', {name:'Confirm'}))
  expect(changes[1]).toMatchObject({ action:'create', commit:'b', name:'new-topic' })
  fireEvent.contextMenu(feature)
  expect(await screen.findByRole('menuitem', {name:'Rename'})).toBeVisible()
  expect(screen.getByRole('menuitem', {name:'Delete branch'})).not.toHaveAttribute('aria-disabled')
})

it('shows cached commits immediately and refreshes only the opened project without loading text', async () => {
  vi.stubGlobal('slateDesktopServer', {graphPath:'/local/graph'})
  const requests: Array<(subject: string)=>void> = []
  vi.stubGlobal('fetch', async (url:string) => {
    if (url.includes('/boards')) return Response.json([])
    return new Promise<Response>(resolve=>requests.push(subject=>resolve(Response.json({
      current:'main',branches:{main:'abc123def'},
      commits:[{id:'abc123def',parents:[],subject,author:'Dev',timestamp:1,refs:'HEAD -> refs/heads/main'}],
    }))))
  })
  renderApp(<Routes>
    <Route path="/" element={<><GitGraphButton board={{id:8,name:'A'}}/><GitGraphButton board={{id:9,name:'B'}}/></>}/>
    <Route path="/b/:boardId/git" element={<GitGraphPage/>}/>
  </Routes>)
  const open = async (name:string) => {
    await userEvent.click(screen.getByRole('link',{name:'Git Graph · '+name}))
    await vi.waitFor(()=>expect(requests).toHaveLength(1))
    expect(screen.queryByText(/Loading/i)).toBeNull()
  }
  const close = () => userEvent.click(screen.getByRole('button',{name:'Back'}))
  await open('A')
  requests.shift()!('Commit A')
  await screen.findByText('Commit A')
  await close()
  await open('B')
  expect(screen.queryByText('Commit A')).toBeNull()
  requests.shift()!('Commit B')
  await screen.findByText('Commit B')
  await close()
  await open('A')
  expect(screen.getByText('Commit A')).toBeVisible()
  expect(screen.queryByText('Commit B')).toBeNull()
  requests.shift()!('Fresh A')
  expect(await screen.findByText('Fresh A')).toBeVisible()
})
