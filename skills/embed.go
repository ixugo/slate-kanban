// Package skills 把随服务一起发布的 agent skill 编译进二进制。
// 服务直接把它交给 agent，所以 skill 和服务端的工具集永远是同一个版本。
package skills

import (
	_ "embed"
)

// slateKanban 是编译时内嵌的 slate-kanban skill 全文。
//
//go:embed slate-kanban/SKILL.md
var slateKanban string

// SlateKanban 返回 slate-kanban skill 的全文（SKILL.md）。
// 用函数而不是公开变量，是为了让调用方拿不到可以被改写的全局状态。
func SlateKanban() string {
	return slateKanban
}

// WatchURI 是 MCP 客户端获取 Python 监听脚本的资源地址。
const WatchURI = "slate://scripts/slate-watch.py"

// CodexWatchURI 保留给已在使用这个地址的客户端。
const CodexWatchURI = "slate://scripts/codex-watch.py"

//go:embed slate-kanban/watch.py
var watchScript string

// WatchScript 返回随当前服务发布的 Python 监听脚本。
func WatchScript() string {
	return watchScript
}

// IntegrateURI 是调度 agent 获取本地 Git 合并脚本的地址。
const IntegrateURI = "slate://scripts/slate-integrate.py"

//go:embed slate-kanban/integrate.py
var integrateScript string

// IntegrateScript 返回随服务版本发布的本地 Git 合并脚本。
func IntegrateScript() string {
	return integrateScript
}

// GoRaceURI 供客户端按需读取本地竞态构建核验脚本。
const GoRaceURI = "slate://scripts/slate-go-race.py"

//go:embed slate-kanban/go_race.py
var goRaceScript string

// GoRaceScript 返回随服务发布的只读工具，避免客户端依赖源码目录。
func GoRaceScript() string {
	return goRaceScript
}

// RegenerateURI 是只读重算工具的资源地址，下载不代表授权执行。
const RegenerateURI = "slate://scripts/slate-regenerate.py"

//go:embed slate-kanban/regenerate.py
var regenerateScript string

// RegenerateScript 返回本机研发按用户授权调用的生成工具。
func RegenerateScript() string { return regenerateScript }
