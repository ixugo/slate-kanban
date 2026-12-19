"""从本地临时夹具构建 Go 程序，验证脚本不会启动目标文件。"""

import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

SCRIPT = Path(__file__).with_name("go_race.py").resolve()


class RaceTest(unittest.TestCase):
    # 同时核对输出和退出码，让脚本调用方能识别未知结果。
    def check(self, path, state, code, env=None):
        result = subprocess.run([sys.executable, SCRIPT, path], cwd=Path(path).parent, capture_output=True, text=True, env=env)
        self.assertEqual((result.returncode, result.stdout.strip()), (code, state), result.stderr)

    # 路径异常、普通文本、工具缺失等不能误判为未开启。
    def test_unknown(self):
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "missing"
            self.check(path, "unknown", 2)
            self.check(tmp, "unknown", 2)
            path.write_text("not a Go executable")
            self.check(path, "unknown", 2)
            self.check(path, "unknown", 2, {**os.environ, "PATH": ""})

    # 模拟旧版 Go 不支持 -json，不能回退为未开启。
    @unittest.skipIf(os.name == "nt", "使用 POSIX shell 模拟旧版工具链")
    def test_old_toolchain(self):
        with tempfile.TemporaryDirectory() as tmp:
            go = Path(tmp) / "go"
            go.write_text("#!/bin/sh\necho 'unknown flag -json' >&2\nexit 2\n")
            go.chmod(0o700)
            self.check(SCRIPT, "unknown", 2, {**os.environ, "PATH": tmp})

    # 用普通、覆盖率、竞态三种真实产物验证构建信息，程序若被执行会留下标记。
    def test_go_builds(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            src = root / "main.go"
            src.write_text('package main\nimport "os"\n// main 若意外执行就留下标记，供测试检查。\nfunc main(){if err:=os.Mkdir("executed",0700);err!=nil{panic(err)}}\n')
            binary = root / "sample binary"
            for flags, state, code in [([], "disabled", 1), (["-cover"], "disabled", 1), (["-race"], "enabled", 0)]:
                subprocess.run(["go", "build", *flags, "-o", binary, src], cwd=root, check=True)
                self.check(binary, state, code)
                self.assertFalse((root / "executed").exists())


if __name__ == "__main__":
    unittest.main()
