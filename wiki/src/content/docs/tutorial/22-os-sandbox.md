---
title: 22. Hand OS 级沙箱与受控提权
description: 为什么仅靠命令词法解析和 ToolRuntime 挡不住合法脚本越界，以及 Hand 如何用 bwrap / Seatbelt 与强制人工提权守住操作系统边界。
sidebar:
  order: 22
  label: 22 · Hand OS 级沙箱与受控提权
---

<p class="stage-marker">阶段 22 · 把安全边界从进程内推到操作系统内核</p>

<div class="bridge">
<p><strong>第 12 章的结论：</strong>Mind 与 Hand 各自运行独立的 ToolRuntime，通过双重守门防止远程调用越权。</p>
<p><strong>本章要动的那一块：</strong>参数校验和命令黑名单只能看懂「命令行表面上写了什么」，看不懂一个被放行的 <code>python3 test.py</code>、<code>npm test</code> 或 <code>make</code> 在运行期间会去读写哪些文件、连接哪些本机 Unix socket。</p>
</div>

## 为什么命令词法检查挡不住真正的越界

[第 6 章](../06-tool-runtime/) 讲过纯 Go Shell Token 解析可以拦截 `rm -rf /` 或命令替换。但开发工作流里最常放行的恰恰是通用解释器和构建工具：`go test ./...`、`pytest`、`npm run build`。只要仓库里的某段测试脚本或依赖包夹带了一行 `open("~/.ssh/id_rsa")` 或往 `/etc` / 宿主机其他目录写入文件，进程内的参数检查对此**完全盲视**。

<div class="lenses" style="--cols:3">
<section>
<h3>只靠命令白名单 / 黑名单</h3>
<p>零系统依赖。但任何通用脚本引擎一旦放行，就能绕过所有文本层规则读取宿主机凭据或破坏工作区外的文件。</p>
<p class="verdict">防君子不防子进程</p>
</section>
<section>
<h3>所有命令强制容器化</h3>
<p>隔离最强。但要求每台个人电脑或开发机安装 Docker 守护进程、维护镜像并同步本机工具链，部署门槛过高。</p>
<p class="verdict">脱离本机环境</p>
</section>
<section class="is-chosen">
<h3>本机轻量 OS 沙箱 + 显式提权</h3>
<p>复用宿主工具链，通过 Linux <code>bwrap</code> / macOS Seatbelt 强制收口文件系统与凭据边界；确需突破时走强制人工提权审批。</p>
<p class="verdict">Half-Pi 的选择</p>
</section>
</div>

<div class="keypoint">
<p>核心认知：<b>参数审批管的是「命令意图」，OS 沙箱管的是「进程在内核里实际能碰到什么」。</b>两层缺一不可。</p>
</div>

## 三档隔离与平台实现（Phase 5b）

Half-Pi 在 `modules/half-pi-core/sandbox/` 定义了跨平台沙箱抽象，提供三档隔离级别：`read-only`、`workspace-write` 与 `danger-full-access`。默认配置采用 `mode = "auto"` 与 `allow_network = true`（保证日常拉依赖、跑接口测试可用）；如果用户显式指定了某个沙箱后端而宿主机不可用，**严格 fail closed**，绝不静默退回裸奔执行。

```mermaid
flowchart TD
    RPC["Hand 收到 exec_command / 文件工具 RPC"] --> CHECK["Hand Authorizer 与 read-only 红线检查"]
    CHECK --> ESC{"是否携带 sandbox_escalate=true"}
    ESC -- "否 (默认路径)" --> SCRUB["清洗子进程环境变量 (剥离 Hand 凭据)"]
    SCRUB --> OS{"平台 OS 沙箱"}
    OS -- "Linux" --> BWRAP["bubblewrap (bwrap): 挂载隔离 / 敏感子目录遮蔽 / Unix socket 隔离"]
    OS -- "macOS" --> SEAT["Seatbelt (sandbox-exec): 读写边界 / extra_ro_paths 写保护"]
    OS -- "Windows" --> WIN["受限工作区边界 + Job Object 进程树清理"]
    ESC -- "是 (需 Mind 强制人工提权审批)" --> ONE["单次提权执行: 关闭 stdin / 拒绝 tty / 等待退出"]
```

### Phase 5b 加固覆盖的真实攻击面

仅仅把 `work_dir` 设成可写远远不够，安全审计暴露出几个必须同时堵住的缝隙：

| 风险点 | 未加固时的后果 | Phase 5b 强制措施 |
|---|---|---|
| **环境变量泄漏** | 子进程继承 Hand 进程的环境变量，直接拿到连接 Mind 的 `token` 或 `application_key` | 启动子进程前显式清洗环境，只保留安全基础变量与显式白名单，绝不透传 Hand 凭据 |
| **敏感子目录暴露** | 工作区或宿主 `$HOME` 下存在 `~/.ssh`、`.env`、云凭据目录等敏感路径 | Linux `bwrap` 显式遮蔽工作区内外敏感子目录，并禁止把受保护目录或其子目录直接配置为工作区 |
| **Unix socket 逃逸** | 沙箱内进程通过宿主 `/var/run` 或用户 runtime 目录下的 Unix socket（如 Docker/DBus/SSH Agent）提权 | Linux `bwrap` 隔离挂载命名空间与 Unix socket 路径 |
| **macOS 路径别名绕写** | 通过符号链接或未规范化路径绕过 Seatbelt 只读声明 | macOS Seatbelt 对 `extra_ro_paths` 规范化路径强制施加写保护 |
| **原生文件工具绕过只读** | `exec_command` 被沙箱拦住了，但模型转头调 `write_file` / `edit_file` / `fetch_artifact` | `read-only` 沙箱模式下，Hand Authorizer 在接纳阶段直接拒绝所有原生写文件与落盘工具 |

## 受控提权：`sandbox_escalate` 与 `justification`

沙箱不是为了把开发工作彻底锁死。有时 Agent 确实需要装一个系统包、修改工作区外的配置，或者访问某个本机守护进程。Half-Pi 为此提供了显式的单次提权通道，但用四条硬约束防止它沦为后门：

1. **必须显式声明理由**：调用方必须同时传入 `sandbox_escalate: true` 和非空的 `justification`，说明为什么沙箱内无法完成以及需要碰什么资源。
2. **强制人工审批，永不自动放行**：即使当前会话处于 `review`（AI Reviewer）或 `yolo` 模式，携带 `sandbox_escalate: true` 的调用也**绝不自动放行**，必须由真实用户显式批准。
3. **一次性作用域**：提权只绑定当前这一次 `RemoteRun` 的参数摘要，批准一次绝不开启后续命令的提权豁免。
4. **禁止交互式提权会话**：提权命令在 Hand 侧强制关闭 `stdin`、硬拒绝 `tty: true` 并等待进程退出，绝不返回可被 `write_stdin` 持续投喂新命令的 `session_id`——防止「用一条无害提权命令打开一个无沙箱交互 Shell」。

<details class="checkpoint"><summary>检查点：如果会话已经切到了 yolo 模式，携带 sandbox_escalate: true 的命令会被自动放行吗？</summary>

不会。`yolo` 模式免除的是沙箱内的常规命令确认；突破 OS 沙箱边界属于提权动作，无论在 `normal`、`review` 还是 `yolo` 模式下都强制升级到真实用户人工审批，且必须提供 `justification`。

</details>

<details class="checkpoint"><summary>检查点：为什么提权执行的命令不允许开启 tty: true 或返回 session_id 给 write_stdin？</summary>

因为如果允许交互式会话，模型只需要申请一次看似无害的提权命令（例如启动一个交互解释器），拿到 `session_id` 后就能通过后续的 `write_stdin` 在沙箱外执行任意未经过提权审批的新指令。强制关闭 stdin 并同步等待退出，保证提权范围严格收敛到用户审批时看到的单条命令。

</details>

## 本章的代价

引入 OS 级沙箱意味着不同操作系统需要维护不同的隔离后端与测试矩阵，某些依赖宿主机特殊路径的工具也需要多走一步人工提权。换来的是纵深防御：即使模型被诱导或仓库测试脚本带有恶意代码，破坏半径也被内核牢牢锁在工作区之内。

单台设备上的执行已经够安全了。但当任务需要跨越多轮执行、长时间在后台跑、甚至要同时在多台 Hand 上做对比诊断时，单靠一个主循环很快就会撑爆上下文或丢状态。下一章看 Half-Pi 如何用 Super-agent 架构（A–E）解决可靠汇报、溢出分页、只读委派与跨 Hand Work。

## 实现证据地图

| 证据 | 证明什么 |
|---|---|
| [`half-pi-core/sandbox/sandbox_linux.go`](https://github.com/Sheyiyuan/half-pi/blob/main/modules/half-pi-core/sandbox/sandbox_linux.go) | Linux `bwrap` 挂载隔离、敏感目录遮蔽、Unix socket 隔离与环境清洗 |
| [`half-pi-core/sandbox/seatbelt_profile.go`](https://github.com/Sheyiyuan/half-pi/blob/main/modules/half-pi-core/sandbox/seatbelt_profile.go) | macOS Seatbelt 策略生成与 `extra_ro_paths` 规范化写保护 |
| [`half-pi-core/sandbox/sandbox_windows.go`](https://github.com/Sheyiyuan/half-pi/blob/main/modules/half-pi-core/sandbox/sandbox_windows.go) | Windows 工作区边界与进程隔离适配 |
| [`hand/authorizer.go`](https://github.com/Sheyiyuan/half-pi/blob/main/modules/half-pi-hand/internal/hand/authorizer.go) | Hand 侧 `read-only` 写工具阻断与沙箱提权限制 |
| [`hand/sandbox_test.go`](https://github.com/Sheyiyuan/half-pi/blob/main/modules/half-pi-hand/internal/hand/sandbox_test.go) | 沙箱边界、只读红线与提权非交互约束测试 |

<nav class="tutorial-progress"><a href="../21-runtime-robustness/">← 上一章</a><span>22 / 25</span><a href="../23-super-agent/">下一章 →</a></nav>
