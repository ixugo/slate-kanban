"""从正在变基的任务索引重算单个统计文件。只运行用户明确授权的可信 Python 生成器，临时目录不是沙箱。"""

import hashlib
import os
from pathlib import Path
import re
import stat
import subprocess
import sys
import tempfile

# 限制生成时间和允许的文件类型，不支持符号链接及子模块。
TIMEOUT = 120
REGULAR = {b"100644", b"100755"}


# Git 操作固定在当前工作树，不从项目资料提取命令。
def git(*args, payload=None):
    return subprocess.run(["git", *args], input=payload, stdout=subprocess.PIPE,
                          timeout=TIMEOUT, check=True).stdout


# 用户指定的输入输出都必须是仓库根目录下的普通文件。
def local_file(name):
    if not re.fullmatch(r"[\w.-]+(?:/[\w.-]+)*", name) or len(name) > 1024:
        raise ValueError("请输入仓库相对路径")
    p = Path(name)
    if any(s in (".", "..", ".git") for s in name.lower().split("/")) or not p.is_file() or p.resolve() != Path.cwd()/p:
        raise ValueError("路径不安全或文件不存在")
    return p


# 只允许独立任务树里唯一的普通双边冲突。AUTO_MERGE 用于识别冲突产生后的人工作业。
def snapshot(script, oid, output):
    if git("rev-parse", "--show-prefix").strip() or not Path(".git").is_file():
        raise ValueError("必须在独立任务工作树根目录运行")
    head = Path(os.fsdecode(git("rev-parse", "--git-path", "rebase-merge/head-name").strip()))
    if not head.read_text().startswith("refs/heads/slate/"):
        raise ValueError("只允许正在变基的专属任务分支")
    if git("diff", "--name-only", "--diff-filter=U", "-z") != os.fsencode(output)+b"\0":
        raise ValueError("只允许一个指定的生成文件冲突")
    if git("rev-parse", "AUTO_MERGE:"+output).strip() != git("hash-object", "--no-filters", "--", output).strip():
        raise ValueError("冲突文件已手动修改")
    if not script.endswith(".py") or not re.fullmatch(r"[a-f0-9]{40}(?:[a-f0-9]{24})?", oid):
        raise ValueError("需要明确授权的 Python 脚本和完整 blob ID")
    if any(git("rev-parse", ref+":"+script).strip() != oid.encode() for ref in ("HEAD", "")):
        raise ValueError("生成器与目标提交或授权版本不同")
    index = git("ls-files", "--stage", "-z")
    paths = []
    for entry in index.split(b"\0")[:-1]:
        meta, path = entry.split(b"\t", 1)
        if meta.split()[0] not in REGULAR:
            raise ValueError("请人工核对非普通文件")
        if path != os.fsencode(output):
            paths.append(path)
    return index, b"\0".join(paths)+b"\0"


# 线性扫描临时快照，目录结构、文件类型、权限和内容都要一致。
def fingerprint(root, output):
    result = {}
    for item in root.rglob("*"):
        if item == output:
            continue
        mode = item.lstat().st_mode
        if not (stat.S_ISREG(mode) or stat.S_ISDIR(mode)):
            raise ValueError("生成器产生了特殊文件")
        result[item.relative_to(root)] = mode, None if item.is_dir() else hashlib.sha256(item.read_bytes()).digest()
    return result


# 从索引检出两侧已解决的输入，只接受确定且不影响其他文件的结果。
def generate(paths, script, oid, output):
    with tempfile.TemporaryDirectory() as folder:
        root = Path(folder)
        git("checkout-index", "--prefix="+folder+"/", "--stdin", "-z", payload=paths)
        if git("hash-object", "--no-filters", "--", str(root/script)).strip() != oid.encode():
            raise ValueError("检出内容不符合授权版本")
        out = root/output
        out.parent.mkdir(parents=True, exist_ok=True)
        before = fingerprint(root, out)
        subprocess.run([sys.executable, "-IB", str(root/script)], cwd=root, timeout=TIMEOUT, check=True)
        if not stat.S_ISREG(out.lstat().st_mode) or fingerprint(root, out) != before:
            raise ValueError("生成器改动越界")
        return out.read_bytes()


# 写回前再次核对索引和原始冲突内容。禁止自动暂存、继续变基或合并。
def regenerate(script, oid, output):
    local_file(script)
    dest = local_file(output)
    index, paths = snapshot(script, oid, output)
    data = generate(paths, script, oid, output)
    if not data or data != generate(paths, script, oid, output):
        raise ValueError("两次生成结果不同或为空")
    with tempfile.TemporaryDirectory(dir=dest.parent) as folder:
        tmp = Path(folder)/"candidate"
        tmp.write_bytes(data)
        tmp.chmod(stat.S_IMODE(dest.stat().st_mode))
        if local_file(output) != dest or snapshot(script, oid, output)[0] != index:
            raise ValueError("工作树已变更")
        tmp.replace(dest)


if __name__ == "__main__":
    if len(sys.argv) != 4:
        sys.exit("需要脚本相对路径、已授权 blob ID、输出相对路径")
    try:
        regenerate(*sys.argv[1:])
    except (OSError, ValueError, subprocess.SubprocessError) as exc:
        sys.exit(str(exc))
