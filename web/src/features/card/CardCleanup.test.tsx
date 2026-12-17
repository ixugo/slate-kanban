import { afterEach, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { en } from '@/i18n/locales/en'
import { CardCleanup } from './CardCleanup'

const card = { id: 42, done: true, pending_acceptance: true, merged_commits: ['5321d7'] }

afterEach(() => { vi.unstubAllGlobals() })

it.each(['cleaned', 'unknown'])('hides the entire cleanup panel for %s', async status => {
  vi.stubGlobal('slateLocalCleanup', '/cleanup')
  const json = vi.fn().mockResolvedValue({status})
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue({ok:true, json}))
  const {container} = render(<CardCleanup card={card} />)
  expect(container).toBeEmptyDOMElement()
  await waitFor(() => expect(json).toHaveBeenCalled())
  expect(container).toBeEmptyDOMElement()
})

it.each(['pending','blocked'])('shows %s until retry succeeds', async status => {
  vi.stubGlobal('slateLocalCleanup', '/cleanup')
  vi.stubGlobal('fetch', vi.fn().mockResolvedValueOnce(Response.json({status})).mockResolvedValueOnce(Response.json({status:'cleaned'})))
  render(<CardCleanup card={card} />)
  expect(await screen.findByText('5321d7')).toBeVisible()
  fireEvent.click(screen.getByRole('button', {name:en.card.cleanup.retry}))
  await waitFor(() => expect(screen.queryByText('5321d7')).toBeNull())
})
