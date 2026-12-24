# AI result contracts and bounded corrections

Desktop formal dispatch advertises a compact role- and outcome-specific JSON
object. Its preferred entry is a per-process, random-path loopback MCP
`submit_result` tool, which validates and **stages** the first accepted result
in memory only. It cannot pick a card, edit a board, move a card, commit, merge,
or publish approval. The dispatcher waits for the child process to end
successfully and repeats its lease, feedback, worktree, evidence and
transactional checks before authoritative writes. The same strict role schema
validates the final JSON fallback when no submission tool was attempted.
Invalid tool calls cannot be bypassed by a second final-text channel. An
initial attempt and at most three corrections share the budget across tool
calls and resumed child processes. Exhausted tool validation actively stops
the child after flushing the error response. True process/store/permission
failures are not treated as model format errors.

The wire object has seven common fields (summary, solution, evidence, risks,
preview, screenshots, tests) and a nested result. Development ready/reported
includes task_items, replies, delivery_scope, decision_replies and
runtime_screenshot_deferral; blocked/continue contains only outcome. In review,
passed includes regression; failed includes return_kind and nonempty blockers;
waiting/blocked/continue contains only outcome. Explain external waiting in
summary/evidence rather than blockers. The host expands this disjoint union to
the canonical v2 receipt, assigning version=2 and null only for fields
inapplicable to that role/outcome. Continue still cannot claim new tests or
screenshots. Actual test IDs, revision, timing, exit, screenshots and blocker
IDs are not invented by the host; the original semantics validate them.
All nested objects reject unknown members. Explicit full v2 submissions remain
accepted under their original strict schema, including during same-session
correction. Mixed envelopes and duplicate members are rejected. The same
four-attempt budget, failed-verdict guard, and evidence gates apply to both.


| Machine contract and entry | Previous behavior | New behavior / verification |
|---|---|---|
| Optional dependency/keyword search and tag fill (`desktop/dispatch_context.go`, local Preparation MCP) | Invalid arguments could be ignored; optional no-match looked similar | Validate typed tool arguments; exact concrete error, same native session and bounded corrections; already applied fields not replayed; no match/no action or exhausted optional correction continues without a card comment. Real cycles/authorization/DB failures not corrected. `TestPreparationFormatCorrectionsCLI` and legacy preparation tests. |
| Development outcome/items/rework/scope (`hostWithBackoff`, `FinishCardWithExt`) | JSON envelope plus Markdown checklist and legacy inline scope; incomplete/invalid format sometimes only rejected after work | v2 enum, typed task_items, replies, scope and decision_replies. Both tool and fallback share required schema. Actual unfinished/unchecked work does not hand off; core still verifies coverage, IDs, evidence, fresh rework and transactional ownership. `TestStructuredReceiptNativeCLI/claude_dev_tool`, `codex_fallback`, core structured receipt tests. |
| Failure blockers and return classification (`MoveCardInput.FailedReview`) | Model-written localized line and return marker required exact parsing; failure transaction could disappear | v2 distinct structured blockers and enum return_kind passed directly to authoritative transaction, preserving real failure and feedback digest; core renders human checklist itself. Failed verdict cannot become passed in format-only correction; fresh independent continue is required. Legacy input remains compatible. `TestStructuredReceiptNativeCLI/tool_repair`, `failed_cannot_pass`, #231 tests, core structured failure tests. |
| Review regression evidence (`verifyReceiptRegression`) | Markdown `Regression file/reuse/N/A:` extraction, invalid formatting could appear to be a technical defect | Typed regression kind/path/reason selects the actual Git verification directly. Missing/invalid declarations are format issues; actual missing file, wrong revision, unchanged required fixture or missing real evidence remain verification failures. Legacy text parser confined to explicit compatibility path. `TestStructuredReceiptNativeCLI`, regression checks. |
| Delivery result/evidence/preview and runtime screenshots (`checkScreenshots`, `uploadScreenshots`) | Model authored exactly-spelled section labels, image Markdown and localized runtime labels | Typed human sections and screenshot filename/caption objects; Slate generates stable UI labels/references in a compatibility adapter, rejects reserved machine directives in prose. Limited screenshot deferral uses typed reason and server-chosen independent-review owner. The original regular file, size, freshness, actual attachments, evidence and review gates are unchanged. `TestStructuredReceiptNativeCLI` checks PNG persisted bytes, and #231 existing pass/fail image gates. |
| Test checkpoints (`TestReceiptLine`, `recordTestRuns`) | Model positioned whitespace-separated eleven fields; malformed records discovered while storing the comment | Typed tests contain named fields validated by existing authoritative semantics; a deterministic adapter generates the historical checkpoint line; no checkpoint is extracted from new prose. Legacy syntax is preflighted for every formal outcome. Actual exit/revision/test run identity and storage remain core gates. Native CLI test asserts actual stored failed TestRun; core receipt tests. |
| Human decisions (`closeDecisions`) | Literal `Slate decision` line parsed from prose; rejection discovered only in transaction | Typed decision_replies bind current pending IDs, validate concrete text and use same authoritative transactional completion/metadata. New prose cannot add decisions. Legacy explicit parser retained. Native CLI and core typed transaction tests. |
| Continue/blocked/waiting, all formal role outputs | JSON role ambiguity, repeated host retry for malformed values | Role-specific enum, only legitimate handoff fields for each outcome, no silent malformed output; continue resumes same native review/development and requires real next action, never upgrades a failed result during receipt-only correction. Actual process/network/permission/DB faults preserve their own cause, separate from format corrections. Native CLI mixed-budget, invalid_json, process_fault, exhaust, and existing continuation/feedback tests. |
| Conversation task-card mode / watch batch | Separate real model outputs with machine consequences | Covered by their own scoped batch or strict JSON contracts, not forced into the desktop worker schema. |
| Native CLI stream/envelope, usage reports, Git integration and deterministic recipe script stdout | Machine protocol output, not model prose | Do not ask a model to correct infrastructure or script protocol errors. Handle as actual execution failures, preserve established recovery and authorization. |

Compatibility boundary: core and historical UI still read stable legacy
comment labels. For new structured inputs these labels are derived from validated
fields, not interpreted from arbitrary model prose. Typed blockers, replies,
return classification and decisions are carried directly to the core
transaction; typed regression entries go directly to Git checks. Test and
screenshot labels are deterministic adapters to the existing evidence readers,
which continue checking all actual evidence. A model cannot insert reserved
labels/checklists into new human-only fields. History is preserved and existing
legacy explicit API/tool clients remain compatible.

Validation uses only synthetic local CLI processes, temporary Git/SQLite
fixtures and loopback HTTP, not paid models, real workspaces or external MCP
servers. To exercise the formal and optional preparation contracts:

```sh
go test ./desktop ./internal/web/mcpapi ./internal/core/kanban -run 'Test(ProjectedReceipt|StructuredReceipt|ResultTool|PreparationFormatCorrectionsCLI|ReviewDigestRolling|DispatchReviewReceiptPublication)' -skip Webhook -count=1
```

Watch uses the strict receipt schema and resumes the original native session
only for supported safe read-only correction hosts (Codex, Claude, Pi/OMP).
Cursor, OpenCode and custom commands fail closed when continuation permissions
cannot be proven, preserve the pending cursor, and show the diagnostic instead
of issuing another business dispatch. Chat task batches use their own
`submit_task_batch` scoped tool and validate the complete batch before writes;
the nonce and board scope prevent unrelated chat from creating cards. A fourth malformed in-process submission flushes its precise diagnostic then actively terminates the child, just like formal receipts; it cannot keep burning tokens in an unbounded correction loop.

Explicit user/project baseline directives (including legacy `基础分支：...`)
and local Git configuration are not AI result protocols. Preserve their
existing precedence and strict local ref/commit checks; never infer a new
target from a model merely mentioning a branch. A pinned task keeps the
original target and full SHA. Review and integration still recheck the
actual checked-out target and recorded ancestor before publishing.
Likewise auto visual detection is an existing conservative safety check that
can require additional runtime evidence, not a source of a passing verdict.
