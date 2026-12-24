package desktop

import "strings"

// Embedded in each formal host prompt so it also works in shipped builds and
// independent worktrees. It is opt-in only for status-only verification
// commands, never a global wrapper around Bash or an agent's tool stream.
const quietCheckShell = `log=$(mktemp /tmp/slate-check.XXXXXXXX) || exit 125
"$@" >"$log" 2>&1
status=$?
if [ "$status" -eq 0 ]; then
  printf "PASS (exit 0); full log: %s\n" "$log"
else
  printf "FAIL (exit %s); full log: %s\n" "$status" "$log"
  bytes=$(wc -c <"$log") || bytes=0
  if [ "$bytes" -le 16384 ] && [ "$bytes" -gt 0 ]; then
    cat "$log"
  elif [ "$bytes" -gt 16384 ]; then
    head -c 8192 "$log"
    printf "\n[Middle omitted; inspect only relevant ranges from the full log.]\n"
    tail -c 8192 "$log"
  fi
fi
exit "$status"`

func quietCheckInstruction() string {
	return `Tool output budget: for test/build/lint/check commands whose only needed result is exit status, avoid feeding successful full stdout/stderr into the model. On POSIX shells use the following exact optional wrapper (replace example command and args; keep arguments separately quoted):
sh -c '` + strings.ReplaceAll(quietCheckShell, "'", "'\"'\"'") + `' slate-check go test ./...
It returns the command exit status, prints one success line and retains full output in an external temp log; on failure it prints diagnostic excerpts (up to 16 KiB plus headers) and the full log path. Read relevant ranges only if needed to diagnose or support required evidence. Never use this wrapper for read/grep/find/git diff, commands whose actual stdout is business data, or commands requiring interaction; on other shells use equivalent native redirection. Preserve test evidence and do not claim a test passed from a wrapper failure.
Context management: consider the actual current context occupancy or estimated next prompt, not cumulative token billing. At 70% of a known context window, use native context compaction only if your host exposes a supported safe operation. Keep task requirements, unresolved blockers, user decisions, verified evidence IDs, current worktree and next step. If no in-session compaction is available, avoid sending more repeated or unneeded logs; finish the current bounded action and preserve the workspace/receipt. Never terminate or restart yourself just to compact context. Slate compacts eligible historical card comments at handoff; do not paste the same old reports again.`
}
