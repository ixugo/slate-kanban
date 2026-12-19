"""只读检查指定 Go 二进制的竞态构建标记，不启动目标程序。"""

import json
import os
from pathlib import Path
import subprocess
import sys

# 限制输入与工具等待时间，避免误扫目录或无限等待。
MAX_PATH = 4096
TIMEOUT = 10


# 只接受单个普通文件，严格解析构建设置，工具不支持 JSON 时返回未知。
def inspect_race(name):
    if not name or len(name) > MAX_PATH or not name.isprintable():
        return "unknown"
    try:
        path = Path(name).resolve(strict=True)
        if not path.is_file():
            return "unknown"
        result = subprocess.run(
            ["go", "version", "-m", "-json", str(path)], timeout=TIMEOUT, check=True,
            env={**os.environ, "GOTOOLCHAIN": "local", "GOFLAGS": ""},
            stdout=subprocess.PIPE, stderr=subprocess.DEVNULL,
        )
        # 线性检查构建设置；旧版或裁剪后缺少编译器信息时不能根据缺省值判断。
        info = json.loads(result.stdout)
        settings = {entry["Key"]: entry.get("Value") for entry in info["Settings"]}
        if not info.get("GoVersion") or not settings.get("-compiler"):
            return "unknown"
        flag = settings.get("-race", "false")
        return {"true": "enabled", "false": "disabled"}.get(flag, "unknown")
    except (OSError, RuntimeError, ValueError, KeyError, AttributeError, TypeError, subprocess.SubprocessError):
        return "unknown"


if __name__ == "__main__":
    state = inspect_race(sys.argv[1]) if len(sys.argv) == 2 else "unknown"
    print(state)
    sys.exit({"enabled": 0, "disabled": 1, "unknown": 2}[state])
