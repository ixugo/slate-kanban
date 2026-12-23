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
test('Markdown renders Chinese Mermaid flowcharts and preserves invalid diagrams as code', async ({page}) => {
  const chart = `flowchart TD
    A["用户：打开单聊或群聊"] --> B{"用户要进行什么操作"}
    B -->|引用回复| C["用户：在会话中发送引用回复"]
    C --> D["系统：将回复归入最初原消息的话题"]
    B -->|查看话题| E["用户：点击引用预览或回复数"]
    D --> E
    E --> F["系统：打开底部话题面板"]
    F --> G["系统：展示原消息状态和已有回复"]
    G --> H{"用户要进行什么操作"}
    H -->|发起新回复| J{"话题原消息是否可用"}
    J -->|原消息可用| K["系统：发送话题回复"]
    J -->|原消息已撤回、删除或不可用| I["系统：拦截发送、提示原因并保留草稿"]
    H -->|点击定位原消息| P{"话题原消息是否可定位"}
    P -->|原消息可定位| L["系统：关闭底部话题面板"]
    L --> M["系统：滚动并高亮原消息"]
    P -->|原消息不可定位| Q["系统：提示原因并保留当前话题"]`
  const markdown = ['```mermaid', chart, '```', '```mermaid', 'bad chart', '```', '```ts', 'const a = 1', '```'].join('\n')
  await page.goto(HARNESS + '?description=' + encodeURIComponent(markdown))
  const image = page.getByAltText('Mermaid')
  await expect(image).toBeVisible({ timeout: 20000 })
  await image.evaluate(el => (el as HTMLImageElement).decode())
  const svg = await image.evaluate(el => fetch((el as HTMLImageElement).src).then(r => r.text()).then(xml => new DOMParser().parseFromString(xml, "image/svg+xml").documentElement.textContent))
  expect(svg).toContain('打开单聊或群聊')
  expect(svg).toContain('提示原因并保留当前话题')
  await expect(page.locator('pre code')).toHaveText(['bad chart', 'const a = 1'])
})
