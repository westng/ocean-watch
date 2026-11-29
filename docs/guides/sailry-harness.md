# Sailry Harness 接入

Ocean Watch 为 Sailry Harness 及使用其插件运行时的 Sailry Code 提供 Agent Plugins 1.0.0 包。包根的 `plugin.json`、`mcp.json` 和 `skills/` 注册三个渠道 Skill 与本地 stdio MCP，复用现有 Go 业务核心。默认公开 40 个工具，启用可选开发资料后为 43 个；此适配不依赖旧 DeepSeek Harness 的 npm/Cordis 插件提供方。

## 生成安装包

从包含预构建 Runtime 的 Ocean Watch 仓库根目录执行（Python 3.10+，仅使用标准库）：

```bash
python3 scripts/package_sailry.py
```

默认按当前 Python 进程的平台选择产物，输出到 `tmp/sailry/`。Apple Silicon 上若使用 Rosetta Python，显式选择原生目标：

```bash
python3 scripts/package_sailry.py --target darwin_arm64
```

可选目标为 `darwin_arm64`、`darwin_amd64`、`linux_arm64`、`linux_amd64`、`windows_amd64`；`--target all` 生成所有平台包。`--output <目录>` 指定输出位置。每个 ZIP 只包含一个平台二进制；选择实际执行 MCP 的 Node 平台，远程 Node 不一定与桌面控制端相同。

Sailry `v0.3.3` 限制单包展开大小为 128 MiB、条目数为 1024。Ocean Watch 五平台运行时合计超过此限制，因此不要直接导入完整仓库或 DeepSeek 的 npm `.tgz` 包。

打包器先核验插件身份、资源及目标二进制 SHA-256，再生成标准清单和平台专用 `runtime-manifest.json`。派生清单保留原有资源哈希，只将二进制集合缩减为该平台，并加入两个 Sailry 清单的哈希；不修改仓库的五平台清单，也不重新编译或下载宿主。ZIP 保留 Unix 可执行权限，不包含工作区、配置、凭据或会话目录。

## 安装与更新

1. 打开 Sailry「设置 → 插件 → 安装」，在「软件包路径」中填入生成的 `ocean-watch-<版本>-sailry-<平台>.zip` 的绝对路径，然后点击「安装」。
2. 在已安装列表确认 `ocean-watch` 的启用开关为开启状态，再检查三个 Skill：`ads-plan-monitor`、`qc-plan-monitor`、`xt-plan-monitor`，以及 MCP 服务 `ocean-watch`。
3. 新建会话，让助手发现并调用 `get_capabilities`。工具名称以宿主实际发现结果为准，不假定 Codex 或旧 DeepSeek 的命名空间。

更新时重新生成对应平台的 ZIP，并通过宿主的本地包安装流程更新。工具或 Skill 合同改变后重新加载并新建会话。源码尚未推送时不能从远端取得本次适配；当前交付为本地 ZIP，不代表官方插件目录上架。

MCP `command` 使用 `./.codex-plugin/bin/<平台二进制>`，由 Sailry 相对安装包根解析；`args` 中的 `${PLUGIN_ROOT}` 由宿主替换为绝对路径。启动不经过 Shell，安装目录含空格也作为独立参数传入。Skill 的 CLI 路径从已加载 `SKILL.md` 的绝对目录解析，Windows 使用 `run.cmd`。

本地状态优先级仍为 `OCEAN_WATCH_HOME` → `CODEX_HOME` → `~/.codex`。没有把状态重定向到 `${PLUGIN_DATA}`，避免其他宿主已有授权被意外分叉。使用远程 Node 时，状态、凭据、F2 与官方请求都位于该 Node；本机 OAuth 和 Broker 交互的远程使用尚未验收。

## 验证范围

规范对照固定于上游 `v0.3.3`。2026-11-29 读取的本机 `/Applications/Sailry.app` 为 Sailry Code `0.3.3`、macOS arm64，产品源码修订 `04180852289467964226dd4ec85c9b70d287eb74`。其 Go 构建信息将 Harness 依赖标为 `(devel)`，产品 `v0.3.3` 的 `go.mod` 声明 Harness `v0.3.3`；这不能证明已安装二进制的 Harness 源码与该 Tag 完全一致。

```bash
python3 -m unittest scripts.test_package_sailry -v
python3 scripts/validate_distribution.py
python3 scripts/package_sailry.py --target all
```

测试覆盖五平台清单选择、资源损坏与路径逃逸拒绝、包大小/条目限制、可复现 ZIP、可执行权限及源码清单不变；协议探测从含空格和特殊字符的解包目录启动真实 MCP 子进程，隔离状态，验证三项 Skill 文件、40 个工具和五种渠道筛选的能力查询、正常退出。仅执行不需要凭据的能力查询。

已在 macOS arm64 原生环境及 Rosetta x86_64 环境运行包级协议探测；CI 对三个系统配置同一测试，但未实际运行的 CI、Linux、Windows 和 Intel 硬件不能据此标记通过。五平台打包成功仅证明分发产物符合本地校验。

2026-11-29 经用户明确授权，已通过本机 Sailry Code `0.3.3` 的「设置 → 插件 → 安装」导入 `ocean-watch-3.0.0-sailry-darwin_arm64.zip`，并在已安装列表确认 `ocean-watch` 的启用开关开启。**Skill 界面展示、宿主工具调用、OAuth、Broker 和业务流程仍未完成验收。** 包级协议测试中的 40 个工具不能视为 Sailry 宿主实际调用已经通过；本次未安装独立 Harness 宿主。

## 上游依据

- [Plugin API v1](https://github.com/sailry/sailry-harness/blob/v0.3.3/sdk/plugins.md)
- [Agent Plugins 清单 Schema](https://github.com/sailry/sailry-harness/blob/v0.3.3/schemas/agent-plugins/1.0.0/plugin.schema.json)
- [MCP 清单校验](https://github.com/sailry/sailry-harness/blob/v0.3.3/internal/node/plugins/resources.go)与[路径展开](https://github.com/sailry/sailry-harness/blob/v0.3.3/internal/node/plugin_mcp_launch.go)
- [ZIP 导入与包限制](https://github.com/sailry/sailry-harness/blob/v0.3.3/internal/node/plugins/packages.go)
- [Sailry Code v0.3.3 的 Harness 依赖](https://github.com/sailry/sailry-code/blob/v0.3.3/go.mod)
