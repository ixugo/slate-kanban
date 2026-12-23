# 发布验证与手动补包

合入 main 后，`verify.yml` 按完整提交 SHA 执行前端、Go race、内嵌生产前端 E2E、Wails 构建和 macOS 测试。PR 独立验证。推送标签不再启动验证。

发布和手动补包都从 `verified-source.yml` 读取相同的验证记录，不会互相调用或启动新的验证。只信任本仓库 main 的 push 或手动验证。手动验证从 main 读取工作流，两个测试任务均按指定 SHA 检出源码并核对 HEAD。最新匹配的运行必须成功，两个带完整 SHA 的任务也必须成功。缺失时短暂等待事件入队，进行中最多等待约 40 分钟，失败、取消、超时或标签指向变化均停止打包。

## 旧标签、验证记录缺失或 ARM 节点不可用

先在本地确认待发布标签与目标提交。用以下命令查找对应验证。如果已成功或正在执行，无需再次启动。示例命令中的 TAG 应替换为需要补包的标签。

```bash
TAG=v0.6.24
SHA=$(gh api "repos/{owner}/{repo}/commits/refs/tags/$TAG" --jq .sha)
gh run list --workflow verify.yml --branch main --json displayTitle,status,conclusion,url --jq ".[] | select(.displayTitle == \"verify $SHA\")"
```

仅当缺少可信记录或需要重试时，由一人通过唯一的验证入口发起。常规重试可直接在 Actions 重跑失败作业。ARM 节点不可用时，加上 Intel 参数执行同一套 macOS 测试。

```bash
gh workflow run verify.yml --ref main -f sha="$SHA" -f intel_verifier=true
```

通过后按需手动运行对应打包任务。旧版本补包从 main 启动工作流，源码仍固定到标签对应的提交。补包会替换该平台组同名文件。

```bash
gh workflow run release.yml --ref main -f tag="$TAG"
gh workflow run desktop-release.yml --ref main -f tag="$TAG" -f intel_packager=true
```

验证通过的前端目录随验证运行保留 7 天。打包只读取指定运行内带相同 SHA 的产物，找不到或已过期时按原 Makefile 重新构建前端。Go 与 npm 依赖缓存只用于加速安装。
