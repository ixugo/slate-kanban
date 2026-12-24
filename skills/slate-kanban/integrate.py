#!/usr/bin/env python3
"""Integrate the exact commits approved for a local Slate task."""

import argparse
import contextlib
import ctypes
import hashlib
import json
import os
from pathlib import Path
import re
import secrets
import shutil
import stat
import subprocess
import sys
import tempfile


# 限制回执与评论长度，优先给出排序后的前十个共改文件。
SHARED_PATH_LIMIT = 10
# 与桌面端生成的卡片提交标题保持一致。
MAX_COMMIT_SUBJECT = 72
AUTO_ARCHIVE_MAX_PATHS = 4096
AUTO_ARCHIVE_MAX_BYTES = 128 * 1024 * 1024
AUTO_ARCHIVE_LIMIT = "automatic archive exceeds safety limit; use manual cleanup"


class IntegrationError(Exception):
    pass


def git_environment():
    # A host invoked from another checkout may export these variables.
    inherited = {"GIT_DIR", "GIT_COMMON_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_PREFIX"}
    return {key: value for key, value in os.environ.items() if key not in inherited}


def git(path, *args, check=True, index=None, raw=False):
    env = git_environment()
    if index is not None:
        env["GIT_INDEX_FILE"] = str(index)
    result = subprocess.run(
        ["git", "-C", str(path), "--no-replace-objects", *args],
        capture_output=True, text=not raw, env=env,
    )
    if result.returncode and check:
        detail = result.stderr.strip() or result.stdout.strip()
        if raw:
            detail = os.fsdecode(detail)
        raise IntegrationError(f"git {args[0]}: {detail}")
    if result.returncode != 0:
        return None
    return result.stdout if raw else result.stdout.rstrip("\n")


@contextlib.contextmanager
def lock_index(path, receipt=None, receipt_path=None, *, expected_gitdir=None):
    index = Path(git(path, "rev-parse", "--path-format=absolute", "--git-path", "index"))
    if expected_gitdir is not None and index.parent != Path(expected_gitdir):
        raise IntegrationError("task worktree index points to another Git registration")
    lock_path = index.with_name(index.name + ".lock")
    if receipt is None:
        try:
            lock_path.touch(exist_ok=False)
        except FileExistsError as error:
            raise IntegrationError(f"another Git operation holds the index: {path}") from error
        try:
            yield index
        finally:
            lock_path.unlink(missing_ok=True)
        return

    # Automatic cleanup is interruptible. Journal a random ownership token
    # before acquiring this synthetic index lock; a later process may clear
    # ONLY a lock whose content proves Slate owns it. The repository flock
    # remains held throughout, so no other Slate process can be using it.
    previous = receipt.get("cleanup_index_lock", {})
    if path_present(lock_path):
        if (previous.get("path") != str(lock_path) or not previous.get("token")
                or lock_path.is_symlink() or not lock_path.is_file()
                or lock_path.stat().st_size > 128
                or lock_path.read_bytes() != previous["token"].encode()):
            raise IntegrationError(f"another Git operation holds the index: {path}")
        lock_path.unlink()
    token = "Slate cleanup " + secrets.token_hex(24)
    receipt["cleanup_index_lock"] = {"path": str(lock_path), "token": token}
    write_receipt(receipt_path, receipt)
    try:
        with lock_path.open("xb") as handle:
            handle.write(token.encode())
            handle.flush()
            os.fsync(handle.fileno())
    except FileExistsError as error:
        raise IntegrationError(f"another Git operation holds the index: {path}") from error
    try:
        yield index
    finally:
        if (lock_path.is_file() and not lock_path.is_symlink()
                and lock_path.stat().st_size <= 128 and lock_path.read_bytes() == token.encode()):
            lock_path.unlink()
        receipt.pop("cleanup_index_lock", None)
        write_receipt(receipt_path, receipt)


@contextlib.contextmanager
def prepared_ref_update(path, state, command):
    # Git owns the reference locks and discards an uncommitted transaction on EOF.
    with tempfile.TemporaryFile(mode="w+t") as errors:
        with subprocess.Popen(
            ["git", "-C", str(path), "--no-replace-objects", "-c", f"core.hooksPath={state / 'no-hooks'}",
             "update-ref", "--stdin"],
            stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=errors, text=True, env=git_environment(),
        ) as process:
            def execute(message, *expected):
                try:
                    process.stdin.write(message)
                    process.stdin.flush()
                    if all(process.stdout.readline().strip() == reply for reply in expected):
                        return
                except BrokenPipeError:
                    pass
                process.stdin.close()
                process.wait()
                errors.seek(0)
                raise IntegrationError(f"Git reference transaction failed: {errors.read().strip()}")

            try:
                execute(f"start\n{command}\nprepare\n", "start: ok", "prepare: ok")
                yield
                execute("commit\n", "commit: ok")
            finally:
                if not process.stdin.closed:
                    process.stdin.close()


def worktrees(project):
    output = git(project, "worktree", "list", "--porcelain", "-z")
    return [dict(field.split(" ", 1) if " " in field else (field, "") for field in row.split("\0"))
            for row in output.rstrip("\0").split("\0\0")]


def require_clean(path, include_ignored=False):
    args = ["status", "--porcelain=v1", "-z", "--untracked-files=all", "--ignore-submodules=none"]
    if include_ignored:
        args.append("--ignored=matching")
    if git(path, *args):
        raise IntegrationError(f"worktree has changes: {path}")
    require_idle_git(path)


def require_idle_git(path):
    operations = ("CHERRY_PICK_HEAD", "MERGE_HEAD", "REVERT_HEAD", "rebase-merge", "rebase-apply", "sequencer", "BISECT_START")
    if any(Path(git(path, "rev-parse", "--path-format=absolute", "--git-path", name)).exists() for name in operations):
        raise IntegrationError(f"a Git operation is in progress: {path}")


def require_visible_index_entries(path):
    # Git emits lowercase tags for assume-unchanged and S for skip-worktree.
    entries = git(path, "ls-files", "-v", "-z", raw=True)
    for entry in entries.split(b"\0"):
        tag = entry[:1]
        if tag == b"S" or tag.islower():
            name = os.fsdecode(entry[2:])
            raise IntegrationError(f"task worktree index can hide local changes for {name!r}")


def is_ancestor(project, before, after):
    return git(project, "merge-base", "--is-ancestor", before, after, check=False) is not None


@contextlib.contextmanager
def repository_lock(path):
    with path.open("a+b") as handle:
        if os.name == "nt":
            import msvcrt
            handle.seek(0)
            try:
                msvcrt.locking(handle.fileno(), msvcrt.LK_NBLCK, 1)
            except OSError as error:
                raise IntegrationError("another Slate integration is running") from error
        else:
            import fcntl
            try:
                fcntl.flock(handle, fcntl.LOCK_EX | fcntl.LOCK_NB)
            except BlockingIOError as error:
                raise IntegrationError("another Slate integration is running") from error
        # Closing the handle also releases the lock if the integration is interrupted.
        yield


def write_receipt(path, data):
    with tempfile.NamedTemporaryFile(mode="w", dir=path.parent, delete=False, encoding="utf-8") as handle:
        temporary = Path(handle.name)
        try:
            json.dump(data, handle)
            handle.flush()
            os.fsync(handle.fileno())
        except BaseException:
            temporary.unlink()
            raise
    try:
        temporary.replace(path)
    finally:
        temporary.unlink(missing_ok=True)


def source_worktree(project, branch_ref, task_path):
    matches = [row for row in worktrees(project) if row.get("branch") == branch_ref]
    if not matches:
        if task_path.exists():
            raise IntegrationError("expected task worktree path is occupied")
        return None
    if len(matches) != 1 or Path(matches[0]["worktree"]).resolve() != task_path:
        raise IntegrationError("branch is checked out outside the task's dedicated worktree")
    if "locked" in matches[0] or "prunable" in matches[0]:
        raise IntegrationError("task worktree is locked or missing")
    return matches[0]


def card_evidence(args, project, expected, base, head, receipt=None):
    card = json.loads(args.card_json.read_text(encoding="utf-8"))
    fields = {"id": args.card_id, "key": args.key, "branch": args.branch, **expected}
    if any(card.get(k) != v for k, v in fields.items()):
        raise IntegrationError("card does not confirm this review and task state")
    full_line = f"Slate review: {base}..{head}"
    short_line = f"Slate review: {base[:6]}..{head[:6]}"
    for comment in card.get("comments", []):
        if comment.get("id") != args.approval or comment.get("author_kind") != "agent":
            continue
        lines = comment.get("body", "").splitlines()
        if receipt is not None:
            # A receipt already binds this line to exact OIDs. New Git objects
            # may make a prefix ambiguous, and cleanup can remove the source.
            recorded_line = receipt.get("approval_line", full_line)
            if recorded_line in (full_line, short_line) and recorded_line in lines:
                return recorded_line
        elif full_line in lines:
            return full_line
        elif short_line in lines:
            for sha in (base, head):
                prefix = sha[:6]
                matches = git(project, "rev-parse", f"--disambiguate={prefix}").splitlines()
                if matches != [sha] or git(project, "cat-file", "-t", sha) != "commit":
                    raise IntegrationError(f"approval prefix {prefix} does not uniquely identify the reviewed commit")
            return short_line
        break
    raise IntegrationError("card does not contain the approval for these exact commits")


def apply(args, project, state, receipt_path, task_path, branch_ref):
    receipt = json.loads(receipt_path.read_text(encoding="utf-8")) if receipt_path.exists() else None
    approval_line = card_evidence(args, project, {"done": False, "claim_active": True},
                                  args.base, args.reviewed_head, receipt)
    require_idle_git(project)
    require_visible_index_entries(project)
    target_ref = git(project, "symbolic-ref", "-q", "HEAD")
    card = json.loads(args.card_json.read_text(encoding="utf-8"))
    if not card.get("target_branch") or not re.fullmatch(r"(?:[0-9a-f]{40}|[0-9a-f]{64})", card.get("base_sha", "")):
        if receipt is None or receipt.get("target_ref") != target_ref:
            raise IntegrationError("missing original task baseline; preserve worktree and verify target")
    elif target_ref != "refs/heads/" + card["target_branch"]:
        raise IntegrationError("checked-out branch differs from the recorded task target")
    if card.get("base_sha") and not is_ancestor(project, card["base_sha"], target_ref):
        raise IntegrationError("recorded baseline is no longer on target branch")
    before = git(project, "rev-parse", "--verify", target_ref)
    if target_ref == branch_ref:
        raise IntegrationError("task branch is checked out in the main worktree")
    source = source_worktree(project, branch_ref, task_path)
    if source is None or source["HEAD"] != args.reviewed_head:
        raise IntegrationError("task worktree no longer points at the reviewed commit")
    require_clean(task_path)
    requested = {"branch": args.branch, "base": args.base, "reviewed_head": args.reviewed_head,
                 "approval": args.approval, "card_id": args.card_id, "key": args.key, "target_ref": target_ref}

    if receipt is not None:
        if receipt.get("pending_stash"):
            raise IntegrationError(f"inspect and restore local stash {receipt['pending_stash']} before retrying")
        if any(receipt.get(k) != v for k, v in requested.items()):
            raise IntegrationError("saved integration belongs to different review evidence")
        if is_ancestor(project, receipt["head"], before):
            return receipt
        if args.recover_only:
            raise IntegrationError("legacy approval recovery requires an already published receipt")
        if receipt["before"] != before:
            raise IntegrationError("main branch changed after staging; inspect the saved integration")
    else:
        if args.recover_only:
            raise IntegrationError("legacy approval recovery requires an already published receipt")
        if not is_ancestor(project, args.base, before) or not is_ancestor(project, args.base, args.reviewed_head):
            raise IntegrationError("recorded task base must be an ancestor of both branches")
        if is_ancestor(project, args.reviewed_head, before):
            raise IntegrationError("reviewed head already integrated without a saved receipt")
        history = f"{args.base}..{args.reviewed_head}"
        if git(project, "rev-list", "--merges", history):
            raise IntegrationError("task contains merge commits; a linear reviewed range is required")
        receipt = stage(project, state, {**requested, "approval_line": approval_line},
                        before, receipt_path, card.get("title"))

    # 在暂存本地修改之前验证最终候选，恢复已发布的回执时不重复执行。
    if args.check_candidate:
        print("SLATE_CANDIDATE " + receipt["head"], flush=True)
        if sys.stdin.readline().strip() != "verified":
            raise IntegrationError("candidate verification failed")
    with preserve_local_work(project, receipt, receipt_path):
        publish(project, state, receipt, branch_ref, args.check_publication)
    return receipt


# 用临时检出验证同一文件的本地修改能按原暂存状态恢复，避免合入后才发现冲突。
def check_restore(project, path, head, oid, status):
    with tempfile.TemporaryDirectory(prefix="restore-", dir=path.parent) as parent:
        trial = Path(parent) / "worktree"
        hooks = f"core.hooksPath={path.parent / 'no-hooks'}"
        git(project, "-c", hooks, "worktree", "add", "--detach", "--quiet", str(trial), head)
        try:
            git(trial, "-c", hooks, "-c", "rerere.enabled=false", "stash", "apply", "--index", oid)
            if git(trial, "status", "--porcelain=v1", "-z", "--untracked-files=all", "--ignore-submodules=none") != status:
                raise IntegrationError("restored paths or staging state changed")
        except IntegrationError as error:
            raise IntegrationError(f"worktree has changes that cannot be safely restored: {error}") from error
        finally:
            git(project, "worktree", "remove", "--force", str(trial))


# 保存并按本次对象恢复主工作区改动，保留其他 stash 和暂存状态。
@contextlib.contextmanager
def preserve_local_work(project, receipt, path):
    require_idle_git(project)
    require_visible_index_entries(project)
    before, head = receipt["before"], receipt["head"]
    if (git(project, "symbolic-ref", "-q", "HEAD") != receipt["target_ref"]
            or git(project, "rev-parse", "HEAD") != before):
        raise IntegrationError("main branch changed during staging")
    status = git(project, "status", "--porcelain=v1", "-z", "--untracked-files=all", "--ignore-submodules=none")
    if not status:
        yield
        return
    # 仅同路径的普通跟踪文件可预演恢复。新增、删除、目录和大小写碰撞保持原样。
    local = set()
    for args in (("diff", "--name-only", "--no-renames", "-z"),
                 ("diff", "--cached", "--name-only", "--no-renames", "-z"),
                 ("ls-files", "--others", "--exclude-standard", "-z")):
        local.update(filter(None, git(project, *args).split("\0")))
    changed = git(project, "diff", "--name-only", "--no-renames", "-z", before, head).split("\0")
    overlap = False
    tracked = set(git(project, "diff", "--diff-filter=M", "--name-only", "--no-renames", "-z", before, head).split("\0"))
    for name in local:
        if name in tracked:
            overlap = True
            continue
        key = name.casefold() + "/"
        if any(key.startswith(item.casefold() + "/") or (item.casefold() + "/").startswith(key)
               for item in changed if item):
            raise IntegrationError(f"worktree has changes overlapping integration: {name}")
    marker = "Slate-" + os.urandom(12).hex()
    git(project, "stash", "push", "-u", "-m", marker)
    oid = git(project, "rev-parse", "refs/stash")
    if not git(project, "log", "-1", "--format=%s", oid).endswith(marker):
        raise IntegrationError(f"stash changed concurrently, inspect {marker}")
    try:
        receipt["pending_stash"] = oid
        write_receipt(path, receipt)
        if overlap:
            check_restore(project, path, head, oid, status)
        yield
    finally:
        if (git(project, "symbolic-ref", "-q", "HEAD", check=False) != receipt["target_ref"]
                or git(project, "rev-parse", "HEAD") not in (before, head)):
            raise IntegrationError(f"branch changed, restore stash {oid} manually")
        try:
            require_clean(project)
            git(project, "stash", "apply", "--index", oid)
        except IntegrationError as error:
            raise IntegrationError(f"local changes retained in stash {oid}, inspect before retry: {error}") from error
        del receipt["pending_stash"]
        write_receipt(path, receipt)
        if git(project, "rev-parse", "refs/stash", check=False) == oid:
            git(project, "stash", "drop", "stash@{0}")


def publish(project, state, receipt, branch_ref, check_publication=False):
    target_ref, before, head = (receipt[key] for key in ("target_ref", "before", "head"))
    with lock_index(project) as index:
        synchronized = False
        try:
            # Updating HEAD locks both the symbolic reference and its referent. Verify the
            # exact symbolic target after prepare, while a concurrent switch cannot change it.
            command = f"update HEAD {head} {before}\nverify {branch_ref} {receipt['reviewed_head']}"
            # 发布时同时保存已审历史，清理任务分支后仍能追溯返工记录。
            if "review_ref" in receipt:
                ref = receipt["review_ref"]
                action = "verify" if git(project, "rev-parse", "--verify", ref, check=False) else "create"
                command += f"\n{action} {ref} {receipt['reviewed_head']}"
            with prepared_ref_update(project, state, command):
                if git(project, "symbolic-ref", "-q", "HEAD", check=False) != target_ref:
                    raise IntegrationError("main branch changed during staging")
                require_clean(project)
                protect_ignored_paths(project, before, head)
                if check_publication:
                    print("SLATE_CHECK_PUBLICATION", flush=True)
                    if sys.stdin.readline().strip() != "publish":
                        raise IntegrationError("publication authorization revoked")
                    require_clean(project)
                with tempfile.TemporaryDirectory(prefix="slate-index-", dir=index.parent) as temporary:
                    candidate = Path(temporary) / "index"
                    shutil.copyfile(index, candidate)
                    synchronized = True
                    # Use Git's two-tree safety checks for tracked and untracked files.
                    git(project, "read-tree", "-m", "-u", before, head, index=candidate)
                    candidate.replace(index)
        except (IntegrationError, OSError) as error:
            if synchronized:
                raise IntegrationError("Publishing may have changed the main worktree or index. "
                                       f"Inspect them before retrying. {error}") from error
            raise

    target = git(project, "rev-parse", "--verify", target_ref)
    if not is_ancestor(project, head, target):
        raise IntegrationError("target branch does not contain the staged integration")


def protect_ignored_paths(project, before, head):
    # Unlike merge --no-overwrite-ignore, read-tree may replace ignored paths.
    ignored = git(project, "ls-files", "--others", "--ignored", "--exclude-standard", "--directory", "-z")
    if not ignored:
        return
    changed = git(project, "diff", "--name-only", "--no-renames", "-z", before, head, "--")
    ignore_case = git(project, "config", "--bool", "core.ignoreCase", check=False) == "true"
    changed_paths = changed.rstrip("\0").split("\0")
    if ignore_case:
        changed_paths = [path.casefold() for path in changed_paths]
    for path in ignored.rstrip("\0").split("\0"):
        candidate = path.rstrip("/")
        if ignore_case:
            candidate = candidate.casefold()
        if any(candidate == changed or candidate.startswith(changed + "/")
               or changed.startswith(candidate + "/") for changed in changed_paths):
            raise IntegrationError(f"ignored local path overlaps the integration: {path}")


# 提前找出两侧共同改动的路径。集合相交平均 O(n)，只将有限数量写入回执。
def shared_paths(project, base, before, reviewed):
    if before == base:
        return []
    diff = ("diff", "--name-only", "--no-renames", "-z", base)
    target = set(git(project, *diff, before, "--").split("\0"))
    task = git(project, *diff, reviewed, "--").split("\0")
    return [name for name in task if name and name in target][:SHARED_PATH_LIMIT]


CONVENTIONAL = re.compile(r"^(feat|fix|docs|style|refactor|perf|test|build|ci|chore|revert)(\([^)]+\))?!?:\s+\S")


def commit_subject(key, title):
    title = title.strip().partition("\n")[0].removeprefix("chore: WIP ").removeprefix("WIP ").removeprefix(key + " ").strip()
    if not CONVENTIONAL.match(title):
        fix = re.match(r"^(fix(es)?\b|bug\b|修复|修正|修復|解决|解決|纠正)", title, re.I)
        title = ("fix: " if fix else "feat: ") + title
    return title[:MAX_COMMIT_SUBJECT]


# 单条合规提交沿用原 SHA，其余按已审文件树生成规范提交。
def squash_review(project, requested, title):
    base, head, key = (requested[k] for k in ("base", "reviewed_head", "key"))
    parent = git(project, "rev-parse", f"{head}^")
    if parent == base:
        original = git(project, "show", "-s", "--format=%s", head)
        if CONVENTIONAL.match(original) and not original.startswith("chore: WIP "):
            return head
    if not isinstance(title, str) or not title.strip():
        first = git(project, "rev-list", "--reverse", f"{base}..{head}").splitlines()[0]
        title = git(project, "show", "-s", "--format=%s", first)
    subject = commit_subject(key, title)
    if not subject.isprintable():
        raise IntegrationError("invalid task commit subject")
    return git(project, "commit-tree", f"{head}^{{tree}}", "-p", base, "-m", subject)


# 先压缩再在独立检出变基，只把一个交付提交写入新回执。
def stage(project, state, requested, before, receipt_path, title):
    shared = shared_paths(project, requested["base"], before, requested["reviewed_head"])
    with tempfile.TemporaryDirectory(prefix="stage-", dir=state) as parent:
        stage_path = Path(parent) / "worktree"
        hooks = f"core.hooksPath={state / 'no-hooks'}"
        delivery = squash_review(project, requested, title)
        git(project, "-c", hooks, "worktree", "add", "--detach", "--quiet", str(stage_path), delivery)
        try:
            # Rebase a detached copy so the approved branch and other local refs stay intact.
            # publish() performs the ff-only update under the existing HEAD and index locks.
            try:
                git(stage_path, "-c", hooks, "-c", "rerere.enabled=false", "-c", "rebase.updateRefs=false",
                    "rebase", "--reapply-cherry-picks", "--empty=keep", "--onto", before, requested["base"])
            except IntegrationError as error:
                if git(stage_path, "ls-files", "--unmerged", check=False):
                    conflicts = git(stage_path, "diff", "--name-only", "-z", "--diff-filter=U").split("\0")
                    paths = json.dumps(list(filter(None, conflicts))[:SHARED_PATH_LIMIT], ensure_ascii=False)
                    raise IntegrationError(f"rebase conflict: {paths}\n{error}") from error
                raise
            head = git(stage_path, "rev-parse", "HEAD")
            if git(stage_path, "show", "-s", "--format=%P", head) != before:
                raise IntegrationError("expected one delivery commit on top of the target")
            receipt = {**requested, "before": before, "head": head, "shared_paths": shared,
                       "merged_commits": [head[:6]]}
            if head != requested["reviewed_head"]:
                receipt["review_ref"] = f"refs/slate/reviews/{requested['card_id']}/{requested['approval']}"
            # Keep staged objects reachable across interruption before the main branch is updated.
            ref = f"refs/slate/integrations/{requested['card_id']}/{requested['approval']}"
            git(project, "update-ref", ref, head)
            receipt["staged_ref"] = ref
            write_receipt(receipt_path, receipt)
            return receipt
        finally:
            # Only this process's disposable staging worktree can be removed with force.
            git(project, "worktree", "remove", "--force", str(stage_path))


def cleanup_fence(args):
    if args.check_publication:
        print("SLATE_CHECK_PUBLICATION", flush=True)
        if sys.stdin.readline().strip() != "publish":
            raise IntegrationError("cleanup authorization revoked")


def cleanup(args, project, receipt_path, task_path, branch_ref, *, safe=False):
    if not receipt_path.exists():
        raise IntegrationError("saved integration for the approved review is missing")
    receipt = cleanup_receipt(args, project, receipt_path)
    integrated_tip(project, receipt)

    reviewed = receipt["reviewed_head"]
    tip = git(project, "rev-parse", "--verify", branch_ref, check=False)
    if safe and tip is None:
        remove_missing_cleanup_registration(project, receipt, task_path, lambda: cleanup_fence(args))
    source = cleanup_worktree(project, branch_ref, task_path)
    if tip is not None and tip != reviewed:
        raise IntegrationError("task branch has changed since review")
    if tip is not None and (source is None or source.get("branch") != branch_ref):
        raise IntegrationError("task branch has lost its dedicated checkout. Preserve it for inspection.")
    if source is not None:
        identity = bound_worktree(project, task_path, task_path, receipt, branch_ref) if safe else worktree_identity(task_path)
        with lock_index(task_path, receipt if safe else None, receipt_path,
                        expected_gitdir=identity[0] if safe else None):
            if safe:
                bound_worktree(project, task_path, task_path, receipt, branch_ref)
            # A previous cleanup may have deleted the branch but exited before
            # detaching HEAD. Restore only its previously recorded checkout;
            # this changes the HEAD ref, not the worktree or index contents.
            if safe and tip is None and source.get("branch") == branch_ref:
                if receipt.get("cleanup_worktree") != identity:
                    raise IntegrationError("task worktree is no longer the checkout recorded for cleanup")
                prepare_worktree_removal(project, receipt, receipt_path.parent, task_path, branch_ref, source, lambda: cleanup_fence(args))
                source = cleanup_worktree(project, branch_ref, task_path)
            if safe:
                require_visible_index_entries(task_path)
                require_clean(task_path, include_ignored=True)
            if "cleanup_worktree" not in receipt:
                if tip is None or source["HEAD"] != reviewed or "locked" in source:
                    raise IntegrationError("task worktree is locked or has changed since review")
                require_idle_git(task_path)
                receipt["cleanup_worktree"] = identity
                write_receipt(receipt_path, receipt)
            if receipt["cleanup_worktree"] != identity:
                raise IntegrationError("task worktree is no longer the checkout recorded for cleanup")
            prepare_worktree_removal(project, receipt, receipt_path.parent, task_path, branch_ref, source, lambda: cleanup_fence(args))
            require_idle_git(task_path)
            if worktree_identity(task_path) != identity:
                raise IntegrationError("task worktree changed before removal")
            # Only the reviewed, integrated checkout may discard local changes.
            # Never use double force: an external lock must still block removal.
            if safe:
                require_clean(task_path, include_ignored=True)
                cleanup_fence(args)
                bound_worktree(project, task_path, task_path, receipt, branch_ref)
                git(project, "worktree", "remove", "--", str(task_path))
            else:
                git(project, "worktree", "remove", "--force", "--", str(task_path))
    if (cleanup_worktree(project, branch_ref, task_path) is not None
            or git(project, "rev-parse", "--verify", branch_ref, check=False) is not None):
        raise IntegrationError("task branch or worktree is still present after cleanup")
    if git(project, "rev-parse", "--verify", receipt["staged_ref"], check=False) is not None:
        target = integrated_tip(project, receipt)
        command = (f"verify {receipt['target_ref']} {target}\n"
                   f"delete {receipt['staged_ref']} {receipt['head']}")
        with prepared_ref_update(project, receipt_path.parent, command):
            cleanup_fence(args)
    receipt.pop("cleanup_error", None)
    write_receipt(receipt_path, {**receipt, "cleaned": True})
    return {"cleaned": True, "branch": args.branch}


def integrated_tip(project, receipt):
    target = git(project, "rev-parse", "--verify", receipt["target_ref"])
    if not is_ancestor(project, receipt["head"], target):
        raise IntegrationError("recorded target branch no longer contains the integrated commits")
    return target


def remove_missing_cleanup_registration(project, receipt, task, fence):
    # Git may have removed the directory but not its worktree registration
    # when shutdown interrupted it. Do not prune other worktrees.
    if path_present(task):
        return
    rows = [row for row in worktrees(project) if Path(row["worktree"]).resolve() == task]
    if not rows:
        return
    row = rows[0]
    identity = receipt.get("cleanup_worktree")
    if (not identity or "prunable" not in row or "locked" in row
            or "detached" not in row or row.get("HEAD") != receipt["reviewed_head"]):
        raise IntegrationError("missing task worktree has no verified cleanup registration")
    directory = Path(identity[0])
    common = Path(git(project, "rev-parse", "--path-format=absolute", "--git-common-dir"))
    if directory.parent != common / "worktrees" or directory.is_symlink() or not directory.is_dir():
        raise IntegrationError("missing task worktree registration has changed")
    info = directory.stat()
    if [str(directory), info.st_dev, info.st_ino] != identity:
        raise IntegrationError("missing task worktree registration has changed")
    if (directory / "gitdir").read_text().strip() != str(task / ".git"):
        raise IntegrationError("missing task worktree registration points elsewhere")
    # No --force: Git preserves any newly appeared dirty path.
    fence()
    git(project, "worktree", "remove", "--", str(task))


def cleanup_worktree(project, branch_ref, task_path):
    task = None
    for row in worktrees(project):
        path = Path(row["worktree"]).resolve()
        if row.get("branch") == branch_ref and path != task_path:
            raise IntegrationError("task branch is checked out in another worktree")
        if path == task_path:
            if (row.get("branch") != branch_ref and "detached" not in row) or "prunable" in row:
                raise IntegrationError("task path is no longer a valid task worktree")
            task = row
    if task is None and task_path.exists():
        raise IntegrationError("expected task worktree path is occupied")
    return task


def bound_worktree(project, actual, task, receipt, branch_ref, *, relocated=False):
    # A .git file can be edited independently of the worktree registry.
    # Never acquire locks, archive or change refs in a different repository.
    dotgit = actual / ".git"
    if actual.is_symlink() or not actual.is_dir() or dotgit.is_symlink() or not dotgit.is_file():
        raise IntegrationError("task worktree Git registration is not a regular file")
    common = Path(git(project, "rev-parse", "--path-format=absolute", "--git-common-dir"))
    actual_common = Path(git(actual, "rev-parse", "--path-format=absolute", "--git-common-dir"))
    directory = Path(git(actual, "rev-parse", "--absolute-git-dir"))
    if (actual_common != common or directory.parent != common / "worktrees" or directory.is_symlink()
            or not directory.is_dir() or directory.parent.is_symlink()
            or Path(git(actual, "rev-parse", "--show-toplevel")) != actual):
        raise IntegrationError("task worktree points to another Git registration")
    reverse = directory / "gitdir"
    if reverse.is_symlink() or not reverse.is_file() or reverse.read_text().strip() != str(task / ".git"):
        raise IntegrationError("task worktree reverse Git registration has changed")
    rows = [row for row in worktrees(project) if Path(row["worktree"]).resolve() == task]
    if len(rows) != 1 or ("prunable" in rows[0] and not relocated):
        raise IntegrationError("task worktree is not registered in the original repository")
    row = rows[0]
    ref = git(actual, "symbolic-ref", "-q", "HEAD", check=False)
    head = git(actual, "rev-parse", "--verify", "HEAD", check=False)
    identity = worktree_identity(actual)
    recorded = receipt.get("cleanup_worktree") or (receipt.get("cleanup_archive") or {}).get("worktree")
    if recorded is not None and identity != recorded:
        raise IntegrationError("task worktree registration identity has changed")
    # A known interrupted deletion can leave HEAD referencing the removed
    # branch. The exact recorded registration is mandatory in that case.
    broken = (head is None and ref == branch_ref and recorded == identity and
              git(project, "rev-parse", "--verify", branch_ref, check=False) is None)
    if ((row.get("branch") != ref and not (ref is None and "detached" in row)) or
            (not broken and (head != receipt["reviewed_head"] or row.get("HEAD") != head))):
        raise IntegrationError("task worktree HEAD or branch differs from the reviewed registration")
    if ref not in (None, branch_ref) or (ref is None and recorded != identity):
        raise IntegrationError("task worktree branch identity has changed")
    return identity


def worktree_identity(path):
    directory = Path(git(path, "rev-parse", "--absolute-git-dir"))
    identity = directory.stat()
    return [str(directory), identity.st_dev, identity.st_ino]


def prepare_worktree_removal(project, receipt, state, task_path, branch_ref, source, fence=lambda: None):
    if receipt.get("cleanup_index_lock"):
        bound_worktree(project, task_path, task_path, receipt, branch_ref)
    # Keep the branch occupied in its dedicated checkout until Git deletes the exact OID.
    # A normal switch or worktree add cannot take a branch checked out in another worktree.
    reason = f"Slate cleanup for card {receipt['card_id']} approval {receipt['approval']}"
    if "locked" not in source:
        git(project, "worktree", "lock", "--reason", reason, str(task_path))
    elif source["locked"] != reason:
        raise IntegrationError("task worktree is locked by another operation")
    reviewed = receipt["reviewed_head"]
    try:
        tip = git(project, "rev-parse", "--verify", branch_ref, check=False)
        if tip is not None:
            target = integrated_tip(project, receipt)
            command = f"verify {receipt['target_ref']} {target}\ndelete {branch_ref} {reviewed}"
            with prepared_ref_update(task_path, state, command):
                current = cleanup_worktree(project, branch_ref, task_path)
                if current is None or current.get("branch") != branch_ref:
                    raise IntegrationError("task worktree no longer occupies the reviewed branch")
                require_idle_git(task_path)
                fence()
                if receipt.get("cleanup_index_lock"):
                    bound_worktree(project, task_path, task_path, receipt, branch_ref)
        if git(task_path, "symbolic-ref", "-q", "HEAD", check=False) == branch_ref:
            # Restore a detached HEAD at the same commit without changing any files or index.
            command = f"option no-deref\nupdate HEAD {reviewed}"
            with prepared_ref_update(task_path, state, command):
                if (git(task_path, "symbolic-ref", "-q", "HEAD", check=False) != branch_ref
                        or git(project, "rev-parse", "--verify", branch_ref, check=False) is not None):
                    raise IntegrationError("task branch changed during cleanup")
                fence()
                if receipt.get("cleanup_index_lock"):
                    bound_worktree(project, task_path, task_path, receipt, branch_ref)
        if (git(task_path, "symbolic-ref", "-q", "HEAD", check=False) is not None
                or git(task_path, "rev-parse", "HEAD") != reviewed):
            raise IntegrationError("task worktree is no longer at the reviewed commit")
    finally:
        git(project, "worktree", "unlock", str(task_path))


def cleanup_receipt(args, project, path):
    receipt = json.loads(path.read_text(encoding="utf-8"))
    if any(receipt[key] != getattr(args, key) for key in ("card_id", "approval", "key", "branch")):
        raise IntegrationError("saved integration belongs to a different task")
    status = "pending_acceptance" if json.loads(args.card_json.read_text(encoding="utf-8")).get("pending_acceptance") else "done"
    card_evidence(args, project, {status: True, "merged_commits": receipt["merged_commits"]},
                  receipt["base"], receipt["reviewed_head"], receipt)
    return receipt


def archive_destination(project, args):
    return project.with_name(f"{project.name}-slate-recovery") / f"{args.key.lower()}-{args.approval}"


def path_identity(path):
    info = path.lstat()
    return [info.st_dev, info.st_ino]


def local_snapshot(task, *, automatic=False):
    result = git(task, "status", "--porcelain=v1", "-z",
                 "--untracked-files=normal" if automatic else "--untracked-files=all",
                 "--ignored=matching", "--ignore-submodules=none", "--no-renames", raw=True)
    snapshot = {}
    total_bytes = 0

    def fingerprint(info):
        return [info.st_mode, info.st_dev, info.st_ino, info.st_mtime_ns,
                info.st_ctime_ns, info.st_size]

    def hash_file(path, record):
        flags = os.O_RDONLY | getattr(os, "O_NOFOLLOW", 0) | getattr(os, "O_BINARY", 0)
        with os.fdopen(os.open(path, flags), "rb") as file:
            if fingerprint(os.fstat(file.fileno())) != record:
                raise IntegrationError("a local file changed while preparing the preview")
            content = hashlib.sha256()
            remaining = record[5]
            while remaining:
                chunk = file.read(min(remaining, 1024 * 1024))
                if not chunk:
                    raise IntegrationError("a local file changed while preparing the preview")
                remaining -= len(chunk)
                content.update(chunk)
            if file.read(1) or fingerprint(os.fstat(file.fileno())) != record:
                raise IntegrationError("a local file changed while preparing the preview")
            record.append(content.hexdigest())

    def visit(relative):
        nonlocal total_bytes
        name = relative.as_posix()
        if name in snapshot:
            return
        if automatic and len(snapshot) >= AUTO_ARCHIVE_MAX_PATHS:
            raise IntegrationError(AUTO_ARCHIVE_LIMIT)
        path = task / relative
        try:
            info = path.lstat()
        except FileNotFoundError:
            snapshot[name] = []
            return

        record = fingerprint(info)
        snapshot[name] = record
        if stat.S_ISLNK(info.st_mode):
            record.append(os.readlink(path))
        elif stat.S_ISREG(info.st_mode):
            total_bytes += info.st_size
            if automatic and total_bytes > AUTO_ARCHIVE_MAX_BYTES:
                raise IntegrationError(AUTO_ARCHIVE_LIMIT)
            if not automatic:
                hash_file(path, record)
        elif stat.S_ISDIR(info.st_mode) and not getattr(info, "st_file_attributes", 0) & stat.FILE_ATTRIBUTE_REPARSE_POINT:
            with os.scandir(path) as children:
                names = []
                for child in children:
                    names.append(child.name)
                    if automatic and len(names) + len(snapshot) > AUTO_ARCHIVE_MAX_PATHS:
                        raise IntegrationError(AUTO_ARCHIVE_LIMIT)
                names.sort()
            for child in names:
                visit(relative / child)
        if fingerprint(path.lstat()) != record[:6]:
            raise IntegrationError("a local file changed while preparing the preview")

    for item in result.split(b"\0"):
        if item:
            visit(Path(os.fsdecode(item[3:]).rstrip("/")))
    if automatic:
        # Complete the bounded metadata walk before reading any file contents.
        for name, record in snapshot.items():
            if record and stat.S_ISREG(record[0]):
                hash_file(task / name, record)
        for name, record in snapshot.items():
            if record and fingerprint((task / name).lstat()) != record[:6]:
                raise IntegrationError("a local file changed while preparing the preview")
    return snapshot


def archive_preview(project, task, branch_ref, destination, receipt, index, *, automatic=False):
    if automatic:
        identity = bound_worktree(project, task, task, receipt, branch_ref)
        if index.parent != Path(identity[0]):
            raise IntegrationError("task worktree index points to another Git registration")
    source = cleanup_worktree(project, branch_ref, task)
    if (source is None or source.get("branch") != branch_ref or "locked" in source
            or source["HEAD"] != receipt["reviewed_head"]):
        raise IntegrationError("task worktree is locked or has changed since review")
    require_idle_git(task)
    require_visible_index_entries(task)
    snapshot = local_snapshot(task, automatic=automatic)
    if not snapshot:
        raise IntegrationError("no local files to archive")

    identity = worktree_identity(task)
    token = hashlib.sha256(json.dumps(
        [str(destination), identity, receipt["reviewed_head"], snapshot,
         hashlib.sha256(index.read_bytes()).hexdigest()],
    ).encode()).hexdigest()
    return {"status": "blocked", "files": list(snapshot), "destination": str(destination), "preview_token": token}


def check_private_directory(path):
    if path.is_symlink() or not path.is_dir():
        raise IntegrationError(f"recovery path is not a private directory: {path}")
    if os.name != "nt":
        info = path.stat()
        if info.st_uid != os.getuid() or info.st_mode & 0o077:
            raise IntegrationError(f"recovery path must be private to the current user: {path}")


def path_present(path):
    return path.exists() or path.is_symlink()


def rename_without_replacement(source, destination):
    # POSIX rename can replace an empty directory. A directory created by
    # another process between validation and publication must survive.
    if os.name == "nt":
        source.rename(destination)
        return
    libc = ctypes.CDLL(None, use_errno=True)
    old, new = os.fsencode(source), os.fsencode(destination)
    try:
        if sys.platform == "darwin":
            result = libc.renamex_np(old, new, 0x00000004)  # RENAME_EXCL
        elif sys.platform.startswith("linux"):
            result = libc.renameat2(-100, old, -100, new, 1)  # AT_FDCWD, RENAME_NOREPLACE
        else:
            raise IntegrationError("exclusive directory moves are unavailable on this system")
    except AttributeError as error:
        raise IntegrationError("exclusive directory moves are unavailable on this system") from error
    if result:
        code = ctypes.get_errno()
        raise OSError(code, os.strerror(code), str(destination))


def recovery_destination(project, args, journal):
    base = archive_destination(project, args)
    if journal is None:
        return base
    destination = Path(journal["destination"])
    if (destination.parent != base.parent
            or not re.fullmatch(re.escape(base.name) + r"(?:-[1-9][0-9]*)?", destination.name)):
        raise IntegrationError("saved recovery destination does not belong to this approval")
    return destination


def preview_local_archive(project, task, branch_ref, args, receipt, index, *, automatic=False):
    journal = receipt.get("cleanup_archive")
    destination = recovery_destination(project, args, journal)
    preview = archive_preview(project, task, branch_ref, destination, receipt, index, automatic=automatic)
    if journal and preview["preview_token"] != journal["preview_token"]:
        # A newer confirmation can use a new path. Keep the previous
        # preparation and any files the user may have added there.
        base = archive_destination(project, args)
        revision = 2
        while True:
            destination = base.with_name(f"{base.name}-{revision}")
            if str(destination) != journal["destination"] and not path_present(destination):
                break
            revision += 1
        preview = archive_preview(project, task, branch_ref, destination, receipt, index, automatic=automatic)
    return preview


def prepare_archive(project, destination, task, index, receipt, receipt_path, branch_ref, preview, *, automatic=False):
    destination.parent.mkdir(mode=0o700, exist_ok=True)
    check_private_directory(destination.parent)
    if path_present(destination):
        raise IntegrationError(f"recovery path is already occupied: {destination}")
    setup = Path(tempfile.mkdtemp(prefix=".slate-clean-", dir=destination.parent))
    setup_identity = path_identity(setup)
    saved = False
    try:
        replacement = setup / "replacement"
        replacement.mkdir()
        clean_index = setup / "clean-index"
        git(project, "read-tree", receipt["reviewed_head"], index=clean_index)
        git(project, "checkout-index", "--all", f"--prefix={replacement}{os.sep}", index=clean_index)
        shutil.copyfile(task / ".git", replacement / ".git")
        (setup / "staged.patch").write_bytes(git(task, "diff", "--cached", "--binary", "--no-ext-diff", raw=True))
        (setup / "unstaged.patch").write_bytes(git(task, "diff", "--binary", "--no-ext-diff", raw=True))
        shutil.copyfile(index, setup / "original-index")
        if archive_preview(project, task, branch_ref, destination, receipt, index, automatic=automatic) != preview:
            raise IntegrationError("archive confirmation is stale; review the current files")
        journal = {**preview, "source": path_identity(task), "replacement": path_identity(replacement),
                   "worktree": worktree_identity(task), "prepared": setup.name,
                   "prepared_identity": setup_identity}
        if automatic:
            journal["automatic"] = True
        receipt["cleanup_archive"] = journal
        write_receipt(receipt_path, receipt)
        saved = True
        return journal
    finally:
        if not saved and path_present(setup) and path_identity(setup) == setup_identity:
            shutil.rmtree(setup)


def publish_archive(destination, journal):
    check_private_directory(destination.parent)
    if "prepared" not in journal:
        check_private_directory(destination)  # Resume a receipt from the original archive format.
        return
    name = journal["prepared"]
    if not re.fullmatch(r"\.slate-clean-[a-z0-9_]+", name):
        raise IntegrationError("invalid recovery preparation name")
    if not path_present(destination):
        setup = destination.parent / name
        check_private_directory(setup)
        if path_identity(setup) != journal["prepared_identity"]:
            raise IntegrationError("prepared recovery directory identity has changed")
        rename_without_replacement(setup, destination)
    check_private_directory(destination)
    if path_identity(destination) != journal["prepared_identity"]:
        raise IntegrationError(f"recovery path is already occupied: {destination}")


def archive_paths(project, destination, task, index, receipt, branch_ref, journal, *, automatic=False, fence=lambda: None):
    files = destination / "files"
    replacement = destination / "replacement"
    if not path_present(files):
        if path_identity(task) != journal["source"] or worktree_identity(task) != journal["worktree"]:
            raise IntegrationError("original worktree has changed since confirmation")
        if archive_preview(project, task, branch_ref, destination, receipt, index, automatic=automatic)["preview_token"] != journal["preview_token"]:
            raise IntegrationError("archive confirmation is stale; review the current files")
        fence()
        if automatic:
            bound_worktree(project, task, task, receipt, branch_ref)
        rename_without_replacement(task, files)
    if files.is_symlink() or path_identity(files) != journal["source"]:
        raise IntegrationError("archived worktree identity has changed")
    if not task.exists():
        if replacement.is_symlink() or path_identity(replacement) != journal["replacement"]:
            raise IntegrationError("replacement worktree identity has changed")
        fence()
        if automatic:
            bound_worktree(project, files, task, receipt, branch_ref, relocated=True)
        rename_without_replacement(replacement, task)
    if task.is_symlink() or path_identity(task) != journal["replacement"]:
        raise IntegrationError("task worktree path has been occupied during recovery")
    if worktree_identity(task) != journal["worktree"]:
        raise IntegrationError("task worktree registration has changed")
    fence()
    if automatic:
        bound_worktree(project, task, task, receipt, branch_ref)
        if path_present(files / ".git"):
            bound_worktree(project, files, task, receipt, branch_ref, relocated=True)
    (files / ".git").unlink(missing_ok=True)
    # Replace the index under the original worktree's Git index lock.
    backup_index = destination / "clean-index"
    if backup_index.exists():
        with tempfile.NamedTemporaryFile(dir=index.parent, delete=False) as handle:
            temporary = Path(handle.name)
            handle.write(backup_index.read_bytes())
            handle.flush()
            os.fsync(handle.fileno())
        try:
            temporary.replace(index)
            backup_index.unlink()
        finally:
            temporary.unlink(missing_ok=True)
    require_clean(task, include_ignored=True)


def cleanup_status(receipt):
    journal = receipt.get("cleanup_archive")
    result = {"status": "cleaned" if receipt.get("cleaned") else "blocked", "reason": receipt.get("cleanup_error", "")}
    if journal:
        result.update(destination=journal["destination"], files=journal["files"],
                      preview_token=journal["preview_token"])
    if not receipt.get("cleaned") and not result["reason"]:
        result["status"] = "pending"
    return result


def automatic_archive_eligible(task):
    # Only ignored build/cache output under explicitly recognised directory names.
    # Untracked secrets, tracked edits and arbitrary ignored files remain untouched.
    rows = git(task, "status", "--porcelain=v1", "-z", "--untracked-files=normal",
               "--ignored=matching", "--ignore-submodules=none", "--no-renames", raw=True)
    entries = [row for row in rows.split(b"\0") if row]
    known = {"node_modules", "dist", "build", "coverage", ".vite", ".cache"}
    return bool(entries) and all(row.startswith(b"!! ") and
        Path(os.fsdecode(row[3:])).parts[0] in known for row in entries)


def cleanup_local(args, project, state, task, branch_ref):
    card = json.loads(args.card_json.read_text(encoding="utf-8"))
    candidates = []
    for path in sorted(state.glob(f"{args.card_id}-*.json")):
        receipt = json.loads(path.read_text(encoding="utf-8"))
        if receipt["branch"] == args.branch and receipt["merged_commits"] == card.get("merged_commits"):
            candidates.append(path)
    if not candidates:
        return {"status": "unknown"}
    if len(candidates) != 1:
        raise IntegrationError("multiple local receipts match this merge")
    receipt_path = candidates[0]
    receipt = json.loads(receipt_path.read_text(encoding="utf-8"))
    if args.approval is not None and args.approval != receipt["approval"]:
        raise IntegrationError("saved integration belongs to a different approval")
    args.approval = receipt["approval"]
    receipt = cleanup_receipt(args, project, receipt_path)
    action = args.action
    if receipt.get("cleaned"):
        return cleanup_status(receipt)
    if action == "cleanup-status":
        result = cleanup_status(receipt)
        if result["status"] == "pending":
            try:
                source = cleanup_worktree(project, branch_ref, task)
                if source is not None:
                    if "locked" in source:
                        raise IntegrationError("task worktree is locked")
                    index_path = Path(git(task, "rev-parse", "--path-format=absolute", "--git-path", "index"))
                    if index_path.with_name(index_path.name + ".lock").exists():
                        raise IntegrationError(f"another Git operation holds the index: {task}")
                    require_idle_git(task)
            except (IntegrationError, OSError) as error:
                result = {"status": "blocked", "reason": str(error)}
        return result
    try:
        journal = receipt.get("cleanup_archive")
        destination = recovery_destination(project, args, journal)
        files = destination / "files"
        archive_started = bool(journal and path_present(files))
        if archive_started and (files.is_symlink() or path_identity(files) != journal["source"]):
            raise IntegrationError("archived worktree identity has changed")
        integrated_tip(project, receipt)
        if action == "cleanup-retry":
            cleanup(args, project, receipt_path, task, branch_ref)
            return cleanup_status(json.loads(receipt_path.read_text(encoding="utf-8")))
        automatic = action == "cleanup-reconcile"
        if automatic:
            if receipt.get("cleanup_error") == AUTO_ARCHIVE_LIMIT:
                return cleanup_status(receipt)
            if card.get("claim_active") or receipt["target_ref"] != f"refs/heads/{card.get('target_branch')}":
                raise IntegrationError("card no longer confirms the recorded target branch or is claimed")
            if journal and journal.get("automatic"):
                args.preview_token = journal["preview_token"]
            elif journal:
                raise IntegrationError("an explicit recovery archive is awaiting confirmation")
            else:
                if path_present(task):
                    bound_worktree(project, task, task, receipt, branch_ref)
                if (not path_present(task) or git(project, "rev-parse", "--verify", branch_ref, check=False) is None
                        or not automatic_archive_eligible(task)):
                    cleanup(args, project, receipt_path, task, branch_ref, safe=True)
                    return cleanup_status(json.loads(receipt_path.read_text(encoding="utf-8")))
                identity = bound_worktree(project, task, task, receipt, branch_ref)
                with lock_index(task, receipt, receipt_path, expected_gitdir=identity[0]) as index:
                    preview = preview_local_archive(project, task, branch_ref, args, receipt, index, automatic=automatic)
                    if not automatic_archive_eligible(task):
                        raise IntegrationError(f"worktree has changes: {task}")
                    destination = Path(preview["destination"])
                    journal = prepare_archive(project, destination, task, index, receipt, receipt_path,
                                              branch_ref, preview, automatic=True)
                    args.preview_token = journal["preview_token"]
        if action == "cleanup-preview" and archive_started:
            publish_archive(destination, journal)
            return {key: journal[key] for key in ("status", "files", "destination", "preview_token")}
        if not archive_started:
            identity = bound_worktree(project, task, task, receipt, branch_ref) if automatic else None
            with lock_index(task, receipt if automatic else None, receipt_path,
                            expected_gitdir=identity[0] if identity else None) as index:
                preview = preview_local_archive(project, task, branch_ref, args, receipt, index, automatic=automatic)
                if action == "cleanup-preview":
                    return preview
                if preview["preview_token"] != args.preview_token:
                    raise IntegrationError("archive confirmation is stale; review the current files")
                destination = Path(preview["destination"])
                if automatic and not automatic_archive_eligible(task):
                    raise IntegrationError(f"worktree has changes: {task}")
                if not journal or journal["preview_token"] != args.preview_token:
                    journal = prepare_archive(project, destination, task, index, receipt, receipt_path,
                                              branch_ref, preview)
        elif journal["preview_token"] != args.preview_token:
            raise IntegrationError("archive confirmation does not match the recorded preview")
        # Publishing the prepared directory does not touch the checkout. No
        # index lock is needed here, so process exit cannot strand a lock.
        publish_archive(destination, journal)
        if not archive_started or not task.exists() or (destination / "clean-index").exists():
            lock_target = task if task.exists() else destination / "files"
            identity = (bound_worktree(project, lock_target, task, receipt, branch_ref, relocated=lock_target != task)
                        if automatic else None)
            with lock_index(lock_target, receipt if automatic else None, receipt_path,
                            expected_gitdir=identity[0] if identity else None) as index:
                integrated_tip(project, receipt)
                archive_paths(project, destination, task, index, receipt, branch_ref, journal, automatic=automatic, fence=lambda: cleanup_fence(args))
        cleanup(args, project, receipt_path, task, branch_ref, safe=automatic)
        return cleanup_status(json.loads(receipt_path.read_text(encoding="utf-8")))
    except (IntegrationError, OSError) as error:
        record_cleanup_error(receipt_path, error)
        if action == "cleanup-reconcile":
            return cleanup_status(json.loads(receipt_path.read_text(encoding="utf-8")))
        raise


def record_cleanup_error(path, error):
    if path.exists():
        receipt = json.loads(path.read_text(encoding="utf-8"))
        if not receipt.get("cleaned"):
            receipt["cleanup_error"] = str(error)
            write_receipt(path, receipt)


def run(args):
    project = args.project.resolve(strict=True)
    main = Path(worktrees(project)[0]["worktree"]).resolve()
    if main != project or git(project, "rev-parse", "--is-bare-repository") != "false":
        raise IntegrationError("project must be the main Git worktree root")
    state = Path(git(project, "rev-parse", "--path-format=absolute", "--git-common-dir")) / "slate-integrations"
    if args.action == "pending":
        receipts = (json.loads(path.read_text(encoding="utf-8")) for path in sorted(state.glob("*.json")))
        return [receipt for receipt in receipts if not receipt.get("cleaned")]
    local_action = args.action.startswith("cleanup-")
    if not all((args.card_id, args.key, args.branch, args.card_json)) or (not local_action and not args.approval):
        raise IntegrationError("card ID, key, branch, approval and card JSON are required")
    if not re.fullmatch(r"[A-Z][A-Z0-9]+-[1-9][0-9]*", args.key):
        raise IntegrationError("expected a Slate card key")
    if args.card_id <= 0 or (args.approval is not None and args.approval <= 0):
        raise IntegrationError("card and approval IDs must be positive")
    if not re.fullmatch(rf"slate/{args.key.lower()}-[a-z0-9][a-z0-9-]*", args.branch):
        raise IntegrationError("expected a card-specific Slate branch")
    if local_action and not state.is_dir():
        return {"status": "unknown"}
    state.mkdir(exist_ok=True)
    task_path = project.with_name(f"{project.name}-{args.key.lower()}")
    branch_ref = f"refs/heads/{args.branch}"
    receipt_path = state / f"{args.card_id}-{args.approval}.json"
    with repository_lock(state / "lock"):
        if local_action:
            if task_path.is_symlink():
                return {"status": "blocked", "reason": "expected task worktree may not be a symlink"}
            return cleanup_local(args, project, state, task_path, branch_ref)
        if args.action == "cleanup":
            try:
                if task_path.is_symlink():
                    raise IntegrationError("expected task worktree may not be a symlink")
                return cleanup(args, project, receipt_path, task_path, branch_ref)
            except (IntegrationError, OSError) as error:
                record_cleanup_error(receipt_path, error)
                raise
        if task_path.is_symlink():
            raise IntegrationError("expected task worktree may not be a symlink")
        for sha in (args.base, args.reviewed_head):
            if re.fullmatch(r"(?:[0-9a-f]{40}|[0-9a-f]{64})", sha) is None:
                raise IntegrationError("base and reviewed head must be complete Git hashes")
        return apply(args, project, state, receipt_path, task_path, branch_ref)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--project", type=Path, required=True)
    parser.add_argument("--check-candidate", action="store_true")
    parser.add_argument("--check-publication", action="store_true")
    parser.add_argument("--card-id", type=int)
    parser.add_argument("--key")
    parser.add_argument("--branch")
    parser.add_argument("--approval", type=int,
                        help="ID of the saved agent approval comment for this exact reviewed head")
    parser.add_argument("--card-json", type=Path,
                        help="fresh structured get_card output")
    actions = parser.add_subparsers(dest="action", required=True)
    apply_parser = actions.add_parser(
        "apply", description="Supports six-character approval ranges and legacy full-hash approvals.",
    )
    apply_parser.add_argument("--base", required=True)
    apply_parser.add_argument("--reviewed-head", required=True)
    apply_parser.add_argument("--recover-only", action="store_true",
                              help="recover an already published receipt without staging or publishing")
    actions.add_parser("cleanup")
    actions.add_parser("cleanup-status")
    actions.add_parser("cleanup-preview")
    actions.add_parser("cleanup-retry")
    actions.add_parser("cleanup-reconcile")
    actions.add_parser("cleanup-archive").add_argument("--preview-token", required=True)
    actions.add_parser("pending")
    try:
        print(json.dumps(run(parser.parse_args())))
    except (IntegrationError, OSError, ValueError) as error:
        print(f"Slate integration: {error}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
