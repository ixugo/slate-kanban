// Playwright 跑看板键盘拖拽回归时启动的临时 Slate 服务：独立配置目录和 SQLite，不占本机 7070。

import { spawn, spawnSync } from 'node:child_process'
import fs from 'node:fs'
import os from 'node:os'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const root = path.resolve(fileURLToPath(new URL('../..', import.meta.url)))
const port = Number(process.env.SLATE_E2E_PORT || 18773)
const confDir = fs.mkdtempSync(path.join(os.tmpdir(), 'slate-board-e2e-'))
const configPath = path.join(confDir, 'config.toml')

const dbPath = path.join(confDir, 'data.db').replaceAll('\\', '/')

/**
 * 写出最小配置：只绑本机、免口令、库文件落在临时目录里。
 * ConfigVersion 和 Dsn 必须写明，缺了会被当成旧配置升级，数据库就指到用户目录的正式库。
 */
fs.writeFileSync(
  configPath,
  `ConfigVersion = 1

[Server.HTTP]
Host = "127.0.0.1"
Port = ${port}
Timeout = "30s"
Passcode = ""

[Data]
resource_dir = "${path.join(confDir, 'resource').replaceAll('\\', '/')}"

[Data.Database]
Dsn = "${dbPath}"

[Log]
dir = "${path.join(confDir, 'logs').replaceAll('\\', '/')}"
level = "error"
`,
  'utf8',
)

/** 退出时停掉子进程并删掉临时目录 */
function shutdown(child, signal) {
  if (!child.killed) child.kill(signal)
  fs.rmSync(confDir, { recursive: true, force: true })
}

const env = {
  ...process.env,
  // 就算配置被误读，也只会落到临时目录，不会碰用户的正式库
  HOME: confDir,
  USERPROFILE: confDir,
  GOCACHE: process.env.GOCACHE ?? path.join(os.homedir(), 'Library', 'Caches', 'go-build'),
}
// 先编译成独立可执行文件再启动：用 go run 的话，停止脚本时服务进程会残留并占着端口
const binary = path.join(confDir, 'slate-e2e')
const build = spawnSync('go', ['build', '-tags', 'embed_web,nomsgpack', '-o', binary, '.'], { cwd: root, stdio: 'inherit', env })
if (build.status !== 0) {
  fs.rmSync(confDir, { recursive: true, force: true })
  process.exit(build.status ?? 1)
}
const child = spawn(binary, ['-conf', confDir], { cwd: root, stdio: 'inherit', env })

for (const signal of ['SIGINT', 'SIGTERM']) {
  process.on(signal, () => shutdown(child, signal))
}
child.on('exit', (code) => {
  shutdown(child, 'SIGTERM')
  process.exit(code ?? 1)
})