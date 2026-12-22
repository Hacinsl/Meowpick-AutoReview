# Meowpick-AutoReview

花狮选课猫提案自动审核工具。

## 策略

本工具基于如下策略完成自动审核。

**校验依据**：以教务系统教学班数据为准。按课程代码搜索最近 2 个学期的教学班，最近 2 个学期内没有严格匹配时扩大到最近 4 个学期；先按课程代码 + 开课院系筛选，再筛出排课地点包含提案校区之一的教学班。课程代码末尾的班级编号（如 `STAT2503.03`）会先被机械去掉。提案中的开课院系填错导致接口报错时，退化为不限院系搜索，交给修正分支处理。

**教师姓名清洗**：部分提案会把职称后缀写进教师姓名（如「袁龙图讲师」）。由于职称种类繁多且由用户自定义，审核前由大模型单轮对话剥离姓名中的职称后缀（不带工具、只请求一次），模型改写姓名等不规范回答会视为调用失败，该提案保持待审核。

**严格通过条件**：存在一个教学班，其课程名称、课程类型、任课教师姓名集合均与提案完全一致。

**新增教师补全**：教师姓名匹配后，提案中缺少教师 ID 的教师由联网调研 Agent（搜索 + 抓网页，最多 8 轮）在华东师大官网范围内确认职称并回填；无法确认或到达轮次上限仍没有可信职称时直接留空，不强制给出结论，不阻塞通过。

**自动修正**：严格匹配失败时按以下顺序尝试修正提案课程信息，命中任一条即视为通过，并在命中时将课程类型同步为教务系统值：

1. 代码、开课院系、校区、教师匹配且课程名称相似度（编辑距离）> 80%：修正课程名称。
2. 名称、开课院系、校区、教师匹配但课程代码错误：按名称重搜并修正课程代码。
3. 代码、名称、开课院系、校区、教师匹配但课程类型不符：修正课程类型。
4. 代码、名称、校区、教师匹配但开课院系错误：忽略开课院系重搜并修正开课院系。

**拒绝**：以上均未命中时拒绝，拒绝原因指出具体不一致的字段与教务系统中的对应值（未找到课程、校区不符、名称/教师/类型不一致等），便于提案人核对后重新提交。

### 单条提案审核流程

```mermaid
flowchart TD
    A["审核单条提案"] --> C["规范化课程代码<br/>去掉末尾班级编号"]
    C --> D["搜索教学班<br/>最近 2 学期，严格匹配无结果扩至 4 学期<br/>开课院系报错时改为不限院系重试"]
    D --> E["筛选候选：课程代码、开课院系、<br/>排课校区均匹配的教学班"]
    E --> F{"严格匹配：课程名称、课程类型、<br/>任课教师姓名集合全部一致?"}
    F -->|"是"| G["新增教师联网查职称并回填"]
    G --> H["通过：调用审批接口<br/>提交修正后的课程信息"]
    F -->|"否"| I["尝试自动修正"]
    I --> C1{"1. 代码、院系、校区、教师匹配<br/>且课程名称相似度超过 80%"}
    C1 -->|"命中"| G
    C1 -->|"未命中"| C2{"2. 名称、院系、校区、教师匹配<br/>但课程代码错误"}
    C2 -->|"命中"| G
    C2 -->|"未命中"| C3{"3. 代码、名称、院系、校区、教师匹配<br/>但课程类型不符"}
    C3 -->|"命中"| G
    C3 -->|"未命中"| C4{"4. 代码、名称、校区、教师匹配<br/>但开课院系错误"}
    C4 -->|"命中"| G
    C4 -->|"未命中"| R["拒绝：调用拒绝接口<br/>写入具体不一致原因"]
    D -.->|"教务 / 职称查询 / 审批接口出错"| ERR["记录错误，该提案不通过也不拒绝<br/>保持待审核，留待下次运行"]
```

## 环境要求

- Go 1.26.4 或更高版本（见 `go.mod`）
- 可访问 ssoServer、教务系统、DeepSeek API 与 MeowPick 后端 API

## 构建与运行

```powershell
go build -o Meowpick-AutoReview.exe .
.\Meowpick-AutoReview.exe
```

程序读取当前工作目录下的 `config.json`，日志同时输出到标准输出与同目录的 `log.log`。

## 配置 `config.json`

首次运行且当前目录没有 `config.json`（或文件为空）时，程序会生成一份全空的配置模板并报错退出；填好各字段后再次运行即可。

| 字段 | 必填 | 说明 |
| --- | --- | --- |
| `uuid` | 是 | 在 ssoServer 注册得到的 UUID，用于换取教务系统查询会话 |
| `ssoServerAPIBase` | 是 | ssoServer 地址，如 `https://ecnusso.hacinsl.top` |
| `dsAPIBase` | 是 | DeepSeek OpenAI 兼容接口基地址，如 `https://api.deepseek.com`；程序据此推导 `/v1/chat/completions`、`/v1/tools/search`、`/v1/tools/fetch`（基地址已以 `/v1` 结尾时直接复用） |
| `dsAPIKey` | 是 | DeepSeek API Key，用于新增教师职称调研 Agent 的模型调用、联网搜索与网页抓取 |
| `meowAPIBase` | 是 | MeowPick 后端 API 基地址，如 `https://api.xhpolaris.com/meowpick-new` |
| `meowAPIKey` | 是 | MeowPick 管理员 API Key，程序用它调用 `POST /api/auth/token` 换取管理员 JWT，用于拉取、通过、拒绝提案 |

`config.json` 包含全部凭据，请勿提交到版本库或公开分享。

### 注册 UUID（ssoServer）

`uuid` 是 [ssoServer](https://github.com/Hacinsl/ssoServer) 颁发的身份凭据，由 ssoServer 使用对应账号的统一认证会话向教务系统换票。注册步骤：

1. 向 ssoServer 的 `POST /register` 提交 ECNU 统一认证学工号与密码（`type=account`），或提交已有硬件密钥 Passkey（`type=passkey`）。
2. 响应 `msg.uuid` 即注册得到的 UUID，填入 `config.json` 的 `uuid` 字段；响应中的 `msg.passkey` 可妥善保存，后续可免密码直接登录。

PowerShell 示例（账号密码方式）：

```powershell
$body = @{
    type    = 'account'
    account = @{ username = '1021xxxx'; password = '你的统一认证密码' }
} | ConvertTo-Json -Depth 5

$resp = Invoke-RestMethod -Method Post -Uri 'https://ecnusso.hacinsl.top/register' -ContentType 'application/json' -Body $body
$resp.msg.uuid    # 填入 config.json 的 uuid
$resp.msg.passkey # ssoAPI 注册生成的硬件密钥，请妥善保存
```

curl 示例：

```powershell
curl.exe -X POST "https://ecnusso.hacinsl.top/register" -H "Content-Type: application/json" -d '{"type":"account","account":{"username":"1021xxxx","password":"你的统一认证密码"}}'
```

说明：

- 同一学工号重复注册会更新对应的 Passkey，并在响应中返回该账号的 UUID。
- 已有 Passkey 时可用 `{"type":"passkey","passkey":{...}}` 注册，`passkey` 对象字段与响应中的 `msg.passkey` 同构，详见 ssoServer 仓库文档。
- ssoServer 自身不启用 TLS，公网部署应通过 Nginx 等前置 HTTPS；上面的示例地址 `https://ecnusso.hacinsl.top` 已是 HTTPS 部署。
- UUID 等同于该账号查询教务系统的能力凭据，泄露后他人可代你换取会话，请勿外传；如需注销，在 ssoServer 配置的 `users` 中删除对应用户记录。

### 其他凭据

- `dsAPIKey`：在 DeepSeek 开放平台创建，需要能调用 Chat Completion 与联网搜索、网页抓取接口。
- `meowAPIKey`：由 MeowPick 后端分配的管理员 API Key。程序先以 `POST /api/auth/token`（请求体 `{"apiKey": "..."}`）换取短效 JWT，再携带 `Authorization: Bearer <JWT>` 调用管理接口。

## 运行说明

- 启动流程：读取配置 → 换取管理员 JWT → 分页拉取全部待审核提案 → 初始化 byyt 教务客户端 → 逐条审核。通过的提案调用通过接口并提交自动修正后的 `finalCourse`；未通过的提案附带固定提示语（`[自动审核] 您好，该提案未通过自动审核，原因：…… 请核对信息后再次尝试，感谢您的贡献！`）调用拒绝接口。
- 单条提案审核、通过或拒绝失败不会中断其余提案，该提案保持待审核状态，留待下次运行重试。只要有提案处理失败，进程退出码为 `1`；全部成功退出码为 `0`。
- 审核结论与失败原因都会写入日志；`log.log` 按追加方式记录，时间使用设备本地时区。
- DEBUG 日志默认关闭，可在代码中把 `log.EnableDebug` 指向 `true` 打开。

## 测试

测试位于 `*_test.go`，分为不联网的单元测试和访问真实服务的集成测试。

### 离线单元测试

```powershell
go test -short -v -count=1 ./...
```

- `TestNormalizeCourseCode`：课程代码去班级编号的正则化，不联网。
- `TestCleanTeacherNameSingleTurn` / `TestCleanTeacherNameRejectsRewrittenName`：用 `httptest` 模拟单轮对话，验证职称清洗只发起一次不带工具的请求、能剥离自定义职称后缀，并拒绝改写姓名的回答，不联网。
- `TestGetTeacherTitleMaxRoundsLeavesEmpty`：用 `httptest` 模拟 Chat Completion 与搜索接口，验证职称调研 Agent 到达 8 轮工具调用上限后返回空字符串，不联网。
- `-short` 会跳过所有依赖真实配置与外部服务的集成测试。

### 集成测试

集成测试与主程序共用当前目录下的 `config.json`（通过 `LoadConfig("config.json")` 读取）。`config.json` 不存在或不可读时测试自动跳过；`config.json` 中为空的字段可用环境变量补齐：

| config.json 字段 | 环境变量 | 默认值 |
| --- | --- | --- |
| `dsAPIBase` | `DEEPSEEK_API_BASE` | `https://api.deepseek.com` |
| `dsAPIKey` | `DEEPSEEK_API_KEY` | 无 |
| `uuid` | `BYYT_UUID` | 无 |
| `ssoServerAPIBase` | `BYYT_SSO_BASE` | 无 |
| `meowAPIBase` | `MEOWPICK_API_BASE` | 无 |
| `meowAPIKey` | `MEOWPICK_API_KEY` | 无 |

| 测试 | 依赖配置 | 说明 |
| --- | --- | --- |
| `TestReviewProposalReal` | `dsAPIKey`、`uuid`、`ssoServerAPIBase` | 12 个真实提案用例，覆盖严格通过、四类自动修正、拒绝与新增教师职称回填。会访问教务系统；提案中教师缺少教师 ID 时会调用 DeepSeek 联网调研职称，可能产生费用 |
| `TestGetTeacherTitleReal` | `dsAPIKey` | 验证真实联网 Agent 能查明教师职称（周傲英 → 教授），并验证不存在的教师返回空字符串。会产生费用，结论依赖实时搜索结果 |
| `TestMeowAdminLoginAndListPending` | `meowAPIBase`、`meowAPIKey` | 验证 API Key 换取 JWT 以及用该 JWT 分页拉取待审核提案，只读 |
| `TestMeowReviewPendingProposals` | `meowAPIBase`、`meowAPIKey`（审核阶段另需 `uuid`、`ssoServerAPIBase`） | 拉取当前待审核提案并逐条计算审核意见，只在日志中打印通过或拒绝建议，不调用通过、拒绝接口，不修改数据 |
| `TestReviewHistoryProposals` | `meowAPIBase`、`meowAPIKey`、`uuid`、`ssoServerAPIBase` | 抽样最多 20 条 `approved` / `rejected` 历史提案，用 `reviewProposal` 复算结论并与历史状态对照，只读不写；结论不一致或调用失败会以 `t.Errorf` 报告 |

运行示例：

```powershell
# 全部测试（会真实访问外部服务并可能产生费用）
go test -v -count=1 ./...

# 只运行指定的集成测试
go test -v -count=1 -run '^TestReviewProposalReal$' .
go test -v -count=1 -run '^TestReviewHistoryProposals$' .
go test -v -count=1 -run '^TestMeowAdminLoginAndListPending$' .
```

- 加 `-count=1` 可禁用测试结果缓存，确保真实请求。
- `TestReviewHistoryProposals` 报告不一致时，会打印历史状态、本工具结论、审核原因以及原始课程名称、代码、类别、院系、校区、教师，便于排查审核规则与历史人工结论的分歧。
- 上述集成测试均不会修改提案数据：`TestReviewProposalReal` 与 `TestGetTeacherTitleReal` 只调用审核与职称调研逻辑，其余三项只调用只读接口或在日志中输出审核建议，均不调用通过或拒绝接口。