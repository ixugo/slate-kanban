// Real desktop service and embedded web build; only the CLI is deterministic.
// All files, Git branches and data live under an isolated temporary HOME.
import { spawn, spawnSync } from 'node:child_process'
import fs from 'node:fs'
import os from 'node:os'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const repo = path.resolve(fileURLToPath(new URL('../..', import.meta.url)))
const root = process.env.SLATE_DESKTOP_E2E_ROOT
if (!root || !process.env.SLATE_DESKTOP_E2E_PORT) throw new Error('Start via playwright.desktop.config.ts')
// Never recursively remove a user-provided directory. The runner owns only
// a freshly created, marked directory directly inside the system temp folder.
if (path.dirname(root) !== os.tmpdir() || !path.basename(root).startsWith('slate-desktop-browser-') ||
    fs.lstatSync(root).isSymbolicLink() || !fs.existsSync(path.join(root,'.slate-browser-fixture'))) {
  throw new Error('Refusing to use an unowned browser fixture directory')
}
const bin = path.join(root, 'bin')
const project = path.join(root, 'project')
fs.mkdirSync(bin, { recursive: true })
fs.mkdirSync(project, { recursive: true })
const home = path.join(root, 'home')
fs.mkdirSync(home)
const env = { ...process.env, HOME: home, USERPROFILE: home, CODEX_HOME: path.join(home, '.codex'), PATH: bin + path.delimiter + process.env.PATH }
function command(exe, args, cwd = repo, environment = env) {
  const result = spawnSync(exe, args, { cwd, env: environment, stdio: 'inherit' })
  if (result.status !== 0) throw new Error(`${exe} failed: ${result.status}`)
}
try {
  // A real repo is needed by the dispatch worktree and receipt verification.
  command('git', ['init', '-q'], project)
  command('git', ['-c','user.name=Slate E2E','-c','user.email=fixture@example.invalid','commit','--allow-empty','-qm','initial'], project)
  fs.mkdirSync(env.CODEX_HOME, { recursive: true })
  fs.writeFileSync(path.join(env.CODEX_HOME,'models_cache.json'), JSON.stringify({ models: [{ slug: 'fixture-model', visibility: 'list' }] }))
  fs.copyFileSync(path.join(repo,'web','e2e','fixtures','codex.mjs'), path.join(bin,'codex'))
  fs.chmodSync(path.join(bin,'codex'),0o700)
  const executable = path.join(root,'desktop-e2e')
  // Build with the runner's Go caches. Read-only module directories cannot
  // be cleaned up with the temporary HOME used by the desktop process.
  command('go',['test','-c','-tags','embed_web,nomsgpack','-o',executable,'./desktop'], repo, process.env)
  const child = spawn(executable,['-test.run=^TestBrowserDesktopService$','-test.v'],{cwd:repo,env,stdio:['pipe','inherit','inherit']})
  let stopping = false
  function shutdown() {
    if (stopping) return
    stopping = true
    child.stdin.end()
    setTimeout(()=>child.kill('SIGKILL'), 10_000).unref()
  }
  process.on('SIGINT',shutdown)
  process.on('SIGTERM',shutdown)
  child.on('exit',code=>{ fs.rmSync(root,{recursive:true,force:true}); process.exit(code ?? 1) })
} catch (err) {
  fs.rmSync(root,{recursive:true,force:true})
  throw err
}
