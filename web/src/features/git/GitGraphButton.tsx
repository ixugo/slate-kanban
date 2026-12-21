import { GitBranchIcon } from 'lucide-react'
import { Link } from 'react-router-dom'
import { useDesktopApp } from '@/app/desktopApp'
import { Button } from '@/components/ui/button'
import type { Board } from '@/lib/api/types'

export function GitGraphButton({ board }: { board: Pick<Board, 'id' | 'name'> }) {
  const desktop = useDesktopApp()
  if (!desktop || !window.slateDesktopServer?.graphPath) return null
  return (
    <Button asChild variant="ghost" size="icon-sm" className="shrink-0 text-muted-foreground">
      <Link data-reveal="project-graph" to={'/b/' + board.id + '/git'} state={{ fromSlate: true }} aria-label={'Git Graph · ' + board.name}>
        <GitBranchIcon />
      </Link>
    </Button>
  )
}
