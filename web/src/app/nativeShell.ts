// MyGo's trusted host explicitly opts in at document start. Ordinary browsers and
// the Wails comparison build keep the full React shell.
export interface NativeShellAction { kind: string; value?: string }

declare global {
  interface Window {
    slateNativeShell?: boolean
    mygo?: {
      call: (method: string, ...args: unknown[]) => Promise<unknown>
      on: (event: string, listener: (action: NativeShellAction) => void) => () => void
    }
  }
}

export const isNativeShell = () => window.slateNativeShell === true && Boolean(window.mygo)
