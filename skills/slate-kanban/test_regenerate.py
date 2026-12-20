"""仅用临时 Git 项目验证用户指定的统计文件重算。"""
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

SCRIPT = Path(__file__).with_name("regenerate.py")


class RegenerationTest(unittest.TestCase):
    # 只读测试仓库的命令结果，失败时返回完整上下文。
    def git(self, *args):
        return subprocess.check_output(["git", *args], cwd=self.root).decode().strip()

    # 每次建立独立工作树和真实变基冲突，避免用模拟状态代替 Git。
    def conflict(self, source):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name) / "repo"
        self.root.mkdir()
        self.git("init", "-q", "-b", "main")
        self.git("config", "user.name", "tester")
        self.git("config", "user.email", "test@localhost")
        self.git("config", "commit.gpgsign", "false")
        for path, data in [("generate.py", "from pathlib import Path\n"+source), ("report", "0"), ("base","base")]:
            (self.root/path).write_text(data)
        self.git("add",".")
        self.git("commit","-qm","base")
        self.oid = self.git("rev-parse","HEAD:generate.py")
        task=Path(temp.name)/"task"
        self.git("worktree","add","-qb","slate/test-1-stats",str(task))
        for root,name in [(self.root,"left"),(task,"right")]:
            self.root=root
            (root/name).write_text(name)
            (root/"report").write_text(name)
            self.git("add",".")
            self.git("commit","-qm",name)
        self.assertEqual(subprocess.run(["git","rebase","main"],cwd=task,capture_output=True).returncode,1)
        self.before=(task/"report").read_bytes()

    # 调用脚本入口，确保失败后冲突内容和索引都还在。
    def verify(self, success):
        result=subprocess.run([sys.executable,str(SCRIPT),"generate.py",self.oid,"report"],cwd=self.root,capture_output=True)
        self.assertEqual(result.returncode==0,success,result.stderr)
        self.assertEqual((self.root/"report").read_bytes(),b"leftright" if success else self.before)
        self.assertEqual(self.git("diff","--name-only","--diff-filter=U"),"report")

    # 两侧业务文件都应参与生成，结果保留在工作树等人工核对。
    def test_success(self):
        self.conflict("Path('report').write_text(Path('left').read_text()+Path('right').read_text())")
        self.verify(True)

    # 手工编辑的冲突内容必须原样保留。
    def test_local_edit(self):
        self.conflict("Path('report').write_text('done')")
        self.before = b"local edit"
        (self.root / "report").write_bytes(self.before)
        self.verify(False)

    # 拒绝越界、非确定结果和生成器被替换，且不覆盖原有修改。
    def test_invalid(self):
        for code in ("Path('base').write_text('oops');Path('report').touch()", "import os;Path('report').write_bytes(os.urandom(16))","raise RuntimeError()"):
            self.conflict(code)
            self.verify(False)
        self.conflict("Path('report').write_text('done')")
        self.oid = "0"*40
        self.verify(False)


if __name__ == "__main__":
    unittest.main()
