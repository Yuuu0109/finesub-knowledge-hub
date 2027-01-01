# FineSub Knowledge Hub 桌面版

Windows 客户端用 MyGo 0.7.1 和系统 WebView2 运行 Vue 界面。可以离线管理本机知识库。需要共享时再连接团队服务器。桌面端没有内置 Python 解释器或 FineSub 引擎。操作 SQLite 时使用本机 Nonoka X 的配套运行环境。详细步骤见[协作指南](TEAM_REVIEW.md)。

Windows 客户端固定连接内置团队服务器。若旧版保存了不同的服务器地址，升级后首次点击「登录」会显示新的目标地址。确认切换后才会连接并保存该地址。取消会保留原设置，仍可离线使用本地知识库。FineSub 原生共享库仍需单独配置。

[原生 Go 桌面端迁移计划](NATIVE_UI_MIGRATION.md)记录后续方案、工作量和验收标准。下文描述当前 WebView2 版本。

## 云服务器

使用项目根目录的 Compose 部署 FastAPI、worker 和 PostgreSQL。客户端通过 HTTPS 访问团队 API，界面资源内嵌在桌面程序中。参见 [README](README.md#postgresql--docker-部署)。`COOKIE_SECURE=true`，数据库无需开放公网端口。服务器根路径须提供 `/api/*`，可通过 `/api/health` 检查 API 和数据库连接。

桌面版通过 MyGo 的 fetch 插件发起请求：真正发出请求的是 Go 侧，它持共享 cookie jar、不跟随重定向、可读全部响应头，因此沿用服务端会话 Cookie、管理员权限和 CSRF 校验。无需添加跨域白名单，也无需将 Cookie 改成 `SameSite=None`。Cookie 由 Go 侧管理，不通过前端读取；不要复制或发布应用缓存目录。客户端只能请求 HTTPS API（本机调试允许 HTTP 回环地址），禁止跟随 API 重定向。界面由 Go 侧注册的 `mygo://` handler 提供，这是附加 CSP 的唯一办法——MyGo 自身没有 CSP 配置项。

## 使用

下载发布页的免安装程序 `FineSub Knowledge Hub.exe`，双击直接运行，不需要安装 FineSub。本说明针对免安装 EXE；`mygo build` 同时产出 NSIS 安装器，暂不随 Release 发布。需要系统已具备 WebView2 Runtime。设置与会话仍保存在系统应用数据目录，免安装不代表所有数据都随 EXE 移动。

1. 启动后直接进入「我的知识库」。未登录或尚未加入团队时可提取、替换和合并本机文件，也可切换已经保存在电脑上的副本。登录并进入团队后可使用云端知识库、搜索、通知和审核功能，如需反馈可打开「团队知识库 → 改动审核」。
2. 点击右上角「登录」，选择「账号登录」或「注册账号」。详见[账号与团队](TEAM_REVIEW.md#账号与团队)。服务器不支持个人账号时，请联系维护者更新服务端。
   - 自助注册只填账号、密码和团队口令，三项必填。注册成功后自动加入对应团队。初始昵称沿用输入的账号名，保留大小写。
   - 已有账号即使尚未加入团队也可登录。点击头像修改昵称，再点「保存昵称」。点击左下角「加入团队」或当前团队名称，可在「我的团队」加入或切换团队。
3. 管理员可在「管理设置」管理本队成员和团队口令。管理权限仅当次运行有效，最长 12 小时。重启后只恢复个人账号登录，点击「管理员登录」并输入当前账号的密码可重新确认权限。
4. 个人账号登录最长保留 30 天，重启或切换团队不会续期。桌面端用当前 Windows 用户的 DPAPI 加密保存个人账号会话，按服务器协议、主机和端口隔离。账号密码和管理员会话不写入磁盘。共用电脑用完后，管理员先点「退出管理员登录」，再点「退出账号」。
5. 在「本机配置」中可设置模型和检查更新。密钥只保存在本机，不上传团队服务器。
   - **选择模型**。在「本机模型」选择提供方。Codex 和 Antigravity 通过已安装的 CLI 查询，留空可用 CLI 默认模型。OpenAI 兼容、Gemini 和 Anthropic 先确认接口地址，再填写密钥，列表会自动加载。点击「模型名称」可按模型 ID 或显示名称搜索，选中后保存的是模型 ID。也可直接输入完整 ID，刷新列表不会覆盖输入。
   - **刷新与切换**。点击「刷新」可重新查询。手动修改 CLI 路径后，点击「刷新」或保存配置才会运行新路径。模型查询不发送汇总内容，不修改已保存的配置。已保存的密钥仅用于原提供方和接口地址，切换地址后需为新地址输入对应的密钥。服务未提供列表或查询失败时，仍可手动填写并保存。
   - **替换本机知识库**。先完全退出 Nonoka X。打开「共享与同步」，可点击当前版本的「一键替换到本机 Nonoka」，也可在历史发布卡片右侧点击「替换到本机 Nonoka」。两处都使用所选版本的校验值。
     - 普通成员登录并切换到目标团队后，可下载本队当前或历史版本的知识库包，并在桌面端一键替换。审核归档、发布和回退仍限管理员。
     - 客户端优先使用服务器预编译的 Nonoka 包。旧版本没有预编译包时，客户端使用已安装的 Nonoka X 运行环境和内置 FineSub 0.9.0 在临时目录转换并回读。需要专用兼容工具、无法完整导入或校验不通过时会停止替换。
     - 客户端核对 SHA-256、包清单和 SQLite 文件头，检查运行标记、文件锁和未写回的日志。首次替换会自动备份原个人库，只切换 `knowledge.sqlite` 与 `rendered/`，保留 `glossary/`。在「共享与同步」点击「切回个人库」，或点击「管理知识库」进入「我的知识库」，切换已保存的知识库。
   - **用模型汇总**。在「多源汇总」点击「开始本机汇总」，用已配置的模型处理内容冲突和待整理笔记。可查看进度或随时停止。CLI 模式在空临时目录执行，不继承 API 密钥。
   - **Codex 登录检测**。「检测连接」通过 `codex login status` 检查当前登录目录中是否有登录凭据。检测时不发送提示词，不验证模型额度或汇总环境。登录目录里有 `AGENTS.md` 或 `AGENTS.override.md` 也能检测。
   - **Codex 文件隔离**。汇总材料只通过标准输入交给 Codex，所选模型会收到这些材料。汇总时禁用本机工具，沙箱只允许读取本次任务的空工作目录。需要支持命名权限配置的 Codex CLI，Windows 使用 MXC。隔离配置不受支持时，汇总会停止。
     - Codex CLI 仍使用本机登录，登录目录在工作目录之外。若登录目录有 `AGENTS.md` 或 `AGENTS.override.md`，请在单独的目录登录 Codex，再在「本机模型」中填写该目录的 `CODEX_HOME`。使用 `scripts/local_runner.py` 时可通过 `--codex-home` 指定同一目录。

### 我的知识库

客户端自动检查 Nonoka X 默认目录中的 `knowledge.sqlite`。已手动选过且仍有效的目录会优先沿用，失效后重新查找默认目录。只有未识别到知识库时，「我的知识库」才会显示「选择文件夹」。请选择直接包含 `knowledge.sqlite` 的文件夹。

首页的三个工具均在本机处理文件。读取 SQLite 或应用到本机时，需要 Nonoka X 的运行环境和配套的 FineSub 0.9.0 引擎。应用前请完全退出 Nonoka X。

- **替换知识库**。选择 SQLite、知识库文件夹、提取 ZIP、发布 ZIP 或 Nonoka 预编译包。核对来源、词条数和存放位置，再点击「确认替换」。完整数据库通过快照保留历史和可见性。应用时自动保存原库。要切回原库，在「已保存的知识库」中点击对应的「切换」即可。
- **合并知识库**。以当前库为基础，选择一个来源，核对自动整理和待选择的词条，再按需「继续合入」。也可从团队版本页点「合并到本机」。本地操作无需管理员确认，启用模型前请核对允许发送的内容。没有 Nonoka 运行环境时仍可手动处理普通 Markdown 或 ZIP。
- **保存合并结果**。「合并并应用」会切换到新库，可切回原库。「另存正文 ZIP」仅保存正文和分类索引。使用 SQLite 基础库时还可以「另存完整库」，保留基础库全部历史和私人内容。完整备份请勿对外分享。勾选「包含仅自己可见的内容」会禁用模型，并尝试导入能匹配的学习事件和证据。
- 合并 SQLite 时，默认跳过仅自己可见的内容。需要合并个人词条时勾选「包含仅自己可见的内容」。Markdown 和提取包中的正文缺少完整的可见性标记，分享前请检查。

### 学习归档和团队回执

- 合并时勾选「包含仅自己可见的内容」，应用或另存完整库前会先保存导入的 SQLite 快照和学习记录索引。归档校验失败会停止合并。若随后切换知识库失败，已保存的归档仍可用于恢复来源。单纯预览、另存正文 ZIP 或仅合入普通团队正文不会产生私人学习归档。
- 从「我的知识库 → 更多知识库操作 → 学习归档」可按来源查看未匹配的记录，另存 JSONL 明细或来源 SQLite。明细里的记录编号可在来源库中查询。未匹配的记录不会变成当前成员的学习记录。
- 「整理与合并 → 提交改动 → 本机词条」只在点击发送预览后上传勾选的公开数据。发布后在「发布回执」中确认绑定。原投稿电脑、身份和库缺一不可。详见[结构化词条投稿](TEAM_REVIEW.md#从本机提交结构化词条)。
- Windows 默认将归档保存在 `%APPDATA%\FineSub Knowledge Hub\nonoka-slots\learning-archives`，本机投稿对照保存在同级 `share-pushes`。两处都是本机私人数据，未额外加密，不随团队包或合并备份分发。清理或迁移电脑前请另行备份，勿上传到团队。
- 桌面版内置 [FineSub 0.10.0 原始投稿模块和许可证](desktop/third_party/finesub/README.md)，在本机已校验的 Nonoka X 引擎中执行。更新引擎或分发客户端时应同步检查源文件校验值和 GPLv3 的分发要求。

### 管理本地知识库

打开「我的知识库」，在「已保存的知识库」旁点击「管理本地知识库」。名称下方只显示本机保存时间。同名知识库用序号区分。右侧显示原始版和本地版合计占用的空间。可按名称或占用排序，展开「存放位置」查看目录。Nonoka X 工作库、WebView2 缓存和导出的 ZIP 不计入这里。

- 点击名称旁的铅笔图标打开「重命名知识库」，只修改本机显示名称。个人库和正在使用的知识库也可以改名。改名不影响云端名称、文件夹或知识库内容，更新同一知识库时保留自定义名称。
- 「一键清理」仅选择当前未使用、没有本地改动并通过校验的团队知识库。确认前会列出清理范围和预计释放空间。
- 有本地改动的知识库、本机导入库和合并结果需要手动选择。删除会同时移除本机保存的原始版与本地版，无法撤销。
- 当前使用的知识库、个人库备份和无法安全核对的知识库禁止删除。清理不会修改 Nonoka X 工作库或云端知识库。

### 提取知识库

在「我的知识库」点击「提取知识库」，选择当前知识库、知识库文件或文件夹。提取可离线进行，不会切换本机正在使用的知识库。

- 读取 `knowledge.sqlite` 或包含它的 `knowledge` 文件夹时，需要已安装的 Nonoka X 运行环境及配套的 FineSub 0.9.0 引擎。程序只读打开原库，在副本上提取。默认跳过仅自己可见的词条和内容。
- 也可直接选择 `rendered` 文件夹，无需安装 Nonoka X。这类文件没有可见性标记，分享前请自行检查。两种方式都会移除标有「中之人」「真实姓名」「隐私」的行，无法自动识别所有私人信息。
- 点击「保存到电脑」生成 ZIP，可交给管理员在「整理与合并 → 多源汇总」中选择。管理员也可直接在汇总任务中提取并点击「用于汇总」。只有点击「上传到团队」才会上传所选文件。

## Windows 开发与打包

桌面端从 [frontend/src/server.ts](frontend/src/server.ts) 的 `DEFAULT_SERVER` 读取团队服务器地址。地址变化时，维护者需修改该常量，重新构建并发布桌面版。发布时使用 HTTPS 服务器根地址，不要附带 `/api`、账号、密码、查询参数或片段。调试本机服务时，先[启动 API 和 worker](README.md#本机启动团队服务)，在调试构建中将 `DEFAULT_SERVER` 设为 `http://127.0.0.1:8765`。默认客户端不会自动连接本机服务。

本机轻量方案：使用仓库现有 GitHub Actions 的 **Windows desktop build**。Go 工具链、mygo CLI 和编译缓存由 Windows 云端 runner 提供，本机只需下载最终免安装 EXE；修改代码时可以仅运行 Node/Go 检查。构建与公开发布分开，Actions 不会自动创建 Release。

桌面端图标由 [icon.png](frontend/src/assets/icons/icon.png)（1024×1024）生成。MyGo 构建时读取这张 PNG，自动生成 16、24、32、48、64、128、256 像素的图标并写入 EXE。

侧栏使用 `frontend/public/favicon.png`（128×128）。替换图片时，将 `Brand.vue` 和内嵌页面中对应的缓存标记更新为 `icon.png` 的 SHA-256 前八位。旧版原稿 `mika-source.png` 和 `source.svg` 仅作留存。

需要 Node.js 22.12+、pnpm 11 和 Go 1.27.3（`desktop/go.mod` 声明；`GOTOOLCHAIN=auto` 时自动获取）。**不再需要 Rust、MSVC 和 Visual Studio C++ Build Tools**。签名发布还需要 mygo CLI 0.7.1，用户侧仍需 WebView2 Runtime。

桌面界面依赖 MyGo 提供的窗口和本机服务。Vite 只提供开发资源，团队请求由 Go 发出。前端依赖使用 [hoisted 布局](frontend/pnpm-workspace.yaml)，避免 Windows 未启用开发者模式时创建符号链接失败。

在仓库根目录运行以下命令。

```powershell
pnpm --dir frontend install --frozen-lockfile
pnpm --dir frontend test:desktop
pnpm --dir frontend build
node scripts/embed_frontend.mjs           # 把 frontend/dist 拷进 desktop/ui/，供 go:embed
cd desktop
# 可选：设置后用已安装的 Nonoka X 引擎在临时目录测试旧发布包转换
# $env:REVIEW_TEST_NONOKA_APP = Join-Path $env:APPDATA 'Nonoka X'
go test ./...
go build -trimpath -o finesub-knowledge-hub.exe .   # 未签名，应用内更新不可用
go install github.com/egoist/mygo/cmd/mygo@v0.7.1
mygo build                                # 签名发布版，需 MYGO_UPDATER_PRIVATE_KEY
cd ..
node scripts/verify_desktop.mjs
node scripts/package_desktop.mjs
```

本地免安装预览版在完成前端嵌入和 `mygo build` 后，在仓库根目录执行 `node scripts/package_desktop.mjs --preview`。使用自定义构建目录时可在命令后传入包含 EXE 的目录，例如 `node scripts/package_desktop.mjs --preview .cache/nonoka-preview/windows-amd64`。预览版固定输出到 `output/desktop-preview/windows-amd64/FineSub Knowledge Hub.exe`。如果旧版正在运行，请先正常关闭再更新。

打包脚本先暂存并校验新包，再替换同名输出。成功后，预览版清理以前生成的临时预览包和备份，签名版清理 `output` 中版本号更低的正式桌面包。清理只处理文件清单和 SHA-256 均匹配的桌面包，跳过目录联接、额外文件和被修改的历史包。服务器更新包、应用数据和个人知识库备份不参与清理。

`embed_frontend.mjs` 必须先跑：外壳把页面嵌进可执行文件，跳过这一步的产物一旦离开仓库就报「找不到前端」。它会先清空 `desktop/ui/`（保留 `.gitkeep`）再拷贝，避免 Vite 的旧哈希资源残留被一起嵌入。

产物在 `desktop/build/windows-amd64/`：包含免安装便携版 `FineSub Knowledge Hub.exe`、更新归档 `finesub-review-<版本>-windows-amd64.tar.gz`（应用内更新器验签并就地替换的对象）、`update-windows-amd64.json`（含 Ed25519 签名与发布说明），以及 MyGo 默认一并生成的 NSIS 安装器与 `install.ps1`。`scripts/package_desktop.mjs` 会先校验 `desktop/mygo.json` 与 `frontend/package.json` 版本一致、`CHANGELOG.md` 存在该版本小节，再**仅暂存便携版与应用内更新必需文件**（排除 `*-setup-*.exe` 安装包和 `install.ps1`）到 `output/desktop-<版本>/`，并为暂存产物重新生成 `SHA256SUMS`。随后由 `scripts/verify_desktop.mjs output/desktop-<版本> --portable-only` 再次验签并确认发布目录中不含任何安装包。Node 与 Go 仅用于开发和构建，最终用户无需安装；更新签名只校验下载的归档，没有 Windows Authenticode 证书签名，两者用途不同。

普通分支和 PR 构建只生成开发版，不读取发布密钥。正式发布通过 `.github/workflows/desktop.yml` 进行。签名构建会执行 `scripts/build_desktop.mjs`，自动构建前端、嵌入页面并生成兼容启动程序。发布时不要跳过这一步。`scripts/verify_desktop.mjs` 校验签名、篡改拒绝、归档内容、便携程序及其嵌入页面和文件校验表。

内嵌前端用的是 `assets/` 和 `index-` 两个串，**不能用 `FineSub`**：那个词来自 `desktop/main.go` 的 `const appName` 和窗口标题，没有嵌入任何页面时也照样存在，拿它做判别等于一条永远绿的检查。`assets/` 是 Vite 的输出目录名，`index-` 是 Vite 内容哈希入口名（如 `assets/index-B8OPzfxW.js`），两者都只在真正嵌入前端时出现。改动检查串以后要做反向验证：让它去查一个不存在的串，确认脚本确实变红。

## GitHub Releases 更新

更新源由 `desktop/mygo.json` 的 `updates` 决定：仓库 `Yuuu0109/finesub-knowledge-hub`、`tagPrefix` 为 `desktop-v`。客户端经 GitHub API 找到**最新一个前缀为 `desktop-v` 的非预发布 Release**，再读该标签下的 `update-windows-amd64.json`，清单指向同标签下的 tar.gz。启动时后台检查一次，仅在有新版、更新中或需要重启时显示标题栏更新入口。可从“本机配置 → 检查更新”查看当前版本并手动检查，无需先连接团队服务器。用 `go build` 直接编出的开发构建没有写入更新地址和公钥，界面会说明应用内更新只在发布版可用，而不是谎称检查过了。

**检查更新失败时的实际表现**：后台检查失败时标题栏不显示更新入口。手动检查失败时，更新弹窗会显示错误（`role="alert"` 的红色错误行）。只有收到「无新版」的响应才会显示“已是最新版本”。弹窗内还有“重新检查”按钮，缺省无自动重试。错误文本已由 Go 侧本地化并按成因分流：**「更新源暂时拒绝访问」（GitHub 每小时 60 次限额，建议约一小时后重试）**、**「更新源还没有发布新版本」**、**「无法连接更新源」（含代理/企业网络无法访问 `api.github.com` 的情形）**，三者给出的下一步动作不同。无法归类的错误显示为「检查更新失败」并保留 Go 侧原文，便于排查。安装阶段的失败另有措辞，并明确「未安装任何内容，当前版本未改变」。检查成功但清单结构不完整（缺 `version`/`url`/`signature`）同样报错，不当作无更新。

**已知风险：错误分流依赖 MyGo 的错误文本。** MyGo 0.7.1 的 `ErrNotPublished` 位于 internal 包，应用侧无法用 `errors.Is` 判断，因此按错误文本匹配。MyGo 升级若改动措辞，分流可能失效——届时应表现为「检查更新失败」并附原文，而不是误报成其他原因。

**已知限制：依赖 GitHub 与它的速率限制。** 未认证的 GitHub API 每小时 60 次（按 IP 计），每次检查消耗 1 次 API 请求（列 Release）加 1 次 `github.com` 的清单下载。为降低撞限概率，**启动时的自动检查会复用最近 24 小时内的结果**（存于用户数据目录的 `update-check.json`）；用户点“重新检查”或“下载并安装”时一律实时请求，且安装前会再核对一次来源，因此缓存的旧结论不会导致装错版本。`api.github.com` 在部分网络不可达，表现为「无法连接更新源」。当前**没有配置备用更新源**：`mygo` 支持把 `updates.url` 指向自己托管的固定清单地址（不改代码，只改 `mygo.json` 后重新构建），但那需要自行托管清单与归档，本项目尚未采用。

0.4.0 起的更新步骤：

1. 点击“下载并安装”，过程显示进度。`mygo` 的 Install 一步完成下载、Ed25519 验签和就地替换；Windows 上不延迟到退出，所以**关闭窗口不会撤销安装**，下次启动就是新版本。文案因此写“下载并安装”，不给一个取消后什么都不会取消的按钮。
2. 签名、大小或归档格式不符时 Install 直接报错，已安装文件保持不动；错误必须显示给用户，不能当作更新成功。
3. 安装成功后界面提示“更新已通过签名校验并安装”，点“立即重启”由 `mygo.App.Relaunch` 从原路径启动新版。重启前检查审核操作是否完成并保存草稿，未通过则不允许重启。
4. 安装目录需可写（`mygo` 会先在该目录试建临时项，不可写即视为更新不可用）。Windows 上可能留下 `.old-<pid>` 残留文件，属已知行为，可手动删除。
5. 应用内不提供“另存新版”：`mygo` 从自己的暂存目录直接换入，没有可另存的归档。需要保留旧版请到 Release 页手动下载。

客户端只认编入自身的 Ed25519 公钥：签名不符、公钥不符的更新一律拒绝，因此不要重新生成密钥对。

仓库及 Release 公开，客户端没有 GitHub 令牌。更新仅下载新版桌面程序，不迁移云端数据库，云服务器无需增加更新接口。

0.3.0 增加的 FineSub 0.6.0 / schema 6 知识规则需要配套更新审核 API 和 worker，再由管理员在知识库设置中选择。EXE 更新不会自动改变该设置或迁移 FineSub 知识库。旧节点回写使用独立兼容工具和对应版本引擎补丁，见 [兼容操作说明](scripts/COMPATIBILITY.md)。

## 0.5.0 改名与升级兼容

- GitHub 仓库为 [Yuuu0109/finesub-knowledge-hub](https://github.com/Yuuu0109/finesub-knowledge-hub)。旧版内置 `Yuuu0109/finesub-review-desktop`。保留 GitHub 的改名跳转，**不要在原地址创建新仓库**。同时保留 `desktop-v` 标签前缀、原公钥、`finesub-review` 归档前缀和 `com.finesub.review` 应用标识。
- MyGo 逐文件替换并从原路径重启。签名完整包包含新版主程序 `FineSub Knowledge Hub.exe` 和三个同目录启动程序，覆盖 `FineSub Review.exe`、`FineSub.Review.exe` 和 `FineSub.Knowledge.Hub.exe`。带点的名称来自 GitHub 附件下载。保留这些文件，原快捷方式仍有效。自行重命名的便携程序请先恢复标准文件名并放入单独可写的文件夹。
- 新下载只需一个便携程序。启动时若发现旧版 `FineSub Review` 目录，客户端会将它在原位置改名为 `FineSub Knowledge Hub`。没有旧目录时直接使用新目录。迁移成功后不保留旧目录。
  - `%APPDATA%\FineSub Knowledge Hub` 保存本机配置、加密登录记录和知识库副本。升级时同步修正已保存知识库的路径，不移动 Nonoka X 的工作库。会话保护参数保持不变。
  - `%LOCALAPPDATA%\FineSub Knowledge Hub` 保存 WebView2 数据和审核草稿。审核草稿按服务器、团队、账号和词条隔离。
  - 请先退出旧版。若同一位置同时存在新旧目录，客户端会停止启动并提示核对，不会覆盖或合并两个目录。若有文件被占用，请关闭占用程序后重试。
- 只有使用同一升级协议及公钥的旧版可原位升级。早期 Tauri 版和未内嵌更新源的开发版需手动下载。桌面更新不会替你迁移数据库或修改真实知识库。

## 正式发布与验收

1. 对齐 `desktop/mygo.json`、`desktop/main.go`、`frontend/package.json` 和 `CHANGELOG.md` 中的版本。用 `node scripts/release_config.mjs` 核对。签名密钥沿用仓库中已有的 `MYGO_UPDATER_PRIVATE_KEY`，密钥不匹配时应停止。
2. 先核对旧仓库地址仍可匿名读取 Release 列表、清单和签名归档。若需复验 0.4.1 的旧构建，保留原始校验表及其中列出的安装器和脚本，将下载的便携文件名恢复为 `FineSub Review.exe`，运行 `node scripts/verify_desktop.mjs <旧版目录> --allow-previous-version`。
3. 正式发布时推送对应的 `desktop-v<版本>` 标签，或在 Windows desktop build 手动选择 `publish`。CI 会验证构建及便携包，先上传到草稿，附件齐全才公开。请勿覆盖已发布的版本。
4. 在 Windows 用安装版和从 GitHub 下载的原名便携版分别检查更新、下载安装并重启，核对版本、会话、草稿、当前位置和库列表。旧版保存了不同地址时，检查确认前没有团队请求，取消后仍能本地编辑，确认后重启只连接已确认的服务器。手动检查可绕过 24 小时缓存。新版功能涉及 API 和 worker 的部分还需要配套部署服务端。
5. 验证团队口令缺失或无效时无法注册，注册成功后自动加入团队，初始昵称保留账号名原始大小写。用尚未加入团队的已有账号登录、修改昵称并加入团队。复验团队切换、权限变化、退出管理员登录、重启后重新确认管理权限、退出账号和会话过期。

## 历史验收

0.4.0 已提交（`4ea7b16` 保存完整源码基线，`6286334` 清理过时的桌面端说明），未发布 Release。本机用 Go 1.27.3 与 mygo 0.7.1 跑通 `go build` 与 `mygo build`，**可产出免安装 EXE**：`desktop/build/windows-amd64/FineSub Review.exe`，12,482,560 字节（约 11.9 MiB），同目录还有安装器、tar.gz、签名清单和 `install.ps1`。真实更新链路（旧版→新版的应用内升级）仍需用两个 `desktop-v*` 版本在实机验收；浏览器侧的更新验收用模拟 IPC，不能代替原生结果。当前记录见 [VALIDATION.md](VALIDATION.md)。

2026-10-12 免安装版 0.2.1：[构建 38156586017](https://github.com/Yuuu0109/finesub-review/actions/runs/38156586017) 原生测试、构建及独立 EXE 签名全部通过。[Release](https://github.com/Yuuu0109/finesub-review/releases/tag/v0.2.1) 已发布，`-portable.exe` 为 18,842,112 字节，SHA-256 为 `23a61b79216836ec9edf18b03dac210c7469dcb92b434d4862325a17b37f16d1`。本机直接启动交付 EXE，真实 IPC 返回 0.2.1；签名验证、篡改拒绝、匿名下载一致性检查通过。更新下载、错误重试与保存提示通过模拟 IPC 验证，原生测试确认不覆盖已有文件。本机原生 GitHub 检查遇到连接失败（公开清单与 EXE 手动下载正常）；尚未完成真实跨版本下载验收。

- 网页构建与原有登录流程正常。
- 桌面连接失败可重试，拒绝公网 HTTP 与非团队服务器。
- 上传多文件/ZIP、预检、后台任务、审核与发布正常。
- 原始上传文件、知识库 ZIP、审核归档可保存；取消保存不报错。
- 重启客户端后会话行为符合服务端有效期，切换服务器不混用页面数据。
- 无开发环境的 Windows 机器完成免安装启动、可写目录就地更新、草稿恢复；安装目录不可写时明确提示更新不可用。

前端测试和构建成功不等于原生安装包或云服务器验收成功。

2026-10-10 本地验证：前端类型检查/生产构建通过；桌面地址、API 路径、文件名与传输适配测试 4 项通过；后端访问权限和网页资源测试 10 项通过；Edge 无头浏览器完成连接、拒绝公网 HTTP、登录页、更换服务器、地址记忆和网页回退检查（模拟 IPC/API）。原生构建实际尝试因缺少 Cargo 失败，环境检查也缺少 MSVC；尚未生成安装包或完成真实云服务验收。

2026-10-11 0.2.0 验证：GitHub Actions [38125821222](https://github.com/Yuuu0109/finesub-review/actions/runs/38125821222) 原生测试、Windows 构建和签名成功，构建提交为 `5fa1a7091da3c26e65da55e14f3f7f3f031e5ec9`。[正式 Release](https://github.com/Yuuu0109/finesub-review/releases/tag/v0.2.0) 已发布。安装包 4,288,892 字节；SHA-256 为 `070a2773706d0465ad4b6d5c162a6dc219470194c4444668851910621a056379`。

本机验证了同次构建的原生程序启动、真实 Tauri 版本 IPC、访问公开 GitHub 更新源并显示“已是最新版本”。安装包签名和 SHA-256 校验通过，修改一个字节后签名验证失败；匿名下载的清单与安装包和本机产物一致。前端测试 4 项、后端回归 10 项通过，更新提示、确认下载、进度、错误重试及后台检查中打开窗口通过浏览器模拟 IPC 验证。尚未执行真实跨版本覆盖安装、卸载或云端业务验收。

实现依据：[MyGo 0.7.1](https://github.com/egoist/mygo)（`mygo build`、updater、fetch 插件与 `mygo://` 自定义协议）、[Ed25519](https://pkg.go.dev/crypto/ed25519)。
