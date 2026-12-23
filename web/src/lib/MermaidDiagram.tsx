import { MarkdownImage } from './MarkdownImage'
import { useContext, useEffect, useState } from 'react'
import { ThemeContext } from './theme-context'

// Mermaid has process-wide configuration. Serialize theme changes with renders.
let queue = Promise.resolve()
let sequence = 0

export function MermaidDiagram({ source }: { source: string }) {
  const theme = useContext(ThemeContext)?.resolved ?? 'light'
  const [result, setResult] = useState<{ source: string; theme: string; url?: string }>()
  useEffect(() => {
    let disposed = false
    let url: string | undefined
    queue = queue.then(async () => {
      // Do not allow Markdown to supply renderer options or override security.
      if (disposed) return
      if (source.length > 50000 || /^---/.test(source.trimStart()) || /%%\s*\{/.test(source)) throw new Error('Unsupported configuration')
      const { default: mermaid } = await import('mermaid')
      if (disposed) return
      mermaid.initialize({
        startOnLoad: false, securityLevel: 'strict', suppressErrorRendering: true,
        htmlLabels: false, theme: theme === 'dark' ? 'dark' : 'default',
      })
      const { svg } = await mermaid.render('slateMermaid' + ++sequence, source)
      if (disposed) return
      // Keep generated SVG isolated from the application DOM.
      const background = theme === 'dark' ? '#1a1b1b' : '#fff'
      const picture = svg.replace('>', `><style>svg{background:${background}}</style>`)
      url = URL.createObjectURL(new Blob([picture], { type: 'image/svg+xml' }))
      setResult({ source, theme, url })
    }).catch(() => {
      if (!disposed) setResult({ source, theme })
    })
    return () => {
      disposed = true
      if (url) URL.revokeObjectURL(url)
    }
  }, [source, theme])

  if (result?.source !== source || result.theme !== theme) return <div aria-busy className="h-24 rounded-xl bg-secondary/40" />
  if (!result.url) return <pre className="overflow-x-auto rounded-xl bg-secondary/70 p-3.5 font-mono text-xs"><code>{source}</code></pre>
  return <div className="flex justify-center overflow-auto rounded-xl bg-secondary/30 p-3">
    <MarkdownImage alt="Mermaid" src={result.url} diagram />
  </div>
}
