// Keep provider IDs untouched for profile storage and CLI calls.
export function modelLabel(id: string) {
  if (id.includes('/') || !/^(gpt|claude|gemini|grok|qwen|deepseek|astra|codex)\b/i.test(id)) return id
  return id.replace(/^gpt\b/i, 'GPT').replace(/-(?!\d)/g, ' ')
    .replace(/(^| )[a-z]/g, letter => letter.toUpperCase())
}

export function skillParts(text: string, names: string[]) {
  if (!names.length) return [text]
  const choices = names.map(name => name.replace(/[.*+?^${}()|[\]\\]/g, '\\$&'))
  return text.split(new RegExp('(?<!\\S)(/(?:' + choices.join('|') + '))(?=$|[\\s，。！？、,!?;:])', 'gu'))
}
