// The desktop shell embeds the same rounded Slate SVGs from web/icons.
const files = import.meta.glob<string>('../../icons/*.svg', { eager: true, query: '?url', import: 'default' })
type Glyph = 'sidebar' | 'chat' | 'review' | 'projects' | 'folder' | 'agents' | 'schedules' | 'usage' | 'plus' | 'settings' | 'update'

export function MenuIcon({ name, small = false }: { name: Glyph; small?: boolean }) {
  const mask = `url("${files[`../../icons/${name}.svg`]}") center / contain no-repeat`
  return <span aria-hidden className={small ? 'size-[18px] shrink-0 bg-current' : 'size-5 shrink-0 bg-current'}
    style={{ mask, WebkitMask: mask }} />
}
