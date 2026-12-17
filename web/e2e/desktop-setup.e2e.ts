// Run with SLATE_DESKTOP_E2E_SETUP=1 npm run e2e:desktop on a clean desktop fixture.
import { expect, test } from '@playwright/test'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { en } from '../src/i18n/locales/en'

test('new installation recruits a team, creates a task and starts dispatch', async ({page,request}) => {
  const root = process.env.SLATE_DESKTOP_E2E_ROOT!
  await page.route("**/api/v1/update", route=>route.fulfill({json:{current:"0.0.1",has_update:false,can_apply:false}}))
  await page.addInitScript({content:readFileSync(join(root,'bridge.js'),'utf8')})
  await page.goto('/')
  const dialog = page.getByRole('dialog')
  await page.locator('#eng-tool').selectOption('codex')
  await expect(page.locator('#eng-tool option:checked')).toHaveText('Codex')
  await page.locator('#eng-model').fill('fixture-model')
  await dialog.getByText(en.setup.apply).click()
  await dialog.getByRole('button',{name:en.setup.enable}).click()
  await page.locator('#board-name').fill('Starter')
  await dialog.getByPlaceholder(en.boards.projectPath.placeholder).fill(join(root,'project'))
  await page.locator('#board-name').focus()
  const created = page.waitForResponse(r=>r.request().method()==='POST' && r.url().endsWith('/api/v1/boards'))
  await dialog.getByRole('button',{name:en.boards.create.submit}).click()
  const board = await (await created).json()
  expect(board.engineers.map((e:{kind:string})=>e.kind)).toEqual(['dev','review'])
  expect(board.engineers.map((e:{name:string})=>e.name)).toEqual(['Tom','Jerry'])
  await dialog.getByRole('button',{name:en.settings.team.randomName}).click()
  await dialog.getByRole('button',{name:en.common.save,exact:true}).click()
  await dialog.getByRole('button',{name:en.setup.chat}).click()
  await page.getByRole('textbox',{name:en.chat.prompt}).fill('Fixture first card')
  await page.getByRole('button',{name:en.chat.send}).click()
  await expect(page).toHaveURL(new RegExp('/b/'+board.id+'$'),{timeout:20000})
  await expect(page.getByText(en.setup.track)).toBeVisible()
  const snapshot = async () => (await request.get('/api/v1/boards/'+board.id+'/snapshot')).json()
  expect((await snapshot()).engineers).toHaveLength(3)
  await expect.poll(async()=> (await snapshot()).cards[0]?.column_id,{timeout:25000}).toBe(board.columns[2].id)
  await expect.poll(()=>{ try { return readFileSync(join(root,"calls.jsonl"),"utf8") } catch { return "" } },{timeout:25000}).toContain('"stage":"execution"')
})
