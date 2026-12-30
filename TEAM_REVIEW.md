# 小团队第一次使用 FineSub Review

一个站点对应一个团队库。浏览器、手机网页和 Windows MyGo 共用 Vue 界面与 FastAPI。先用一名管理员和一名贡献者试跑，所有示例都用自制资料。管理员可以单人核对、批准和发布，普通成员有空答几题即可。

## 先在本机启动

在项目根目录用 PowerShell 运行下面的命令。需要 Python 3.12、Node.js 22.12+ 或 24+、pnpm 11 和 Git。示例创建新的试用目录，已有的服务和引擎配置不会自动迁移。要试用手机网页，请通过可信的 HTTPS 反向代理访问同一站点，并打开 `COOKIE_SECURE=true`。不要把本机开发端口直接暴露到公网。

```powershell
$trial = Join-Path $env:TEMP ("review-demo-" + [guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Path $trial | Out-Null
$env:DATABASE_URL = $null
$env:REVIEW_DATA_DIR = Join-Path $trial "review"
$env:COOKIE_SECURE = "false"
$env:REVIEW_FS09_SRC = $null
git clone --depth 1 --branch v0.10.0 https://github.com/caca2331/finesub.git "$trial/finesub"
if ((git -C "$trial/finesub" rev-parse HEAD) -ne "d76cf0f2f4423e0a9ef2f2b40b2b0bc8a469905c") { throw "请核对 FineSub 源码版本" }
$env:REVIEW_FS10_SRC = (Resolve-Path "$trial/finesub/src").Path
py -3.12 -m venv "$trial/venv"
$py = "$trial/venv/Scripts/python.exe"
& $py -m pip install -r backend/requirements.lock -r backend/requirements-native.txt
pnpm --dir frontend install --frozen-lockfile
pnpm --dir frontend build
Push-Location backend
& $py -m app.cli init-admin
& $py -m app.cli set-passphrase
Pop-Location
& $py run.py --host 127.0.0.1 --port 8765
```

打开 `http://127.0.0.1:8765`。先输入访问口令，再点「管理员登录」使用 `admin` 和刚设的密码。到「管理设置 → 知识库设置 → 导出兼容规则」选择 **FineSub 0.10.0** 并保存。已有配置默认不变。看见「未配置对应原生引擎」时先检查环境变量和依赖，重启 API 与 worker。源码是服务器可执行的受信任代码，只能由管理员安装。勿从投稿、任意 ZIP 或浏览器参数加载引擎。

`run.py` 同时运行 API 和 worker，Ctrl+C 停止。记录 `$trial` 所在位置，试用数据位于临时目录。长期运行需要单独的持久存储和备份。Windows 客户端请先核对并切换审核服务器地址，再输入口令或提交。审核站地址和 FineSub 共享库地址是两个不同设置。浏览器不能读取本机任意目录。

### 现有 Compose 用户

已有 [部署说明](README.md#postgresql--docker-部署) 的基础上，可将 `REVIEW_ENGINE_DIR` 设为经过核对、含 `VERSION` 与 `src` 的独立 FineSub 0.10.0 源码根目录，给 Compose 命令加 `-f compose.yml -f compose.native.yml`。先运行 `docker compose -f compose.yml -f compose.native.yml config --quiet`。此可选配置在本地镜像安装 OpenCC，只读挂载两项源码文件或目录，API 与 worker 共用。一切数据库密码、密钥和真实数据应放在仓库和镜像构建上下文之外。

## 用几分钟走完一次提交到发布

1. 新建 UTF-8 文件 `云岸.md`，填入下面的合成内容。用另一个浏览器会话输入访问口令，在「提交改动」选择「文件与提案」、通用分类和该文件，填写简短出处「自制演示表」，预览并提交。空库默认首次提交，此后核对基准版本。
2. 普通成员用独立浏览器会话进入「快速审核」。按 `1` 正确、`2` 有问题、`3` 不确定。问题标签和修改建议可选。`Z` 撤回上一题，`S` 将题目移到本组末尾。撤回只能用于自己作答且仍待审的修订。提交人看不到自己的题。
3. 管理员打开「待确认」。没有成员票也可以自己确认。问题、疑问、删除、风格、身份术语、未声明版本、冲突和关联修改优先逐项处理。可以退回，或修改后明确确认。批量项先显示摘要，服务端核对最新投票和版本，再交原生引擎校验，任一项失败则整批保留待审。批准和发布是两个动作。
4. 「发布版本」勾选已通过的项目，填写版本名，确认生成。worker 会校验整个目标版本。成员可查看变更清单、引擎、校验值和父版本，下载本团队当前和历史版本的知识库包，或在桌面端点「替换到本机 Nonoka」。只有管理员可以下载含投票、决定和出处的审核归档。
5. 将「晴」改成「雨」，选择上次发布为基准重新预览，应该只有一处变化。提交相同内容、渲染注释或时间戳变化不会新增任务。删除需主动选择删除提案。缺少文件不会被当作删除。历史修订的票不会转到新版本。

```markdown
# 云岸
合成场景。
## 档案
- [本名] 云岸
## 背景
- [天气] 晴
```

日常可直接选已授权的 `rendered` 文件夹，支持该选择器的浏览器只上传 `common`、`streamer`、`style` 下的 Markdown，最多 900 个。也可提交单个 Markdown、版本 ZIP 或单份原生 JSONL。ZIP 上限 2,000 个文件、解压总计 30 MiB、单文件 2 MiB。上传前确认没有数据库、隐藏文件、配置、密钥、全量私有资料或其他非导出内容。预览会发送选中的文件给团队服务器。与旧「导入批次」不同，普通提交只存实际选择的修订和来源。没有版本声明的文件会按团队配置预检并标记详审。

已审核库有两种接法。原站升级保留原有记录。新站空库可由管理员在「提交改动」上传同一新版引擎的完整正式团队 ZIP，在预览中展开「接入历史基准」，输入原发布记录单独保存的 SHA-256 和出处，核对全部内容后确认。原生回读、索引、兼容检查及风格迁移均无问题时产生已确认记录，仍需显式发布。未带可信校验记录的历史材料不能自动认定为已审核。旧有管理员批次、旧兼容包和档案工具见 [旧知识兼容说明](scripts/COMPATIBILITY.md)。

访问口令面向小范围可信协作。普通身份跟随浏览器会话，首次从该身份登录的管理员与其在统计上关联。独立反馈按身份去重，同一人同时表达多种意见时优先展示问题和不确定。清除 Cookie、换设备或重新进入会产生新身份，无法证明是不同自然人。票数只作参考，永远不会自动改变正式库。

## 公开资料与可选的模型提案

在「提交改动 → 公开资料」填入获准使用的公开 HTTPS 网址，或粘贴、选择 UTF-8 文本、HTML 或 MediaWiki 表格。填写署名与许可，确认使用权限，检查提取结果，按人物选择短事实。用下面的自制表格就能试用，无需联网或模型。

```text
{| class="wikitable"
! 角色名 !! 别名 !! 读音 !! 所属
|-
| 海松 || 松松 || うみまつ || 海风社
|}
```

- 默认允许抓取中、日、英文维基百科的准确主机名。管理员可用逗号分隔的 `REVIEW_PUBLIC_HOSTS` 增补站点，`REVIEW_OFFICIAL_HOSTS` 仅列团队已核实的一手资料站点。两者都不接受通配符。抓取固定解析后的公网 IPv4、验证原站 TLS、不带 Cookie、不跟随重定向，不读取压缩响应。总超时 8 秒，上限 512 KiB。打不开的页面请只粘贴有权使用的相关表格，不绕过访问限制。
- 支持角色名、别名、读音、关系、所属、生日、官方译名、配音等字段。每次最多 20 条短证据，每条值不超过 90 个字符。正文外的资料不会作为指令运行。预览凭证绑定提交人，30 分钟后失效，过期记录在下次提取时清理。保存所选证据、行号、网址、日期、实际可见修订号或自报修订号，以及署名许可，不保存网页全文。
- 站点级别只决定候选来源。匹配姓名、证据完整、无冲突且无其他风险的新事实才可能进入管理员批量核对。带引用百科要求每个所选字段都有引用标记。粘贴文本、来源待核实、已存在条目修改、身份和关键术语需详审。已有字段冲突请手工核对后重新提交，官方译名与团队用词分开。更新页面修订号本身不会重复送审同一事实。

自由文本或 PDF 先转换为 UTF-8 文本。在独立的合成试验库按 [FineSub 0.10 知识库说明](https://github.com/caca2331/finesub/blob/v0.10.0/docs/manual/guide/knowledge.md) 创建或选择已有条目。以下命令使用已安装的原生 CLI。

```powershell
$example = Join-Path $trial "material-demo"
finesub knowledge --root "$example" new common "蓝杉" --type 其他 --intro "合成角色"
finesub knowledge --root "$example" ingest --subject "蓝杉" --material "$trial/material.txt"
```

第二条只预演，需先准备 `material.txt`。加 `--execute` 将发送材料和条目上下文给所选模型，可能收费。仅在确认授权与费用后自行使用，密钥留在原生配置中。不要加 `--apply`。只把输出中的按名称定位提案行保存为 JSONL，到「文件与提案」预览。当前支持 `append_lines`、`create_entry`、`set_intro`、`retire_entry`。示例为合成提案，可直接对有「云岸」的基准版本试用。

```json
{"op":"append_lines","category":"common","entry":"云岸","section":"背景","content":"[时间] 清晨","reason":"自制演示表"}
```

审核站在临时库调用原生提案解析与应用，跨条目提案整组提交、逐条确认。含会话内句柄、重命名或合并的提案，请先在原生隔离库核对后提交导出差异。站点没有托管模型、保存模型密钥或代付调用的入口。

## 选择引擎和使用发布包

| 审核配置 | 原生校验输入 | 可用范围 |
| --- | --- | --- |
| `legacy-preserve`、0.5.1、0.6.0 | 原兼容流程及指定补丁 | 成员下载，桌面端可在本机转换后替换。需要专用兼容工具的版本仅提供下载 |
| `finesub-0.9.0` | `REVIEW_FS09_SRC` 指向独立 0.9.0 的 `src` 或 [Nonoka Sub X v0.10.0](https://github.com/Ricori/nonoka-sub-x/tree/v0.10.0/engines/finesub-knowledge) 的 `engines/finesub-knowledge/src` | 原生临时库验证、成员下载、桌面端一键替换 |
| `finesub-0.10.0` | `REVIEW_FS10_SRC` 指向 [独立 v0.10.0](https://github.com/caca2331/finesub/tree/v0.10.0) 的 `src` | 原生临时库验证、成员下载、桌面端一键替换、独立团队库工具 |

0.6、0.9、0.10 同属 schema 6。服务端核对引擎版本文件或 Nonoka 的 `UPSTREAM.json`、关键模块与预设摘要，再用原生编辑器回读实际投影。必须使用可信固定版本，摘要不能替代对完整源码的信任。未知或不匹配的引擎不能发布新版包。新风格标签「语气词」限保留、标准、精简，「字幕长度」限偏短、标准、偏长，「背景媒体台词」限显示、不显示。遇到历史风格迁移提示时须按原生 `migrate-style` 处理并复核。不能用旧的保留值补丁绕过新版校验。

### 独立 FineSub 0.10 团队库

浏览器或桌面下载的 ZIP 只携带审核通过的 Markdown 投影、索引和版本声明。发布页可选择已有 ZIP 在本机比对，无需上传。下载核对 SHA-256，不能据此推断某个运行中的应用已经加载它。原生 ID、个人学习记录、原生服务身份和密钥不在 ZIP 里。团队包应从已认证的审核站取得，校验值取自可信的发布记录。

在已安装上述 Python 依赖的电脑上，以下脚本默认只预演。示例沿用上面的 PowerShell 会话，另开终端时需重新设置路径。

```powershell
$team = Join-Path $trial "team-only"
$package = Read-Host "已下载的团队 ZIP 完整路径"
$digest = Read-Host "审核站显示的 SHA-256"
$common = @("--finesub-src", $env:REVIEW_FS10_SRC, "--team-dir", $team)
$update = @("--package", $package, "--sha256", $digest)
& $py scripts/team_library.py @common @update
```

确认预演成功、关闭字幕任务并核对启动器的实际路径后，才可执行下一组命令。无法确认路径时停在下载或预演。使用空目录，切勿选择个人库、共享快照库或现有用户配置目录。

```powershell
$userData = Read-Host "该 FineSub 启动器实际使用的 user_data 目录"
$tasks = Read-Host "同一启动器实际使用的 tasks 目录"
$guard = @("--user-data", $userData, "--tasks", $tasks)
& $py scripts/team_library.py @common @update @guard --apply
& $py scripts/team_library.py --team-dir $team --status
```

工具取得原生活动屏障、任务锁及相关库写锁后创建新版本目录，原子切换自己的 `team-current.json`，保留旧目录。`--status` 返回 `current` 路径。下次启动独立 FineSub 时需明确选择该路径为知识库，或在原生知识库命令中指定 `--root`。不会自动修改启动器、个人库或运行中的任务。实际启动器若使用不同路径，工具无法替你发现。未合并的本地文件或数据库变动会阻止切换，请保留原目录并先人工合并。各版本保留在磁盘，按团队备份策略管理。

**本机恢复**仅对独立包有效。用 `& $py scripts/team_library.py @common --rollback` 先预演，再附上 `@guard --apply` 恢复上一个目录。它不会改变站点当前版本。

**团队撤销**由管理员在「发布版本 → 回退到此版本」核对旧新值和删除项。新版引擎会为差异创建新的补偿修订、记录决定、完整校验并发布一个新版本。旧包不变，有新提交冲突时需要先处理。失败时数据库事务撤回这些修订，上一正式版本继续可用。站点不会把旧快照当作最新原生修订对外服务。

### 原生签名快照与隐私

[上游分享说明](https://github.com/caca2331/finesub/blob/v0.10.0/docs/manual/guide/share-server.md) 和 [Worker 实现](https://github.com/caca2331/finesub/blob/v0.10.0/deploy/share-worker/src/index.js) 的 `GET /snapshot` 允许匿名下载。签名能验证来源与完整性，不能让内容保密。**不要把私有团队资料发往公开端点。** 私有分发先用带访问控制的审核站，原生共享的成员鉴权必须单独验证。

只在独立、允许公开的合成试验环境使用签名同步。另选空的 `--team-dir`，在上述 Python 环境安装 `cryptography==51.0.1`。仅接受管理员独立交付的可信公钥与明确确认的 `--remote <HTTPS 服务地址> --trusted-key <公钥>`，或本地 `--snapshot <快照文件> --trusted-key <公钥>`，替换独立包的 `@update`。回环测试地址只允许 `http://127.0.0.1`。先预演，再按相同任务锁要求确认应用。

没有默认远端，不调用未配置的原生 pull。工具只读获取原生身份、快照与条件更新，调用原生验签、冲突检测和反回退逻辑。密钥或共享库身份变化、签名无效、修订倒退、存在冲突时拒绝切换。签名库不能用本机 `--rollback` 降级。若原生共享也需撤销，应由原生维护者批准新修正并生成更高的 `server_rev`。审核站没有自动 push、relay、签名或分发到原生服务的功能，也不会从公开快照重建服务端身份。不要上传私钥、维护者令牌或真实快照做演示。

## 试用、升级与恢复

- 首次试用只开放给少数可信成员。用一个小项目、两次发布和一次撤销验证流程，再接入有权使用的历史包。先看误报、重复题和退回原因，避免设置人数门槛。无待审项时不需要管理员操作。
- 升级前停止 API 与 worker，备份审核站数据库、运行配置和已有发布包，先在隔离副本演练恢复。SQLite 停写后完整备份数据库和相关日志文件，PostgreSQL 使用一致的逻辑备份。启动时沿用既有增量迁移，增加 `quick_votes`、`material_previews`、`revisions.origin` 和 `users.review_as_id`，无历史条目全量重审、原生库迁移或自动引擎切换。升级失败时停写，用旧版应用和升级前备份整套恢复。先另存升级后的新增记录，避免丢失。
- 审核站口令、脚本任务目录以及原生团队目录均需单独管理。成员能查看整个站点的知识库，不能靠前端筛选隔离不同项目。要接入多个保密团队，应先解决独立认证与隔离。
- 后续优先验证私有原生分享的成员鉴权和安全投递，再评估 Nonoka 的官方任务互斥与库选择入口。现有 [插件 API](https://github.com/Ricori/nonoka-sub-x/blob/v0.10.0/desktop/docs/PLUGINS.md) 无法承担该功能。模型提案继续复用原生工具，暂不引入第二套提取服务。详见 [验证记录](VALIDATION.md)。
