import { expect, test, type Locator, type Page } from '@playwright/test'
import { en } from '../src/i18n/locales/en'

const HARNESS = '/e2e/ime.html'

/** 从 harness 挂在 window 上的工具读出编辑器 Markdown 原文 */
async function readMarkdown(page: Page, editor: Locator): Promise<string> {
  return editor.evaluate((root) => {
    const read = (window as unknown as { __readEditorMarkdown?: (s: string) => string }).__readEditorMarkdown
    if (!read) return ''
    const marker = `e2e-${Date.now()}`
    root.setAttribute('data-e2e-read', marker)
    return read(`[data-e2e-read="${marker}"]`)
  })
}

/** 用 CDP 在可编辑区走一遍 IME：组合拼音并提交汉字 */
async function imeCommit(page: Page, editor: Locator, pinyin: string, committed: string): Promise<void> {
  if (!await editor.evaluate(element => element === document.activeElement)) await editor.click()
  const task = await editor.locator('[data-task="0"]').first().elementHandle()
  await task.evaluate(line => {
    const observer = new MutationObserver(records => {
      if (records.some(record => Array.from(record.removedNodes).includes(line))) {
        observer.disconnect()
        line.setAttribute('data-detached', 'true')
      }
    })
    observer.observe(line.parentNode!, { childList: true })
  })
  async function checkFrame() {
    const stable = await task.evaluate(async line => {
      await new Promise(requestAnimationFrame)
      const box = getComputedStyle(line, '::before')
      return line.isConnected && !line.hasAttribute('data-detached') &&
        line.getAttribute('data-task') === '0' && box.content === '""' &&
        parseFloat(box.width) > 0 && box.visibility === 'visible'
    })
    expect(stable, 'IME must keep the original task row and checkbox mounted').toBe(true)
  }
  const client = await page.context().newCDPSession(page)
  for (const text of [pinyin[0], pinyin.slice(0, 3), pinyin, committed]) {
    await client.send('Input.imeSetComposition', {
      text, selectionStart: text.length, selectionEnd: text.length,
    })
    await checkFrame()
  }
  await client.send('Input.insertText', { text: committed })
  await client.send('Input.imeSetComposition', { text: '', selectionStart: 0, selectionEnd: 0 })
  await checkFrame()
  await checkFrame()
  await client.detach()
}

/** 在编辑器末尾按回车，续出下一个列表项 */
async function pressEnter(page: Page, editor: Locator): Promise<void> {
  await editor.press('Enter')
}

test.describe('Chromium 真实 IME 事件', () => {
  test.beforeEach(async ({ page }) => {
    await page.goto(HARNESS)
    await page.waitForFunction(() => typeof (window as unknown as { __readEditorMarkdown?: unknown }).__readEditorMarkdown === 'function')
  })

  test('描述编辑器：空任务项中文上屏后保留复选框，回车续出第二项', async ({ page }) => {
    const section = page.getByTestId('desc-section')
    await section.getByRole('button', { name: en.card.descEdit }).click()
    const editor = section.getByRole('textbox', { name: en.card.field.description })
    await expect(editor).toBeVisible()

    await imeCommit(page, editor, 'zhongwen', '中文')
    await expect(editor.locator('[data-task="0"]')).toBeVisible()
    await expect.poll(async () => readMarkdown(page, editor)).toBe('- [ ] 中文')

    await pressEnter(page, editor)
    await expect.poll(async () => readMarkdown(page, editor)).toBe('- [ ] 中文\n- [ ] ')
    await expect(editor.locator('[data-task="0"]')).toHaveCount(2)
  })

  test('手动输入任务记号后连续两次中文上屏，原任务行和光标保持稳定', async ({ page }) => {
    const editor = page.getByRole('textbox', { name: en.card.comment.title })
    await editor.press('ControlOrMeta+a')
    await editor.press('Backspace')
    await editor.pressSequentially('- [ ] ')
    await expect.poll(() => readMarkdown(page, editor)).toBe('- [ ] ')
    await imeCommit(page, editor, 'zhongwen', '中文')
    await imeCommit(page, editor, 'neirong', '内容')
    await expect.poll(() => readMarkdown(page, editor)).toBe('- [ ] 中文内容')
  })

  test('评论编辑器：空任务项中文上屏后保留复选框，回车续出第二项', async ({ page }) => {
    const editor = page.getByRole('textbox', { name: en.card.comment.title })
    await expect(editor).toBeVisible()

    await imeCommit(page, editor, 'zhongwen', '中文')
    await expect(editor.locator('[data-task="0"]')).toBeVisible()
    await expect.poll(async () => readMarkdown(page, editor)).toBe('- [ ] 中文')

    await pressEnter(page, editor)
    await expect.poll(async () => readMarkdown(page, editor)).toBe('- [ ] 中文\n- [ ] ')
    await expect(editor.locator('[data-task="0"]')).toHaveCount(2)
  })
})