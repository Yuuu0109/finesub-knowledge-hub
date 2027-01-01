# FineSub Knowledge Hub 原生 Go 桌面端迁移计划

**当前状态**　基于 [主分支 d214fb8](https://github.com/Yuuu0109/finesub-knowledge-hub/tree/d214fb83b036bdf19c14d5099c8ca8483d19f534) 完成原生界面迁移。Windows amd64 入口只创建 MyGo 0.7.1 的 `ui.View` 窗口。桌面版本仍为 0.5.0，沿用服务端协议、Nonoka 引擎和签名更新渠道。构建及验证以 [桌面说明](DESKTOP.md) 和 [验证记录](VALIDATION.md) 为准。

| 验收编号 | 当前实现入口 |
| --- | --- |
| A01 | [窗口](desktop/main.go)、[导航与任务](desktop/native_app.go)、[界面组件](desktop/native_view.go) |
| A02–A07 | [配置](desktop/native_local_config.go)、[首页与提取](desktop/native_local.go)、[来源](desktop/native_local_sources.go)、[副本与归档](desktop/native_local_storage.go)、[合并](desktop/native_local_merge.go) |
| A08–A09 | [编辑状态](desktop/native_editor.go)、[正文与对比](desktop/native_editor_view.go)、[加密存储](desktop/native_state.go)、[草稿导入](desktop/native_transfer.go) |
| B01、B11 | [团队 API](desktop/native_api.go)、[账号与会话](desktop/native_account.go)、[管理](desktop/native_account_admin.go)、[成员与团队](desktop/native_account_teams.go) |
| B02–B05 | [阅读列表](desktop/native_review.go)、[主播档案](desktop/native_review_profile.go)、[详情](desktop/native_review_detail.go)、[审核](desktop/native_review_quick.go) |
| B06–B09 | [投稿](desktop/native_ingest_contribute.go)、[结构化回执](desktop/native_ingest_push.go)、[汇总](desktop/native_ingest_merge.go)、[批次](desktop/native_ingest_imports.go) |
| B10、B12 | [共享发布和回退](desktop/native_releases.go)、[更新和重启恢复](desktop/native_update.go) |

**升级前**　旧版草稿需要[手动交接](DESKTOP.md#编辑与旧稿交接)。原生版不会打开旧浏览器数据库。无团队标识或账号不匹配的草稿不会导入。未导出前请保留旧版及其资料目录。签名跨版本升级、实际系统输入法和完全未安装浏览器运行时的机器仍需实机验收。

## 原迁移计划

以下保留原始估算、旧界面索引和验收条件，供回归对照。原计划以 `62a3410` 为基线，已移除的旧代码链接指向迁移前的主分支快照。

**目标**　用户仍然从「我的知识库」开始，沿用现有侧栏、窗口、页面、快捷键和操作顺序。正式客户端的所有界面由 Go 绘制，在没有 WebView2 Runtime 的 Windows 环境中也能独立启动、编辑、联网、更新。

**建议先投入 7–11 人日完成基线和原型**。只做一个可以真实编辑、保存、恢复草稿的原生窗口，同时验证大表格和更新路径。中文输入、文档编辑、数据交接或升级任一项过不了验收，先解决问题，保留现有客户端发布路径。完整迁移初估 **66–103 人日**，含联测和交付，不含额外风险余量。

| 读者关心的问题 | 对应章节 |
| --- | --- |
| 保留哪些功能，能还原到什么程度 | [范围](#1-迁移范围) · [界面与交互](#4-界面与交互验收) |
| 先做什么，需要多少时间 | [里程碑](#2-里程碑与工作量) · [第一轮任务](#10-第一轮可直接执行的任务) |
| 怎么拆代码，页面如何逐项迁移 | [技术方案](#3-技术方案) · [功能清单](#5-逐项迁移清单) |
| 如何保护旧数据和兼容现有服务 | [数据交接](#6-草稿与本机数据交接) · [云端兼容](#7-云端接口与权限) |
| 怎么证明迁移完成，失败如何退回 | [验证](#8-测试与通过条件) · [发布与回退](#9-构建发布和回退) |

## 1. 迁移范围

### 选型与边界

- 继续使用 [MyGo 原生 UI](https://mygo.run/docs/ui)，第一阶段锁定 [desktop/go.mod](desktop/go.mod) 中的 Go 1.27.3 和 MyGo v0.7.1。窗口使用 `mygo.WindowOptions{Content: ui.View(app.view)}`，视图接收 `*ui.Context`。Windows 上由 MyGo 通过 Direct3D 11 绘制。标准按钮、输入、分栏、列表等统一套用本项目样式。
- 保留窗口管理、系统文件对话框、剪贴板、外链、用户目录、DPAPI、签名更新和现有 Go 业务逻辑。Vue 模板、CSS、DOM 事件、页面状态和 TypeScript 中的业务规则要逐项移植。MyGo 的 `migrate-ui` 用于 Go UI API 变更，不能转换 Vue 文件。
- 原生化覆盖所有桌面窗口、编辑器、Markdown、对比、设置、登录和更新对话框。正式程序不启动网页窗口，不嵌入 HTML、不运行 JavaScript，也不通过本地 HTTP 提供界面。允许开发阶段保留独立的旧版对照构建。
- 云端仍为 API、worker、PostgreSQL 和现有 HTTPS 入口。继续使用当前登录协议、下载和发布格式。不开新端口，不恢复网页版和移动端，不把云端数据库搬进客户端。
- 保留 Nonoka X 环境及 Python 辅助代码、FineSub 适配器和外部模型 CLI。原生界面可以在缺少这些工具时启动。依赖缺失只影响对应操作。将这些引擎全部重写成 Go、升级框架大版本、重做产品设计、扩展 macOS/Linux 均另行估算。
- 审核继续作为团队库内的次级入口，保持当前简化程度。成员和管理员已有功能全部保留，迁移期间不新增审核步骤。

### 已核实的规模

| 基线 | 规模与含义 |
| --- | --- |
| [现有界面](https://github.com/Yuuu0109/finesub-knowledge-hub/blob/d214fb83b036bdf19c14d5099c8ca8483d19f534/frontend/src) | 43 个 Vue 文件、12 个 TypeScript 文件、4 个 CSS 文件，约 1.44 万行。Vue 分为 2 个外壳、27 个组件和 14 个页面文件 |
| [导航入口](https://github.com/Yuuu0109/finesub-knowledge-hub/blob/d214fb83b036bdf19c14d5099c8ca8483d19f534/frontend/src/App.vue) | 13 个可达页面文件，包含承载子页的 IngestHub。Dashboard.vue 无独立入口，旧 dashboard 地址仍要兼容 |
| [桌面服务](desktop) | `shellService` 有 51 个导出方法。前端静态可见 49 个不同调用名，另有窗口 API、事件和网络请求。另两个方法核实用途并补齐必要测试后再决定去留 |
| [已交付服务](backend/app/main.py) | 上次核验的 `fba01ee` 包有 56 条 API 路径、62 个操作。其后仓库增加结构化投稿、回执和学习历史处理，见第 7 节 |

开始实施时记录实际提交号、客户端版本、服务端接口清单和截图。后续每合入一个影响现有界面的改动，都要补到对照清单，避免两条开发线越走越远。

## 2. 里程碑与工作量

按一名熟悉本项目、能独立完成 Go、Windows 界面和发布验证的工程师估算。每阶段包含对应状态逻辑、测试和一次差异修正。原型可复用部分已从后续工作中扣除。阶段号用于安排工作，不对应产品版本号。

| 阶段 | 人日 | 可交付结果 | 通过后才能继续的检查 |
| --- | ---: | --- | --- |
| P0 现状基线 | 2–3 | 冻结用例、测试库、服务契约、截图与性能记录 | 能在隔离目录重复跑出当前行为 |
| P1 原生原型 | 5–8 | 外壳、长文编辑、长列表、草稿交接样例、无前端构建样例 | 第 10 节的输入、数据、窗口和构建检查通过 |
| P2 共享业务与存储 | 6–9 | 分离入口，注入系统能力，建立任务管理、草稿存储和兼容导出 | 旧版仍能构建和操作，跨版本导入可重复且无数据丢失 |
| P3 窗口和共用组件 | 6–9 | 标题栏、导航、主题、输入、表格、菜单、弹窗、文件选择及拖放 | 两种窗口尺寸和三档缩放可用，全局键盘逻辑通过 |
| P4 本机知识库 | 9–14 | 管理、提取、替换、多源合并、模型配置和学习归档 | 断网、不登录也能走完本机流程，取消和失败保留原库 |
| P5 编辑知识库 | 9–14 | 独立选库、读写、查找、预览、对比、冲突和草稿恢复 | 形成可内部试用的离线版，真实输入法与副本保存通过 |
| P6 团队连接与阅读 | 7–11 | HTTP、登录恢复、通知、搜索、团队列表、档案及详情阅读 | 个人账号登录和团队切换正常，跨用户不串数据。服务不支持账号时仍可离线使用 |
| P7 整理、合并与共享 | 9–14 | 投稿、回执、导入、汇总、发布、下载、同步、回退 | 本机与云端的上传边界、权限、校验和失败恢复通过 |
| P8 审核与管理 | 6–10 | 详情修改、成员快审、管理员裁决、账号、设置和审计 | 多人协作从提交到发布回退完整跑通 |
| P9 交付和退役 | 7–11 | 自动更新、签名、兼容升级、回退演练、原生 CI、文档和移除旧入口 | 第 8、9 节全部通过后才允许切换正式渠道 |
| **合计** | **66–103** | **一人连续投入约 13–21 个工作周** | **包含完整功能，不能用离线试用版代替** |

- **三个判断点**　P1 结束累计 7–11 人日，决定是否继续。P5 结束累计 37–57 人日，开始离线试用。P8 结束累计 59–92 人日，进入整体验收。
- **排期建议**　给中文输入、长文、数据转换和旧版升级预留约 20%，一人按 80–124 人日安排，约 16–25 个工作周。试用观察、等待签名或服务器升级的日历时间另计。完成 P1 后用实测进度重新估算，再决定完整排期。
- **并行方式**　P2 接口稳定后，可由一人负责 P3–P5，另一人先做 P6 的协议、测试服务和 P7 的文件传输。两人共用同一套控件、模型与错误处理。P7、P8 互动用例合并验收，P9 统一交付。
- **暂停条件**　若 P1 不能保障中日文编辑、无 WebView 运行或旧稿交接，不开始整页铺开。先在锁定版验证局部修复或系统文本控件适配，必要时单独评估 MyGo 升级。仍有阻断时保留旧版，记录具体现象和额外人日。

## 3. 技术方案

### 入口与目录

现有 [desktop/main.go](desktop/main.go) 同时处理程序入口、页面资源、网络和更新，多个文件都属于 `package main`。先把窗口与业务分开，再逐步移动代码。以下为建议目录，实施时按依赖关系小步建立。

```text
desktop/
  main.go                   共用初始化、用户目录和生命周期
  main_webview.go           迁移期旧入口，最终退役
  main_native.go            原生窗口和依赖组装
  internal/
    app/                    用例、权限、任务、关闭协调
    teamapi/                HTTP 客户端、会话、文件传输、接口类型
    state/                  草稿、阅读位置、路由、迁移记录
    platform/               系统路径、DPAPI、文件框、外链和更新适配
    ui/
      theme/                颜色、字体、间距、图标
      controls/             表单、表格、弹窗、分栏、阅读和对比
      shell/                窗口、导航、登录、通知
      pages/                local、editor、team、ingest、releases、review、settings
  resources/                应用图标和原生界面资源
```

1. 先在当前 Go 模块中拆出两个受构建条件互斥的入口。开发期默认走旧版，原生样例使用独立的 `nativeui` 构建标签、独立输出和临时用户目录。标签由本项目定义。两份程序不同时操作同一份真实知识库。
2. 初期把 `shellService` 留在主包，由主包实现小接口后注入原生界面。新包不引用 `package main`。按用例逐个分离业务逻辑，保留原绑定供 Vue 回归。禁止为原生版复制一套文件替换、模型或发布逻辑。
3. 用户操作进入用例层，由它协调权限、读写和任务。界面只读取状态、提交意图。适配器负责对话框、网络和本机文件。后台工作不保存 `*ui.Context` 或临时控件。视图每帧重建时，不发请求、不写文件、不重复启动任务。
4. 将 [当前图标](https://github.com/Yuuu0109/finesub-knowledge-hub/blob/d214fb83b036bdf19c14d5099c8ca8483d19f534/frontend/src/assets/icons/icon.png) 和侧栏资源移到两种构建都能读取的位置，保留来源、许可证和透明留白。原生构建配置不含 `frontendDist` 和前端 `buildCommand`。在独立构建目录验证 MyGo CLI 的实际产物，防止意外嵌入已有的 dist。

### 服务分界

| 现有来源 | 保留 | 需要调整 |
| --- | --- | --- |
| [main.go](desktop/main.go)、[edit_menu.go](https://github.com/Yuuu0109/finesub-knowledge-hub/blob/d214fb83b036bdf19c14d5099c8ca8483d19f534/desktop/edit_menu.go) | 目录初始化、窗口尺寸、保存对话框、外链限制、更新器 | 原生窗口的 `Page()` 为空，移除对页面导航和 `CallerWindow` 的依赖，显式传入当前窗口和焦点对象 |
| [session.go](desktop/session.go)、[session_windows.go](desktop/session_windows.go)、[profile_windows.go](desktop/profile_windows.go) | Cookie 恢复、DPAPI、旧资料目录迁移 | 启动顺序保持先准备资料目录，再创建窗口。用临时目录注入测试，不改变现有加密用途和有效期 |
| [nonoka.go](desktop/nonoka.go)、[local_library.go](desktop/local_library.go)、[local_editor.go](desktop/local_editor.go) | 路径识别、文件锁、校验、备份、替换、编辑版本判断 | 拆开文件选择和执行，所有写入共享现有锁。严格区分编辑目标、当前工作库、待应用预览 |
| [local_merge.go](desktop/local_merge.go)、[llm_runner.go](desktop/llm_runner.go)、[llm_models.go](desktop/llm_models.go) | 合并计划、冲突处理、提供方配置和模型进程 | 用带任务标识的状态订阅承接进度和取消，退出时回收子进程和临时文件 |
| [structured_push.go](desktop/structured_push.go)、[learning_archive.go](desktop/learning_archive.go) | 投稿映射、回执校验、归档与导出 | 页面只持有选择和预览标识，路径、节点映射、私人历史留在本机 |
| [api.ts](https://github.com/Yuuu0109/finesub-knowledge-hub/blob/d214fb83b036bdf19c14d5099c8ca8483d19f534/frontend/src/api.ts)、[transport.ts](https://github.com/Yuuu0109/finesub-knowledge-hub/blob/d214fb83b036bdf19c14d5099c8ca8483d19f534/frontend/src/transport.ts)、[server.ts](https://github.com/Yuuu0109/finesub-knowledge-hub/blob/d214fb83b036bdf19c14d5099c8ca8483d19f534/frontend/src/server.ts)、[workflow.ts](https://github.com/Yuuu0109/finesub-knowledge-hub/blob/d214fb83b036bdf19c14d5099c8ca8483d19f534/frontend/src/workflow.ts) | 服务端协议、筛选、权限、错误及文件命名语义 | 转为 Go 类型、HTTP 请求和状态转换测试，直接传递文件流或字节，取消为 JS 桥准备的 Base64 往返 |

迁移账本按 51 个方法逐行记录调用方、新入口、回归用例和处置结论。静态未见调用的 `RollbackNonokaSlot`、`SaveUpdateCopy` 单独复核，不自动增加界面按钮，也不随桥接代码删除。

### 并发与状态

- **窗口**　由窗口持有导航栈、对话框栈、文本焦点和滚动位置。列表行使用库标识、词条 ID 和版本生成稳定的控件键，避免删除、重排或翻页后焦点跳到另一条。
- **请求**　读请求由上下文取消。响应返回时核对账号、团队、页面、当前库和请求序号。用 `Window.Update` 回到 UI 线程再更新状态。保留快速切到「改动审核」时旧列表响应不能改回路由的回归用例。
- **任务**　导入、提取、生成、合并和更新均区分运行、完成和失败。仅对已有停止能力的阶段显示取消中和已取消。停止轮询不代表远端任务停止。对同一库的写操作串行执行，确认前校验预览仍有效。操作进入替换提交阶段后不能强杀。重新进入页面时复核实际结果。
- **关闭**　窗口关闭键、Alt+F4、登录失效、换库和更新重启共用离开检查。拦截关闭使用 `OnClose` 和 `PreventDefault`。草稿未落盘或替换尚未完成时保留窗口，显示具体原因与重试入口。

## 4. 界面与交互验收

目标是并排打开两个版本时，用户能在原来的位置找到同样的操作，操作后得到同样的结果。字体抗锯齿、系统菜单和输入法候选框会随渲染方式和 Windows 版本变化，逐像素相同不作为承诺。

### 窗口和视觉基准

以 [DESIGN.md](DESIGN.md)、[style.css](https://github.com/Yuuu0109/finesub-knowledge-hub/blob/d214fb83b036bdf19c14d5099c8ca8483d19f534/frontend/src/style.css)、[shell.css](https://github.com/Yuuu0109/finesub-knowledge-hub/blob/d214fb83b036bdf19c14d5099c8ca8483d19f534/frontend/src/shell.css)、[controls.css](https://github.com/Yuuu0109/finesub-knowledge-hub/blob/d214fb83b036bdf19c14d5099c8ca8483d19f534/frontend/src/controls.css)、[workflow.css](https://github.com/Yuuu0109/finesub-knowledge-hub/blob/d214fb83b036bdf19c14d5099c8ca8483d19f534/frontend/src/workflow.css) 和页面内局部样式为准。下表尺寸为 100% 缩放下的逻辑像素。

| 区域 | 现有基准 | 原生验收方式 |
| --- | --- | --- |
| 窗口 | 默认 1280×860，最小 900×640，隐藏系统标题栏和系统按钮 | 顶边及四边可调整大小，拖动、双击、最大化、还原、最小化、关闭、任务栏图标正常。操作按钮不触发拖窗 |
| 侧栏和顶栏 | 侧栏 224，窗口宽度不超过 1250 时为 208。标题栏 42，应用顶栏 62，控制键宽 46 | 品牌点击回首页，当前项高亮。窄窗保留搜索和主要操作。自绘按钮与可点击区域重合 |
| 配色 | 画布 `#f6f4f0`，阅读面 `#fffefa`，侧栏 `#f0ece5`，正文 `#2c2824`，橙色 `#cf782d` 和 `#a4551b` | 使用统一主题。保留暖灰层次、细边框、单一主操作、文字状态和错误提示 |
| 文字与图标 | 正文 14，阅读文字 16，技术字段等宽，统计数字等宽。标题栏图标 16，常规图标 20 | Segoe UI 与中日文字体回退，保留当前长文衬线阅读风格。核对汉字、假名、异体字、标点与路径不缺字 |
| 控件 | 标准操作 38，紧凑操作 34，圆角 4/6/8/12/18，间距 4/8/12/16/20/24 | 输入、选择、禁用、悬停、焦点、忙碌、空数据、错误和重试均有对应状态。确认框默认聚焦取消 |
| 文档工作区 | 列表默认 276，可拖动至 232–460，受正文可用宽度约束 | 复用原分栏限制和键盘调整。列表、正文、对比面板分别滚动，长文件名可查看完整值 |

建议基准截图在同一台测试机、同一字体和同一份数据下采集。首轮检查 900×640、1280×860、1440×1000，另查 1000、1250 附近的布局变化。缩放覆盖 100%、125%、150%，再做一次跨屏切换。主要栏边界和按钮位置允许约 4 个逻辑像素偏差，文字换行由人工复核。控件遮挡、按钮消失、页面整体横向溢出、焦点丢失或无法关闭弹窗均阻止验收。

### 共用控件与操作约定

1. 先实现导航、按钮、输入框、密码框、带搜索的选择框、勾选、页签、表格、分页、树形分组、可调分栏、状态标记、弹窗、确认、提示和进度。每种控件做独立样例，再用于各页。优先验证 `ui.Table`、`ui.TextArea` 及虚拟列表对中文换行和大数据量的适用性。
2. 保留 Ctrl+K 搜索、Tab 顺序、Shift+Tab、Esc 只关闭最上层、焦点回到触发按钮。输入法组词期间不触发提交、保存或审核。普通文本菜单按选区启用剪切和复制，只读选区只可复制，密码框不提供剪切和复制。测试快捷键及读屏名称。
3. 文件与目录选择覆盖点击、拖入、键盘触发、取消、同名重选、中文路径、路径过长和无权限。目录上传保留相对路径，按原规则限制类型和容量。不把目录内容全部预读进内存。链接仅允许经现有校验的 HTTP/HTTPS，通过系统浏览器打开。
4. Markdown 用 [原有渲染规则](https://github.com/Yuuu0109/finesub-knowledge-hub/blob/d214fb83b036bdf19c14d5099c8ca8483d19f534/frontend/src/components/Markdown.vue) 建立对照样本，再评估 `ui/markdown`。保持软换行、表格、代码块、链接选择和复制。禁用原始 HTML 执行与图片加载，显式接管外链。审核差异继续使用服务端给出的修订语义，本地差异才按 [localEditorText.ts](https://github.com/Yuuu0109/finesub-knowledge-hub/blob/d214fb83b036bdf19c14d5099c8ca8483d19f534/frontend/src/localEditorText.ts) 计算。
5. 建立文本偏移转换测试，明确旧 JS 的 UTF-16 单元、Go UTF-8 字节、字符与控件选区的单位。用 CRLF/LF、日文、组合字符和非基本平面字符校验段落定位、查找、剪切与撤销。仅预览时隐藏完整 HTML 注释并保留行号，源码与保存内容保持原样。差异显示前后各 3 行上下文，保留既有的 128 步搜索上限，超过 400 行的单段保留首尾各 200 行和省略提示。

## 5. 逐项迁移清单

每行完成后同时检查正常路径、取消、失败重试、离开后返回、权限和键盘操作。导航顺序、功能名称和可见条件以 [App.vue](https://github.com/Yuuu0109/finesub-knowledge-hub/blob/d214fb83b036bdf19c14d5099c8ca8483d19f534/frontend/src/App.vue) 为准。

### 外壳与离线工作

| 编号 | 现有入口 | 需要保留的行为与完成证据 |
| --- | --- | --- |
| A01 | [DesktopRoot](https://github.com/Yuuu0109/finesub-knowledge-hub/blob/d214fb83b036bdf19c14d5099c8ca8483d19f534/frontend/src/DesktopRoot.vue)、[窗口控制](https://github.com/Yuuu0109/finesub-knowledge-hub/blob/d214fb83b036bdf19c14d5099c8ca8483d19f534/frontend/src/components/WindowControls.vue) | 启动直接进本地首页。未登录隐藏团队菜单。点击品牌回首页。保留已连接状态、本机配置、条件显示的更新入口、窗口控制和离开保护 |
| A02 | [本机配置](https://github.com/Yuuu0109/finesub-knowledge-hub/blob/d214fb83b036bdf19c14d5099c8ca8483d19f534/frontend/src/components/DesktopLocalTools.vue)、[模型选择](https://github.com/Yuuu0109/finesub-knowledge-hub/blob/d214fb83b036bdf19c14d5099c8ca8483d19f534/frontend/src/components/LLMModelInput.vue) | Codex、Antigravity、OpenAI 兼容、Gemini、Anthropic 的当前配置、检测、列表、搜索、手填、刷新和失败恢复。更改地址不带出原密钥。编辑 CLI 路径时不自动执行 |
| A03 | [我的知识库](https://github.com/Yuuu0109/finesub-knowledge-hub/blob/d214fb83b036bdf19c14d5099c8ca8483d19f534/frontend/src/pages/LocalLibrary.vue) | 自动识别 Nonoka X，未识别时手选目录，刷新失败可重试。当前库、本地改动、无库状态、已保存副本和学习归档入口回显正确 |
| A04 | [保存的库](https://github.com/Yuuu0109/finesub-knowledge-hub/blob/d214fb83b036bdf19c14d5099c8ca8483d19f534/frontend/src/components/NonokaSlots.vue)、[管理本地知识库](https://github.com/Yuuu0109/finesub-knowledge-hub/blob/d214fb83b036bdf19c14d5099c8ca8483d19f534/frontend/src/components/NonokaStorage.vue) | 切换、改名、同名区分、占用、排序、位置。禁止删除使用中、个人备份及无法核验的库。一键清理只选无改动的闲置团队库。手动删除有改动的可删副本时，明确原始版与本地版一起删除且无法恢复，删除上一个库后不能再切回 |
| A05 | [提取知识库](https://github.com/Yuuu0109/finesub-knowledge-hub/blob/d214fb83b036bdf19c14d5099c8ca8483d19f534/frontend/src/components/NonokaExtract.vue) | 当前库、SQLite、knowledge 和 rendered 目录，隐私过滤、导出 ZIP、用于汇总和取消清理。在只读副本提取，只有用户明确上传时才传给团队 |
| A06 | [替换与本地合并](https://github.com/Yuuu0109/finesub-knowledge-hub/blob/d214fb83b036bdf19c14d5099c8ca8483d19f534/frontend/src/components/LocalKnowledgeDialog.vue) | 先预览再应用，明确选择冲突、继续合入、手动调用模型、采纳建议。区分正文 ZIP、完整库备份、合并并应用和替换。完整库含历史及私人数据，始终单独确认 |
| A07 | [学习归档](https://github.com/Yuuu0109/finesub-knowledge-hub/blob/d214fb83b036bdf19c14d5099c8ca8483d19f534/frontend/src/components/LearningArchive.vue) | 展示未匹配记录、归档时间、重复数、原因、分页、原始资料与详细记录导出。保存取消无副作用。未匹配私有记录不上传 |
| A08 | [编辑知识库](https://github.com/Yuuu0109/finesub-knowledge-hub/blob/d214fb83b036bdf19c14d5099c8ca8483d19f534/frontend/src/pages/LocalEditor.vue)、[编辑状态](https://github.com/Yuuu0109/finesub-knowledge-hub/blob/d214fb83b036bdf19c14d5099c8ca8483d19f534/frontend/src/useLocalEditor.ts) | 顶栏选择当前库或其他副本，分类、搜索、分栏、草稿标记、只读原因和重新加载。验证选 B 编辑保存后，Nonoka 仍使用 A，B 的内容已改变，A 的文件与活动标记不变 |
| A09 | [词条正文](https://github.com/Yuuu0109/finesub-knowledge-hub/blob/d214fb83b036bdf19c14d5099c8ca8483d19f534/frontend/src/components/LocalEntryDocument.vue) | 编辑、预览、对比、章节、格式帮助、位置恢复、Ctrl+S、Ctrl+F、F3/Shift+F3。保存前确认结构变动。模拟版本变化和外部改写，禁止覆盖其他新内容 |

### 团队与管理

| 编号 | 现有入口 | 需要保留的行为与完成证据 |
| --- | --- | --- |
| B01 | [登录、身份与通知](https://github.com/Yuuu0109/finesub-knowledge-hub/blob/d214fb83b036bdf19c14d5099c8ca8483d19f534/frontend/src/App.vue) | 自助注册仅填账号、密码和团队口令，三项必填。注册成功自动加入对应团队。已有账号即使未加入团队也可登录、改昵称或入组。验证团队切换、当前账号确认管理权限、重启恢复、离线退出与会话失效。切换时清空旧数据，终止旧请求和云端模型任务，搜索、通知、未读计数和轮询均按新团队刷新 |
| B02 | [团队知识库](https://github.com/Yuuu0109/finesub-knowledge-hub/blob/d214fb83b036bdf19c14d5099c8ca8483d19f534/frontend/src/pages/Entries.vue) | 分类、状态、搜索、筛选、我的记录、分页、详情与返回。切到改动审核后，旧请求即便最后返回也不能改回列表 |
| B03 | [主播档案](https://github.com/Yuuu0109/finesub-knowledge-hub/blob/d214fb83b036bdf19c14d5099c8ca8483d19f534/frontend/src/pages/Streamer.vue) | 当前档案、节目与固定环节、年表、关联词条、详情跳转、缺失内容和重试。保留原有专用排版 |
| B04 | [词条详情](https://github.com/Yuuu0109/finesub-knowledge-hub/blob/d214fb83b036bdf19c14d5099c8ca8483d19f534/frontend/src/pages/ReviewPage.vue) | 版本选择、对比、来源、备注、修改与删除提议、草稿恢复、409 冲突、管理裁决。保持筛选队列，下一条、返回列表均定位正确 |
| B05 | [改动审核](https://github.com/Yuuu0109/finesub-knowledge-hub/blob/d214fb83b036bdf19c14d5099c8ca8483d19f534/frontend/src/pages/QuickReview.vue)、[管理员处理](https://github.com/Yuuu0109/finesub-knowledge-hub/blob/d214fb83b036bdf19c14d5099c8ca8483d19f534/frontend/src/pages/Triage.vue) | 成员按 1/2/3、S、Z 判断、跳过与撤回。管理员筛选、编辑、退回、批量批准和按条件发布。输入框和弹窗内不触发热键 |
| B06 | [整理与合并](https://github.com/Yuuu0109/finesub-knowledge-hub/blob/d214fb83b036bdf19c14d5099c8ca8483d19f534/frontend/src/pages/IngestHub.vue)、[提交改动](https://github.com/Yuuu0109/finesub-knowledge-hub/blob/d214fb83b036bdf19c14d5099c8ca8483d19f534/frontend/src/pages/Contribute.vue) | 成员仅见可用入口。保留文件、目录、公开资料、词条选择、删除提议、预检、差异确认和提交。管理员接入已有版本要核对来源、完整勾选与校验值。重复点击不能重复提交 |
| B07 | [本机词条投稿](https://github.com/Yuuu0109/finesub-knowledge-hub/blob/d214fb83b036bdf19c14d5099c8ca8483d19f534/frontend/src/components/StructuredPushPicker.vue)、[回执](https://github.com/Yuuu0109/finesub-knowledge-hub/blob/d214fb83b036bdf19c14d5099c8ca8483d19f534/frontend/src/components/StructuredReceipts.vue) | 分类、搜索、选择、跳过项、摘要、投稿状态、重试和正式回执。仅已发布且有发布 ID 时可绑定，提示退出 Nonoka X。新增绑定切换到副本并保留本机改动，重复绑定无变化时不切库 |
| B08 | [多源汇总](https://github.com/Yuuu0109/finesub-knowledge-hub/blob/d214fb83b036bdf19c14d5099c8ca8483d19f534/frontend/src/pages/MergeWorkbench.vue) | 会话创建、来源上传、建立索引、冲突查看、编辑、按来源拆分、跳过、提交。恢复本机模型任务状态，显示进度，可手动停止，拆分前提示影响 |
| B09 | [导入批次](https://github.com/Yuuu0109/finesub-knowledge-hub/blob/d214fb83b036bdf19c14d5099c8ca8483d19f534/frontend/src/pages/Imports.vue) | 管理员上传、预检、错误明细、确认、状态刷新、失败重试和按批次进入审核。需使用真实测试 worker 验证 |
| B10 | [共享与同步](https://github.com/Yuuu0109/finesub-knowledge-hub/blob/d214fb83b036bdf19c14d5099c8ca8483d19f534/frontend/src/pages/Releases.vue) | 成员可下载本团队当前及历史包、合并或替换、切回个人库。管理员可分组选择、看发布阻塞、生成归档、发布、预览和确认回退。验证补偿修订、内部关系及旧包兼容，历史发布保持不变 |
| B11 | [账号与管理设置](https://github.com/Yuuu0109/finesub-knowledge-hub/blob/d214fb83b036bdf19c14d5099c8ca8483d19f534/frontend/src/pages/Settings.vue) | 自助注册的初始昵称保留账号名原始大小写。点击头像可改昵称和密码。超级管理员创建账号时可指定昵称，也可创建团队、任免团队管理员。验证成员停用与恢复、团队口令创建与撤销、知识库与引擎兼容配置、审计分页和多团队切换。界面和接口都要验证权限 |
| B12 | [桌面更新](https://github.com/Yuuu0109/finesub-knowledge-hub/blob/d214fb83b036bdf19c14d5099c8ca8483d19f534/frontend/src/components/DesktopUpdate.vue) | 启动检查、手动检查、错误与重试、下载进度、等待重启、路由恢复。下载和替换中的关闭保护与编辑草稿联动 |

**旧导航兼容**　采用类型化路由记录页面、词条或批次 ID、筛选、页码、查询和选择。导入旧地址时，`local/edit` 仍为独立选库编辑，`mine` 进入我的记录，`dashboard` 和 `quick` 按身份进入成员或管理员审核。`ingest`、`contribute`、`merge`、`imports/:id` 归入整理与合并。`review/:id` 保留队列，`streamer/:id`、`account`、`settings`、`releases` 保留目标。登录恢复前不发受限请求，未知路由、无权限或旧服务器地址安全回到可用页面。

## 6. 草稿与本机数据交接

**最容易漏掉的数据在当前桌面 WebView 的同源存储里。** 仅复用 AppData 目录不能让 Go 自动读到这些草稿。已下线的独立浏览器站点与桌面端是不同来源，网页草稿不在本次自动迁移范围内。

| 数据 | 旧版依据 | 原生处理 |
| --- | --- | --- |
| 资料目录、配置、知识库副本、个人备份、模型密钥、学习归档、回执映射 | [目录兼容](desktop/profile_slots.go)、[本机配置](desktop/local_config.go) 和现有 Go 服务 | 沿用本机 Go 服务及 `FineSub Review` 到 `FineSub Knowledge Hub` 迁移逻辑。测试中文路径、8.3 短路径、目录已移动和缺失，不批量重写数据库 |
| 登录状态 | [会话](desktop/session.go) 与 Windows DPAPI | 沿用服务器作用域和密文格式，保持过期时间。禁止复制 Cookie 到草稿和日志 |
| 本地正文与版本 | `finesub-local:{libraryKey}:draft:{entryID}` | 以真实库标识隔离。保留正文和基线版本，300 ms 延迟保存，离开时立即写盘 |
| 本地导航 | `finesub-local:{libraryKey}`、同前缀的 `:position:{entryID}`、`finesub-local-editor-width` | 记录最后词条、滚动位置与分栏宽度。布局变化时限制到可见范围 |
| 团队草稿 | `{DEFAULT_SERVER}:finesub-edit:{userID}:{entryID}` | 保留正文、来源、基线修订和删除标记，400 ms 延迟保存。验证当前服务、用户与团队后再显示，归属不明先隔离 |
| 更新后的页面 | `{DEFAULT_SERVER}:finesub-update-route` | 只解析一次白名单路由，通过权限复验再恢复。不接受任意 URL |

### 从旧版到原生版

1. **先做过渡版**。沿用原 WebView2 用户目录和协议映射。按 [Windows 导航配置](desktop/main.go)，`mygo://localhost/` 在 WebView2 中实际对应 `http://mygo.localhost`。用运行时 `location.origin` 与已知测试草稿确认来源，隔离 Vite 回环开发地址。按 [workflow.ts](https://github.com/Yuuu0109/finesub-knowledge-hub/blob/d214fb83b036bdf19c14d5099c8ca8483d19f534/frontend/src/workflow.ts) 的顺序先读 localStorage，缺失再读当前会话可见的 sessionStorage。只提取上表允许的键，不直接读写 WebView2 的 LevelDB。已结束会话且未持久化的数据无法保证恢复。
2. **先验证再接管**。由 Go 在当前 Windows 用户的应用数据目录建立带版本号的状态文件。记录来源、稳定键、基线版本和校验值，正文等敏感内容沿用当前用户保护机制。先写临时文件，关闭后校验并原子替换。为每个草稿记录导入结果，日志只记数量、失败类别和匿名标识。
3. **处理重复和冲突**。相同键和相同内容跳过。双方都变动时保留两份供选择。缺失库、损坏数据和其他身份的草稿单独隔离。明确记录已删除草稿，防止再次导入时复活。不能通过改名、换团队或多开窗口覆盖原稿。
4. **把握更新时机**。过渡版启动时同步一次，编辑、丢弃、保存时继续同步。点击下载更新前强制完成写入，替换完成到重启间的修改也要同步。更新和关窗前若持久化失败，阻止继续，允许重试或另存。旧记录在通过恢复验收前保留。
5. **支持跳版**。旧更新器可能直接安装最新版本，不能假设每个人都启动过过渡版。准备可独立运行、使用相同资料目录和来源的签名旧版导出工具，限定为离线导出。旧进程退出后才允许单独运行。原生程序无迁移记录时提示可恢复旧数据，允许稍后导入。没有 WebView2 时仍能运行原生版，原资料保留，不能把未读到的数据标成迁移完成。
6. **验证双向恢复**。用同一份隔离资料分别运行旧版、过渡版、原生版与回退版。核对每个键和正文校验值，测试重复导入、中断、磁盘满、其他进程修改和不同 Windows 用户。为回退版提供读取新状态或显式导出再导入的途径，禁止用迁移前整目录覆盖新稿。

## 7. 云端接口与权限

### 历史基线与当前登录要求

| 对照环境 | 已知能力 | 迁移要求 |
| --- | --- | --- |
| 上次交付包 `fba01ee` | 56 条路径、62 个操作。当时提供基础团队功能，缺少新增回执接口 | 服务端不支持个人账号时提示升级，保留本机功能 |
| 本地基线 `62a3410` | 58 条路径、64 个操作。含 [结构化投稿和回执](backend/app/contributions.py) | 在支持个人账号和回执的服务上验证从选择本机词条到审核、发布、回执绑定及学习归档的完整流程 |

两份历史基线都可能报告 `0.5.0`。实施时在隔离部署中核对目标服务的 OpenAPI 和真实响应，检查字段、枚举和上传语义。启动登录前检查 `GET /api/bootstrap` 的 `account_auth` 和 `initialized`。只有 `account_auth` 为 `true` 时才使用团队登录功能。服务端部署独立安排。

- **能力判定**　登录后，在涉及结构化投稿的页面按需读取现有 `GET /api/contributions/receipts?page=1`。仅在接口与响应结构符合预期、团队配置也允许时启用。详情使用 `GET /api/contributions/receipts/{push_id}`。列表接口明确不存在时提示需要升级服务。单条回执不存在、权限不足、登录失效和网络失败分别处理。禁止把结构化包悄悄降级成普通文本上传。
- **请求协议**　沿用 [newReviewClient](desktop/main.go)，同源 Cookie、拒绝重定向、连接和 TLS 各 15 秒、响应头 30 秒、普通请求总超时 120 秒。固定服务地址只留一个配置来源，正式版 HTTPS，开发只允许受控回环地址。对齐路径校验、查询编码、JSON、multipart、CSRF、校验错误和中文提示。禁止在界面和日志回显敏感值。
- **账号与权限**　个人账号通过 `/api/auth/sign-in` 登录。`/api/auth/login` 仅供已获授权的当前账号确认管理权限。`/api/auth/logout` 退出管理员登录，`/api/auth/leave` 退出账号。验证密码错误、改密、断网重开及成员资格变化。
- **会话恢复**　启动先显示本地首页，有已保存的个人账号会话时才后台复验 `/api/auth/me`。个人会话最长 30 天，重启、切换团队不续期。管理员会话仅保存在内存中，当次运行有效，最长 12 小时。
- **错误分支**　账号登录或确认管理权限时收到 401，提示核对凭据。其他需要身份的 401 和「会话校验失败」403 清理相应状态，普通权限 403 保留登录。409 保留当前草稿并展示最新版本。请求中断时先查询已有结果，投稿、发布、回退不得盲目自动重发。
- **目录投稿**　直接选择 rendered 下 common、streamer、style 中的合规 Markdown 文件，保留原相对路径与 `relative_json` 对应顺序。检查 900 个文件、单个 2 MiB、总计 30 MiB 的边界值和超限提示。
- **结构化投稿**　仅在服务能力和 FineSub 0.9.0 或 0.10.0 团队配置同时满足时开放。按 [structuredPush.ts](https://github.com/Yuuu0109/finesub-knowledge-hub/blob/d214fb83b036bdf19c14d5099c8ca8483d19f534/frontend/src/structuredPush.ts) 保留最多 2,000 条和 30 MiB 限制。生成预览前核对库清单，先按服务器、团队、用户保存本机映射。提交与重试复用同一预览字节和 `idempotency_key`，选择或身份变更后重新预览。
- **隐私边界**　结构化投稿只上传正式交换包，节点对应表、原目录、个人历史和模型密钥留在本机。模型只有在用户明确启动后处理指定内容，并保留外发范围提示。用测试服务捕获请求体核验边界。
- **包与替换**　保留中文文件名解析、保存取消、下载中提示、SHA-256、包清单、SQLite 文件头、个人库备份、锁和日志检查。优先使用预编译 Nonoka 包，旧包沿用现有引擎兼容流程。遇到坏包、运行中、只读、版本不支持或磁盘不足时，验证原库未被修改，`glossary/` 保留。

## 8. 测试与通过条件

### 从现有检查迁到原生验证

以下为迁移时要复现的覆盖范围。当前计划没有运行原生客户端。测试组数用于追踪覆盖，最终以每个业务动作和结果都被验证为准。

| 旧版依据 | 原生验收 |
| --- | --- |
| [前端单测](https://github.com/Yuuu0109/finesub-knowledge-hub/blob/d214fb83b036bdf19c14d5099c8ca8483d19f534/frontend/tests) 的文本、工作流、地址和传输规则 | 先从 TS 输出脱敏样本和预期结果，用 Go 表驱动测试逐条比对。覆盖空文本、重复行、换行、文件名和编码 |
| [桌面交互 47 组](https://github.com/Yuuu0109/finesub-knowledge-hub/blob/d214fb83b036bdf19c14d5099c8ca8483d19f534/scripts/verify_desktop_ui.mjs)，含[编辑](https://github.com/Yuuu0109/finesub-knowledge-hub/blob/d214fb83b036bdf19c14d5099c8ca8483d19f534/scripts/verify_editor_ui.mjs)与[存储](https://github.com/Yuuu0109/finesub-knowledge-hub/blob/d214fb83b036bdf19c14d5099c8ca8483d19f534/scripts/verify_storage_ui.mjs) | 用 [MyGo 原生界面测试](https://mygo.run/docs/ui/testing) 的 `ui.NewTester` 跑输入、滚动、焦点、弹窗和状态。系统能力用真实窗口验证。给每条旧检查登记对应的新用例 |
| [工作台 9 组](https://github.com/Yuuu0109/finesub-knowledge-hub/blob/d214fb83b036bdf19c14d5099c8ca8483d19f534/scripts/verify_workbench.mjs)、[团队联测](https://github.com/Yuuu0109/finesub-knowledge-hub/blob/d214fb83b036bdf19c14d5099c8ca8483d19f534/scripts/verify_team_ui.py) | 隔离的 API、数据库与真实 worker，两个成员和一个管理员完成导入、冲突、裁决、发布、回退。下载文件校验值与发布记录一致 |
| [结构化投稿](https://github.com/Yuuu0109/finesub-knowledge-hub/blob/d214fb83b036bdf19c14d5099c8ca8483d19f534/scripts/verify_structured_push_ui.mjs)、[学习归档](https://github.com/Yuuu0109/finesub-knowledge-hub/blob/d214fb83b036bdf19c14d5099c8ca8483d19f534/scripts/verify_learning_archive_ui.mjs) | 缺少回执接口时限制对应操作，验证回执、重复提交、首次与重复绑定、改动后绑定、归档恢复与隐私。B04、B05 修改结构化投稿正文前须提示，新修订不继承原误听词、内部关系和发布回执，保存后再读取核对 |
| [Go 桌面单测](desktop)、[实际编辑集成测试](desktop/local_editor_integration_test.go) | 保留原测试，新增服务注入、关闭协调、任务取消、会话、跨版本草稿与文件锁。提供 `REVIEW_TEST_NONOKA_APP` 在临时副本上做真实引擎验证，未提供时记录跳过 |
| [打包验证](scripts/verify_desktop.mjs)、[Windows CI](.github/workflows/desktop.yml) | 验证无前端资源启动、Windows GUI 子系统、图标、便携包、签名、坏包拒绝、旧快捷方式、原位更新与重启 |

### 必测环境和数据

- **机器**　Windows 10/11 x64，普通用户权限、中文用户目录和不同缩放。分别测真实显卡与远程桌面或软件渲染。用独立虚拟机或干净测试镜像验证缺少 WebView2 时的完整冷启动，不卸载日常电脑上的运行时。
- **输入与可访问性**　中日文输入法候选位置、组合输入、移动光标、框选、多行粘贴、撤销重做、Ctrl+F、F3、快捷键冲突、右键菜单、键盘独立完成主要任务和读屏标签。无窗口测试不能替代真实输入法。
- **本地数据**　空库、一个个人库、两个同名团队副本、只读库、未保存改动、历史记录、旧格式 ZIP 和损坏样本。每次操作前后比对活动库、指定副本、备份、历史和隐私目录。只使用脱敏测试资料，禁止接入真实用户库执行破坏性测试。
- **团队数据**　未登录、成员、管理员、超级管理员、两个独立团队。校验同团队可用、跨团队不可见、角色降级后缓存清空。测试离线、延迟乱序、401/403/409、超时与断点恢复。写入测试只对隔离服务运行。
- **稳定性**　反复切页、快速换库、长任务取消、退出后检查临时目录与进程。模拟磁盘满、文件占用、异常退出、更新失败和重复启动。合并任务失败后能够再次发起，旧响应不能覆盖新的选择。

### 性能与发布门槛

由 P0 固定机器和样本。建议用 1,000 和 10,000 条列表、100 KB 与 1 MB 中日文正文以及一组大量增删的差异做压力测试。样本仅用于测量性能，不改变现有业务容量限制。

| 指标 | 测量方法 | 建议通过标准 |
| --- | --- | --- |
| 冷启动、空闲资源 | 同机同库各 10 次，记录首个可操作画面耗时、空闲 60 秒的进程树私有内存和 CPU。旧版计入所属 WebView2 子进程 | 原生启动和内存中位数不差于基线，记录实际变化。发现回归先定位，不预设节省比例 |
| 编辑与交互 | 连续键入、搜索、跳转、滚动、切换 50 次，记录从输入到画面更新的时间 | 普通键入反馈 P95 目标不超过 100 ms。重计算可取消，滚动和窗口拖动无持续冻结 |
| 视觉与功能 | 对照第 4 节截图和 A01–B12 清单，两版本跑同一批数据 | 所有关键路径通过。无数据丢失、误替换、越权、隐私外发、无法升级、输入不可用等阻断问题 |
| 去除 WebView | 无前端源码和 dist 的干净构建，检查运行进程及原生主窗 `Page()`，再在无 WebView2 环境走离线与团队操作 | 主窗不创建页面，应用进程树没有因本程序界面启动的 WebView2 子进程，不要求用户安装 WebView2 |

每次验收保留提交、构建类型、样本版本、用例编号、实际结果、截图、失败和跳过项。将构建通过、模拟测试通过、真机验证通过、已发布分别记录。缺失真实引擎或真实 Windows 证据时标为未验证。

## 9. 构建发布和回退

### 构建链调整

1. **并行验证**。在 [.github/workflows/desktop.yml](.github/workflows/desktop.yml) 加独立原生任务，使用锁定版 MyGo CLI。迁移期保留现有 Vue 构建和 Playwright 用例。两个任务使用分离的目录与缓存，均跑 Go 单测，原生任务增加无窗口用例和 Windows 真机验收记录。
2. **迁移打包检查**。[release_config.mjs](scripts/release_config.mjs) 当前读取 frontend/package.json，[package_desktop.mjs](scripts/package_desktop.mjs) 检查 Vite 的 `assets/` 和 `index-` 字符串。原生版改为校验 [mygo.json](desktop/mygo.json)、Go 版本常量、[更新日志](CHANGELOG.md)、标签、图标资源、GUI 子系统、原生启动与签名。替换检查后同步改测试，保留旧版校验直到回退构建可复现。
3. **维持更新协议**。沿用 `FineSub Knowledge Hub.exe`、`com.finesub.review`、`finesub-review`、`desktop-v` 标签、现有信任公钥、`finesub-review-<版本>-windows-amd64.tar.gz`、`update-windows-amd64.json` 和校验文件。保留 [legacy 启动器](desktop/cmd/legacy/main.go) 与旧快捷方式。发布继续使用便携版，不增加安装器入口。
4. **校验实际安装时机**。按 [MyGo 更新机制](https://mygo.run/docs/updates) 和现有包装行为，保留启动检查缓存 24 小时、手动检查、开发版禁更新、下载进度与签名失败提示。Windows 的 `DownloadUpdate` 已经校验并替换文件，`ApplyUpdate` 只负责重启。已替换后显示「已安装，重启生效」，不能把关闭弹窗标成取消安装。
5. **清理依赖**。正式切换后，原生应用构建不再依赖 pnpm、Vite、Vue、TypeScript、`desktop/ui`、`mygo://` 页面、fetch 插件和 JS 绑定。仍用于签名校验或发布的 Node 脚本可先保留。若要求 CI 也完全没有 Node，另做等价的 Go 发布工具并验证生成物。保留 Python 引擎、协议文件、图标与许可证。

### 推出顺序

| 步骤 | 对象与内容 | 放行条件 |
| --- | --- | --- |
| 1. 对照构建 | 仅开发环境运行两个独立版本，使用相同测试样本的两份副本 | P1 通过，差异已登记，旧版构建可以重现 |
| 2. 兼容过渡版 | 现有 WebView2 用户，加入草稿交接和恢复功能 | 同源导出、写盘失败保护、跳版导出工具和反向恢复演练通过 |
| 3. 原生内部试用 | 先离线用户，再由成员和管理员在隔离团队使用，采用独立产物，不写入正式更新源 | 至少完成一轮真实编辑、合并、分享、发布、下载、回退和重启恢复 |
| 4. 候选版 | 固定代码和样本，建议观察 5 个工作日，修复阻断问题后重测 | 真机、升级、回退和性能报告齐全。旧版、过渡版直接升级及原生版再次升级均通过 |
| 5. 正式切换 | 按既有发布审批流程签名发布，现有用户仍走原更新源 | 检查正式下载、签名、版本、启动、登录与副本，保留上一套可复现源码及构建依赖 |
| 6. 旧链路退役 | 原生稳定版至少完成一次后续升级，兼容恢复路径可单独取得 | 清理旧页面、嵌入和开发脚本、旧 CI 与无用依赖。更新桌面说明、开发方式和测试说明，不删除用户资料 |

当前更新器读取符合标签要求的最新正式发布。试用阶段用独立分发或预发布，不假定正式渠道支持按百分比推送。发布时再确定版本号并同步更新日志。本计划不预先占用版本号。

### 回退演练

| 情况 | 操作 | 回退后核验 |
| --- | --- | --- |
| 内部试用不达标 | 停止切换，默认构建继续使用旧入口。原生试用与正式资料隔离 | 旧版能独立构建、启动和更新 |
| 草稿导入失败或库归属不明 | 中止对应项目导入，保留两份数据。修复映射后按稳定键重试 | 核对草稿数、内容、基线版本、活动库及个人备份 |
| 更新签名、网络或替换失败 | 保留现有可执行文件，提示重试，核对实际文件版本 | 原版仍能启动，未宣称安装成功 |
| 已安装原生版后发现阻断问题 | 暂停推广。使用同一签名链发布更高版本号的兼容修复版。若原生版无法启动，提供经验证的手动恢复便携包与草稿恢复工具 | 先备份新状态，验证恢复端能读新草稿。无 WebView2 的机器优先用原生修复版，不强制退回依赖 WebView 的程序 |
| 团队服务缺少接口 | 不支持个人账号时提示升级服务端，保留本机功能。已支持账号但缺少某项接口时，只暂停依赖该接口的操作 | 不回滚云端数据库，不重发已经成功的投稿和发布 |

## 10. 第一轮可直接执行的任务

第一轮只完成 P0 和 P1。交付物是内部测试程序、迁移对照表、样本、截图、实测数据和继续或暂停的建议。正式客户端、真实知识库、线上 API 与更新源均保持现状。

- [ ] **第 1–3 人日**　按第 5 节编号记录基线。准备独立 Windows 用户目录、两套库副本、两套 API 样本和一套脱敏长文。录下完整的编辑、保存、冲突、换库和升级恢复结果。
- [ ] **搭出原生窗口**　使用当前锁定版编译。保留标题栏、品牌、侧栏、分栏、菜单和弹窗。核对最小窗口、缩放和中文字体。验证没有前端资源和 WebView2 时可启动。
- [ ] **走通最难的一条路径**　从当前库 A 进入「编辑知识库」，选择副本 B，连续输入中文和日文，查找、预览、比较，保留未保存草稿并关闭。重开恢复，在 B 保存，重新读回，确认 A 未变化。模拟 B 被外部更新，确认旧内容没有覆盖新版本。
- [ ] **验证迁移和任务边界**　在隔离旧版产生草稿，导出后重复导入两次。模拟写入失败、快速关闭、错误账号和更新重启。打开万行列表，同时运行可取消的后台任务，验证窗口不冻结、焦点不跳动、不会重复请求。
- [ ] **验证交付可行性**　产出无 Vue 资源的测试 EXE。用测试密钥与隔离更新源演练跨版本下载、验签、失败保护和重启。正式包只信任既有发布公钥，不携带测试密钥或测试地址。
- [ ] **第 7–11 人日内完成评审**　将实测差异列成「已保留、需补实现、阻断」三类。给出原型证据、技术取舍和修订后的分阶段估算，达到 P1 放行条件后再进入 P2。

### 实施参考

项目依据为 [桌面使用与交付](DESKTOP.md)、[团队与引擎兼容](TEAM_REVIEW.md)、[设计规范](DESIGN.md) 和 [脚本兼容说明](scripts/COMPATIBILITY.md)。框架参考 [MyGo 原生窗口](https://mygo.run/docs/ui/windows)、[原生界面测试](https://mygo.run/docs/ui/testing) 和 [更新机制](https://mygo.run/docs/updates)。在线文档可能对应较新版，示例调用以 `go.mod` 锁定模块中的 `docs/ui/README.md`、`windows.md`、`views.md`、`testing.md` 及实际编译结果为准。
