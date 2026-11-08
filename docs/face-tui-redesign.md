# Face TUI 重设计

> 状态：已确认的产品与交互契约。实现不得以旧版 Inspector 工具详情、通用焦点循环或原始 JSON 展示替代本文行为。

## 1. 目标

Face TUI 围绕当前对话组织界面，而不是把协议对象逐一映射为常驻面板：

```text
Navigate                 Work                         Inspect
conversation history  -> current conversation     -> selected activity
                         messages + tools             approval/run/task
                         composer + completion
```

- Composer 是默认输入目标，Chat 始终占据最大且稳定的阅读区域。
- 工具调用保留在发生位置，安全参数默认可见，详细参数与结果原地展开。
- Activity 只承载 Approval、Run 和 Task；Hand 是会话执行上下文。
- 颜色只增强状态。diff、错误、选择和焦点在无色终端中仍须可辨认。
- Wide、Standard、Compact 和 Short 共享相同状态机，只改变区域呈现方式。

## 2. 默认工作台

```text
----------------------------------------------------------------------------+
| HALF-PI  connected       Release checklist  normal  Hand:laptop  Activity:2|
----------------------------------------------------------------------------+
| YOU                                                                        |
| Check @src/ with $go-review                                                |
|                                                                            |
| HALF-PI                                                                    |
| I will inspect the implementation first.                                  |
| > read_file  done  0.1s                                                   |
|   path: src/app.go                                                         |
|                                                                            |
| > edit_file  done  0.2s                                                    |
|   path: src/app.go                                                         |
|   old_string: preview  new_string: preview  +1 field                       |
|   [expanded safe arguments, independently scrollable]                      |
|   [unified diff / output, independently scrollable]                        |
|                                                                            |
| Message Half-Pi...                                                         |
| [completion: 8 visible candidates]                                         |
----------------------------------------------------------------------------+
| ready                  | Ctrl+P conversations  Ctrl+O activity  Ctrl+T timeline       |
+------------------------+--------------------------------------------------------------+
```

所有尺寸统一使用全宽 Chat；会话列表只通过 `Ctrl+P` 打开的 picker 访问，Activity 仍通过 `Ctrl+O` 打开。进入或离开这些模式不得丢失草稿、Timeline 锚点、工具展开状态或文本选择。

## 3. 工具调用

### 3.1 折叠状态

每个工具默认显示头部和最多 3 个视觉行的安全参数投影：

```text
> exec_command  running  12s
  command: go test -race -count=1 ./...
  timeout_ms: 120000

> edit_file  done  0.2s
  path: internal/app.go
  old_string: [preview]  new_string: [preview]  +1 field
```

- 字段按名称稳定排序；不得渲染原始参数 JSON。
- 明确显示 `masked`、`hidden`、`preview`、`truncated` 和 `+N fields`。
- 成功摘要留在头部；文件工具展开后以 diff 和 warning 为主。
- 新审批只更新工具行状态和 Activity 数量，不夺取 Composer。

### 3.2 展开状态

- 无拖动的左键单击工具头切换展开；拖动只建立文本选择。
- 每个 conversation 同时只展开一个工具。
- 完整安全参数投影位于独立视口，建议最大高度 6 行。
- 结果位于第二个独立视口，建议最大高度 12 行。
- 运行中展示已安全投影的 stdout/stderr progress；终态结果是权威数据。
- stdout 保持工具输出文本。即使内容是 JSON，也不自动解析或美化。
- stderr 使用文字标签；`gap`、`truncated` 和 warning 使用文字标识。
- 展开状态和两个滚动位置在进程内跨会话切换与 resize 保留，重启不恢复。

### 3.3 文件 diff

`edit_file` 和 `write_file` 在执行侧生成 typed unified diff block：

```diff
--- internal/app.go
+++ internal/app.go
@@ -20,4 +20,4 @@
 context
-old value
+new value
 context
```

- 已有文件使用约 3 行上下文。
- 新文件显示 `/dev/null` 到目标路径，全部新增行带 `+`。
- NUL/二进制内容显示 `Binary files differ`。
- typed block 最大 1 MiB；生成失败显示 `diff unavailable`，不改变成功的写入终态。
- 红/绿颜色是补充信息，`+/-` 前缀始终保留。
- diff 经过 ToolRuntime result Transformer 后才可投影到 Chat、Run 或 Task。

## 4. Activity

`Ctrl+O` 打开当前 conversation 的 Activity：

```text
+----------------------------------------------------------------------------+
| Activity 2                                                     [Esc closes] |
+----------------------------------------------------------------------------+
| APPROVALS 1      RUNS 1      TASKS 0                                       |
|----------------------------------------------------------------------------|
| > exec_command                                      approval needed        |
|   deploy-check                                      running                |
|                                                                            |
| exec_command                                                               |
| Command: go test -race -count=1 ./...                                      |
| Reason: security policy requires confirmation                             |
|                                                                            |
| [Deny once]                                            [Allow once]        |
+----------------------------------------------------------------------------+
```

- Activity 使用列表加面板内详情；Enter 在列表与详情视口间进入/返回。
- Approval、Run output、Task log 和按需读取的 Task result 均使用可滚动、可选择详情视口。
- Run/Task 详情不插回 Timeline。
- 审批默认 `Deny once`；session 级裁决保留在次级入口。

## 5. 选择与复制

- Timeline、工具参数/结果、Run output、Task log/result 和 Approval detail 都支持应用级选择。
- 任一时刻只有一个选区，且不能跨面板。
- 左键拖动选择，靠近视口边缘时自动滚动；普通点击或 Composer 中的可打印输入清除选择。
- 复制渲染后的纯文本，去除 ANSI，保留语义硬换行，不保留布局软换行。
- 折叠和隐藏内容不可复制。
- 右键仅复制当前选区；Timeline/导航模式下 `y` 是键盘等价操作。
- 只使用系统剪贴板，不发送 OSC 52。最大复制量 1 MiB，超限不截断；失败或超限均保留选择并显示状态。
- 成功复制后保留高亮，直到下一次普通点击或可打印输入。

## 6. 快捷键与状态机

### 6.1 会话与 Hand

| 快捷键 | 行为 |
|---|---|
| `Tab` / `Shift+Tab` | 切换在线 Hand；有补全菜单时 `Tab` 仍接受候选 |
| `F6` / `F18` | 稳定的 Hand 切换后备键（部分终端将 `Shift+F6` 编码为 `F18`） |
| `Ctrl+P` | 打开会话 picker |
| `Ctrl+O` | Activity 模式 |
| `Ctrl+T` | Timeline 导航/选择模式 |

conversation 按 `UpdatedAt` 降序循环，New chat 草稿为第一项。每个 conversation 保存独立草稿、滚动锚点、引用和工具展开状态。

Hand 只在在线集合中循环，按 hostname、Hand ID 排序并 wrap。Chat 运行时拒绝切换，不排队、不乐观更新。App bar Hand 入口打开含 hostname/OS/arch 的选择菜单；只读身份只能查看。

### 6.2 不使用通用焦点循环

Composer 是默认输入目标。不提供通用焦点轮换快捷键：

- Timeline 模式：Up/Down 选择语义块，Enter 展开工具，PageUp/PageDown 滚动，Shift+方向键扩展选择，`y` 复制。
- 会话 picker 和 Activity 各自管理选择与详情。
- Esc 返回 Composer。
- 任意可打印输入从 Timeline 返回 Composer 并正常插入。

### 6.3 `Ctrl+C`

| Chat | Composer | 行为 |
|---|---|---|
| running | 非空 | 清空，保存一次 undo，提示 `Input cleared; press Esc to interrupt` |
| running | 空 | 提示 `Press Esc to interrupt`，永不武装退出 |
| idle | 非空 | 清空，保存一次 undo，不武装退出 |
| idle | 空 | 第一次武装 1.5 秒，第二次退出 |

其他按键、模式/会话切换或超时清除退出武装。`Ctrl+Z` 只恢复最近一次由 `Ctrl+C` 清除的草稿；编辑、发送或切换 conversation 使其失效。离线但存在本地 pending Chat 时允许双击退出，第一次提示 Chat 可能仍在 Mind 运行。

### 6.4 Esc 取消

Esc 总是先关闭最上层 UI：completion、modal/overlay、Timeline 模式。仅在默认 Composer 状态且 Chat running 时，Esc 立即发送取消并显示 `Cancelling...`。`Ctrl+C` 只能提示使用 Esc，不能取消 Chat。

## 7. Composer 补全

### 7.1 触发语法

- `/` 仅在绝对 offset 0 触发；一旦消息以 `/` 开头，命令模式拥有整行，`@/$` 不触发。
- `@` 和 `$` 仅在 offset 0 或前一字符为 Unicode whitespace 时触发。
- 使用光标所在 token；`a@b` 和内嵌 `$` 不触发。
- Up/Down 选择；Tab 和 Enter 接受候选但不发送，后续 Enter 才提交。
- 目录追加 `/` 并保持补全打开。
- 无空格时使用 `@path`、`$name`；需要时使用 `@"path with spaces"`、`$"skill name"`，支持转义 `\\` 和 `\"`。

### 7.2 `@path`

```text
@src/
  internal/                 directory
  app.go                    4.2 KiB
  config.go                 1.1 KiB
```

- 查询 active Hand WorkDir，不回退 Face/Mind 文件系统。
- 一次只枚举一层，目录优先，前缀/模糊匹配；当前 segment 以 `.` 开头时才显示 dotfile。
- 候选绑定 `hand_id + normalized relative_path`。接受候选后切 Hand 不重定向引用；手工路径在提交时绑定当前 Hand。
- path reference 是元数据，不自动读取内容；缺失、过期或 Hand 离线不阻止 Chat，正式工具调用返回权威错误。
- 每次 Chat 最多 32 个唯一引用。拒绝绝对路径、`..`、NUL 和越过 WorkDir 的 symlink。
- 服务端最多返回 50 项，菜单同时显示 8 项；150ms 防抖，按 Hand+目录缓存 5 秒，过期响应必须丢弃。
- 补全仍经 Hand ToolRuntime/allow-deny 和审计。若策略需要审批，返回 unavailable，不制造审批请求；不进入用户可见 Activity。

### 7.3 `$skill`

- `$skill` 是本次 Chat 的显式激活，不只是文本补全。
- Face 发送结构化 Skill reference，同时用户消息保留 `$name`。
- Mind 重新验证 SessionGroup 可见性、revision 和内容；激活持续整个本次 Chat/tool loop。
- 每次 Chat 最多 4 个唯一 Skill，正文总计 256 KiB，单个 Skill 文件同样最大 256 KiB。
- 手工输入的精确名称在提交时解析。持久化消息不展开 Skill 正文；request replay 使用首次 admission 的 snapshot/digest。

## 8. 协议与安全约束

- Face application protocol revision 为 4；新入口必须 capability-gated，新 Face 对旧 Mind 仍可完成基础 Chat。
- 新增 `face:paths:complete` 与 `face:skills:use` scopes。Operator profile 默认包含，Observer 不包含；已有凭据不得自动扩权。
- Hand 选择要求 `face:sessions:write` 与 `face:hands:read`，并使用 conversation Actor context-mutation lease。
- 新 draft 可携带 pending Hand，conversation create 原子接纳可选 active Hand。
- typed result blocks 必须进入 ToolRuntime result Transformer 契约，不得从原始 `Data` 或协议 envelope 临时重建。
- durable Task 的完整结构化结果只由 Hand 权威保存并按需读取；Mind 仅保存摘要，离线时与 task log 一样不可用。

## 9. 依赖决策

`half-pi-core` 原则上保持零外部依赖。为避免继续维护不完整的手写 diff，本设计允许唯一窄例外：使用纯 Go、无运行时副作用的 `github.com/hexops/gotextdiff` 生成 unified diff。该依赖只用于文本 diff，升级必须单独审查；不得借此放宽 core 的一般依赖规则。

## 10. 验收

- 在 Wide、Standard、Compact、Short 尺寸下验证无重叠、文本不越界且状态不丢失。
- PTY 测试覆盖 Esc、双 `Ctrl+C`、会话/Hand 切换和 completion 接受/提交分离。
- 鼠标测试覆盖单击展开、拖选不展开、边缘自动滚动与右键复制。
- 协议测试覆盖 revision 4 严格验证、旧 revision 降级、scopes、引用 digest/replay 和 typed blocks。
- 进程 E2E 覆盖远程 diff、Task result、断线恢复、Chat 中拒绝切 Hand，以及审批不抢 Composer。
- 所有受影响模块测试必须使用 `go test -race -count=1 ./...`。
