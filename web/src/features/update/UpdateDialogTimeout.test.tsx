import { screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { expect, it, vi } from 'vitest'
import { installFakeApi } from '@/test/fakeApi'
import { renderApp } from '@/test/renderApp'
import { en } from '@/i18n/locales/en'
import UpdateDialog from './UpdateDialog'

vi.mock('./useReloadAfterRestart',()=>({useReloadAfterRestart:(enabled:boolean)=>enabled}))

it('lets the user close the update dialog and handle a restart timeout manually',async()=>{
  installFakeApi({'POST /api/v1/update':{version:'v2.0.0',restarting:true}})
  const close=vi.fn()
  renderApp(<UpdateDialog info={{current:'v1.0.0',latest:'v2.0.0',has_update:true,can_apply:true,notes:'',url:''}} onClose={close}/>)
  await userEvent.click(screen.getByRole('button',{name:en.update.now}))
  await screen.findByText('Updated to v2.0.0. Restart Slate, then refresh the page.')
  await userEvent.keyboard('{Escape}')
  expect(close).toHaveBeenCalledOnce()
})
