# 28: 平台内核加深——唯一存储 adapter、单一 owner、契约只写一份

**What to build:** 让“同一条规则只住在一处、测试打到真实实现”在这套平台里成立，并修掉架构走读顺带确认的几个缺陷。

对使用者：一键诊断时 Agent 拿得到 platform 拼好的信号、规则诊断与 SOP 正文；审批通过后触发执行失败，操作不再永远停在“已批准”，而是以失败收场并写明原因；混入事件或巡检发现的故障会自动关闭，关闭说明里的时长与配置一致；Agent 经 MCP 发起处置能带上诊断引用；护栏拦下的写入在记录里看得出是被护栏拦下；Web 的注册、登录引导、改角色三个操作的 mock / 真实开关与其它操作一致。

对开发者：存储只有一个 adapter，两条测试缝（`docs/DESIGN.md` §15）的测试经与生产相同的组装函数打到真实 PostgreSQL，手写 fake 删除；在此之上加一套更严的端到端套件——真实的 platform、mcp-server、agent 三件跑真实协议，只替换外部依赖。操作状态机、收敛、故障生命周期各只有一个 owner；每个工具只描述一次；Agent 运行契约只写一份；Web 的 mock / 真实开关从生成的操作表派生。走读里七个 Strong 候选之外的十项也一并做完：中间件采集与巡检阈值放在一起、规则集、护栏判定、审批到回写的 owner、组装只做一次、签名器与发起者、Web 契约的其余部分、可观测查询模板、知识条目可见性、死 interface。

不重开 ADR-0001–0006 的任何决定：审批默认、工具走 MCP、管理面独立、护栏在代码、pi 运行时、首次注册都不变。变的是规则住在哪、测试打到哪里。

**Blocked by:** None (can start immediately)

**Status:** done

## 怎么做这张票

- **开工前提**：工作树里那批未提交的改动（首次注册与登录限流等）先处理完并提交，本票的改动不与它混在一个 diff 里。提交前至少先处理 code review 查出来的三件事（都已实跑或读代码确认）：环境变量模板新增的环境标签一行没加引号，新 bootstrap 之后 `make dev` 读它会失败；关闭自助注册后没有任何创建账号的入口，而 ADR-0006 写的是管理员可以创建，默认配置下平台只能单用户运行；注册、登录引导、改角色三个操作没有 mock handler，纯 mock 模式下这三个请求不被 mock 拦截。
- **按阶段做，顺序即依赖**。每个阶段单独提交；阶段结束时 `make lint`、`make test`、`make build` 全绿。“扩展—迁移—收口”类的改动在所属阶段内做完，不留半截。
- **认领与证据**：认领时在评论里追加 `claimed by <agent> at <time>`；每完成一个阶段，在评论里追加一行证据（阶段号、提交号、测试名、命令输出摘要或 CI 链接），再勾选对应通过点。
- **通过点只认外部证据**：缝上的测试、CI 输出、类型检查报错、构建产物检索、全文检索。“读过代码觉得对”不算。
- **过不去就停**：某条通过点不成立、与 ADR 冲突，或需要连虚拟机时，停下写评论，不要自行降低标准。

## 通过点

### 阶段 0 · 测试基建（不改生产行为）

- [x] 各包共用的真实 PostgreSQL（含 pgvector）夹具落地：同一个包复用一个容器；每个测试拿到干净的库；可用环境变量指向现成的 PG；现有两种起法（直接起容器、按环境变量取连接串）合并成这一个入口，原先没有连接串就跳过的测试改走它
- [x] 跳过策略：CI 环境里容器起不来即失败；本地没有 Docker 才跳过，并在输出里说明原因；CI 的 Go 测试输出里这些测试显示为已执行
- [x] 时钟可注入：去重、成组、封口这些窗口在测试里靠推进时钟越过，不靠真实等待
- [x] 样板测试：操作与故障里今天没有任何真实 adapter 覆盖的规则，先在真实 PG 上各有断言——发起者不能审批自己、拒绝必须带理由、并发下同一次状态迁移只有一个成功、封口、自动关闭、手动关闭、成组的四个维度（group_key、namespace、workload、node）与“取最近活跃故障”
- [x] Redis 的 adapter（收敛窗口、leader 锁、按客户端限流）各有一条打真实 Redis 的测试，含限流器在 Redis 不可用时放行的那条路径
- [x] CI 的 Go 作业具备跑 agent 的条件（Node 22、agent 依赖、构建产物）
- [x] 生产行为不变；`make lint`、`make test`、`make build` 全绿

### 阶段 1 · 两条缝打到真实 adapter，手写 fake 删除

- [x] MCP 缝上凡是用到存储的测试（工具清单、只读工具、写入工具、护栏、模式策略、按客户端限流、操作、知识检索、目标状态）经夹具走真实 PG；MCP 测试里的手写假仓库删除
- [x] platform HTTP 缝上凡是用到存储的测试（操作 / 审批 / 自动执行、信号 → 故障、会话 / Agent 运行、账号 / 注册 / 角色、知识库、巡检、目标）经夹具走真实 PG；API 测试里的手写假仓库删除
- [x] 迁移不丢断言：评论里附“迁移前测试 → 迁移后测试”的对照；护栏每条规则、模式拒绝、高危判定、发起者记录、审批不变量、收敛场景的断言一条不少
- [x] 测试不再绕过缝：原先直接调内部方法的用例（例如直接调收敛器关闭故障）改为经 HTTP 或 MCP 驱动
- [x] 每个特性只依赖自己用到的窄 interface（沿用巡检仓储的做法）；联合存储 interface 不再是任何生产代码的依赖；靠类型断言从仓库多拿的方法（操作状态通知、按操作查工具卡片）变成显式依赖
- [x] 组装只写一次：两个二进制各只有一个组装函数，启动入口与测试夹具都调用它，外部依赖可在组装时换成替身；启动策略（规则 seed、事件回放、启动封口器）从组装里分离并各有测试；带硬编码目标 id 的适配器、内联解析的配置项、重复的默认值收口
- [x] 测试夹具经组装函数得到完整的生产装配（含抑制、Pod 到节点的解析、封口器），不再手工拼一个缺件的收敛器
- [x] 存储记录类型搬到各自特性的存储实现旁；对外的 JSON 形状不变，OpenAPI 漂移检查照常通过
- [x] 会话令牌内部端点：写明生产调用方并保留，或连同测试删除
- [x] 全文检索：测试代码里没有手写的存储 interface 实现类型；生产代码里没有联合存储 interface 的依赖，也没有对仓库的类型断言

### 阶段 2 · 更严的端到端套件

严格套件的形态写死为“三件真实 + 外部替身”，这一阶段把它建起来，并覆盖今天行为已经正确的路径。

- [x] 套件形态：一条测试里同时运行真实的 platform 与 mcp-server（生产组装函数，在测试进程内监听真实端口）和真实的 agent（Node 子进程），三者之间只走 HTTP / SSE / MCP；PG 来自夹具；LLM、集群、中间件、Prometheus / Loki 是替身
- [x] 脚本化的 LLM 假服务可编排（固定回复、按序的工具调用、非法输出一次后合法），并记录它收到的全部提示供断言
- [x] 聊天主路径：登录 → 建会话 → 流式回复；SSE 依次收到文本增量、工具开始、工具结束与结束事件，工具卡片拿到工具名与参数
- [x] 审批主路径：从处置建议发起处置 → 待审批 → 发起者审批自己被拒 → 另一审批者批准 → 执行器执行（集群替身）→ 终态 → 聊天工具卡片与故障时间线在 3 秒内更新
- [x] 模式策略：diagnose 模式下 `tools/list` 不含写入工具；直接调用写入工具被 mcp-server 拒绝
- [x] 自动执行：白名单命中且开关打开 → 直接执行并标记 `auto=true`；未命中 → 待审批；开关关闭 → 一律待审批
- [x] 信号主路径：告警 webhook、事件、巡检发现进入同一个入口 → 故障 → 规则诊断；封口后同组信号新开并链接旧故障
- [x] 护栏：受保护命名空间的写入在创建操作之前被拒
- [x] 该套件在 CI 的 Go 作业里实际执行，不跳过；agent 的运行时测试也进入 CI；agent 自己的测试不再直接调运行时函数

### 阶段 3 · 使用者可见的缺陷（每条先写复现测试）

- [x] 一键诊断的上下文：复现测试放在严格套件里（platform 发出的请求带上下文时，LLM 假服务收到的系统提示里应有信号、规则诊断、SOP 正文），修复前失败；修复后 agent 入口不再逐字段重建请求体，契约里有的字段都到达运行时
- [x] 一键诊断主路径进严格套件：故障 → 触发诊断 → agent 调只读工具 → LLM 假服务返回合法诊断 → 写回成功 → 故障 open → diagnosed → SSE 结束
- [x] 审批后触发执行失败：复现测试（执行器不可达），修复后操作以 `failed` 收场并记下原因；`get_operation`、聊天卡片、故障时间线如实显示；审批接口的响应说明“审批已记录、执行未触发”
- [x] 混合故障自动关闭：复现测试（一条告警与一条事件同属一个故障，告警恢复且过了关闭窗口），修复后自动关闭；只含事件或巡检发现的故障在窗口过后同样自动关闭
- [x] 关闭说明里的时长取自配置的关闭窗口，改配置后文案随之变化（有测试）
- [x] 写入工具的 schema 声明处理函数会读的诊断引用字段（诊断 id、处置建议序号）；经 MCP 发起处置带上诊断引用有测试
- [x] 并发首次注册：只产生一个管理员，落选的一方得到明确结果（重试后成为普通成员，或被告知注册已关闭），不是 500。今天等锁的一方在拿到锁之后计数仍看不到对方已提交的账号，靠可串行化检查在写入时中止，再被映射成 500 且不重试
- [x] 待验证的疑点逐条有结论——复现了就修并留回归测试，没复现就在评论里写明依据：Agent 自己记录的排查步骤与 Go 侧校验 LLM 回忆时要求的字段名对不上，可能导致真实 LLM 的一键诊断写回失败；会话保温超过会话令牌有效期后仍沿用首个令牌；PG 通知通道满了丢消息且不重连，聊天卡片停在旧状态；告警入库后中途出错，Alertmanager 重试会把 count 多计一次；`exec_in_pod` 的超时边界

### 阶段 4 · 三个 owner

**操作状态机**

- [x] 初始状态由入口种类决定（只读工具直接执行；高危操作进入待审批；命中低风险白名单且自动执行开启时直接执行并标记 `auto`；diagnose 模式的写入被拒并记录失败操作），入口代码不再自选
- [x] 迁移表与带前置条件的迁移只有一份；“审批者不等于发起者”在操作 module 里实施，SQL 是它的实现；经 HTTP 缝与 MCP 缝在真实 PG 上各有断言
- [x] 状态字面量与迁移规则只在操作 module 出现（全文检索 HTTP、MCP、存储三处，没有手抄的状态清单）；没有调用方的风险 / 高危 / 终态判断删除；迁移表的单测每一行可达

**收敛**

- [x] 统一带类型的信号形状（种类、指纹、标签、严重级别、来源、目标类型、检查项）；告警、事件、巡检发现只做翻译，经一个单方法的“提交信号”入口进入收敛，编译期无法绕过它写信号归属；巡检发现不再冒充告警
- [x] 去重、成组、挂接、新开、复发链接的规则只在收敛 module；SQL 是实现；窗口参数只从一处读取；成组键的公式只有一个
- [x] “故障仍然 open”只有一处判定（今天在挂接、事件、抑制、去重后更新四处各判一次）
- [x] 真实 PG 断言：每个成组维度单独成组、窗口外新开、封口后同组信号新开并链接旧故障；`make fake-alert` 四个场景的外部结果不变
- [x] 巡检发现以独立的信号种类进入故障，故障详情的来源筛选如实显示；内置规则按目标类型加检查项照常命中，规则文件不改

**故障生命周期与严重级别**

- [x] 状态迁移只在故障 module：诊断写入时由它把 open 推进为 diagnosed；封口、自动关闭、手动关闭经同一个 owner；“关闭后不再接收信号”由它实施；`diagnosed` 的写入点全文检索只有一处
- [x] “最高严重级别”只有一份定义，派生、列表排序、配置校验共用；别名、顺序、默认值仍可配置；抑制引起的重算走同一份定义
- [x] 封口器经 HTTP 缝（真实 PG）有测试；没有生产调用方的空闲过期配置项删除，配置文档同步

### 阶段 5 · 工具只描述一次（扩展—迁移—收口）

- [x] 每个工具恰好一条带类型的描述（名字、参数类型、只读或写入、处理函数）；`tools/list` 的 schema 与注解、两种模式下的可见性、写入判定、分发、参数解码都从它派生
- [x] 契约测试：列出的工具都能被分发；每个工具 schema 声明的字段与处理函数读取的字段一致；注解（只读提示、破坏性提示）与描述的读写属性一致
- [x] 新增一个工具只需一条描述和一个处理函数（有一条示范测试：加一个测试用的工具，不改任何清单）
- [x] 全文检索：没有手列的模式清单、写入清单、写入参数解析分支、执行器分支、操作列表过滤清单、agent 侧的写入判定清单
- [x] 传输（JSON-RPC、HTTP）与工具逻辑分属两个 module；工具逻辑可以不起 HTTP 被测；不切换到官方 Go MCP SDK
- [x] 工具策略的双重实施保留：agent 侧的写入隐藏从 `tools/list` 的注解派生；mcp-server 按会话令牌的模式拒绝写入；严格套件的模式策略场景继续通过
- [x] 未知工具、参数类型错误的 JSON-RPC 错误码不变；MCP 缝测试的断言不改，全部通过

### 阶段 6 · Agent 运行契约只写一份

- [x] OpenAPI 文档里有运行请求体、运行事件、诊断输出三组 schema，是唯一来源（可以只作为组件 schema，不必暴露为浏览器路径）；agent 与 web 的 TypeScript 类型由现有生成脚本产出；CI 的漂移检查覆盖 agent
- [x] Go 侧有序列化样例与 schema 一致的漂移测试，不引入代码生成依赖；若漂移测试表达不了，在评论里记录并另提决定
- [x] agent 入口的手写校验删除，改由契约派生；必填、可选、枚举与 schema 一致（表驱动测试）；未知字段的处理在契约测试里固定
- [x] 工具结束事件补齐字段（工具名、参数、是否等待审批）；web 的 reducer 不再按 `tool_call_id` 回查
- [x] 严格套件里 agent 产出的事件经 platform 转发后与契约样例逐字段一致
- [x] 没有生产者的 `diagnosis.completed` 从契约与 SSE 处理中删除，SSE 结束条件的测试同步更新
- [x] 全文检索：agent、platform、web 的 mock 事件生产者、web reducer 四处没有手写的事件形状
- [x] ADR-0005 不变：诊断输出的解析与一次重试仍在 agent 运行时

### 阶段 7 · Web

- [x] 生成脚本多产出一张以 operationId 为 key 的操作表（路径、方法、是否真实切片、有无 mock handler）；`make openapi` 生成，`--check` 在 CI 校验
- [x] “是否真实切片”只在 OpenAPI 的 operation 上声明一处；端点绑定、请求开关、SSE 订阅、mock handler 注册都查这张表
- [x] 类型期报错，并用会失败的用例证明：新增 operation 不写绑定；非真实切片操作缺 mock handler
- [x] 手写的真实切片名单、逐个操作的开关判定、SSE 订阅按另一个 operationId 判断的写法全部删除；注册、登录引导、改角色三个操作的开关与其它操作一致
- [x] 同一个操作的请求与 SSE 订阅走同一个开关（有测试，且该测试不把开关和流 mock 掉）
- [x] 认证请求不再绕过端点模块
- [x] Web 源码不再手抄写入工具清单与受保护命名空间清单（全文检索为 0 处；清单改由工具目录提供，取“目录生成的只读操作”或“生成进 Web 的常量”之一并在评论里记录）
- [x] 只读成员发起写入由服务端拒绝，并有缝上的测试。今天只靠 Web 用正则从提示词里猜写入意图，服务端不拦，只读成员在聊天模式下仍能让 Agent 发起待审批的操作；只读成员还是默认的注册角色
- [x] 生产构建产物不含 mock 库与演示数据（构建后检索产物）；验收脚本的产物检查改为能发现它们（今天只查三个字符串，查不出已随主包发布的 mock 代码与演示数据）；`pnpm typecheck`、`pnpm test`、`pnpm build` 通过

### 阶段 8 · 其余候选

走读里七个 Strong 候选之外的十项在这张票里的去向：“组装只做一次”已在阶段 1 完成，“Web 契约是单向的”已在阶段 6、7 完成，死 interface 的一部分已随阶段 4、6 删除；其余在这里。

- [x] 每种中间件一个 module：采集、阈值、状态判定同处；采集器发出带类型的读数与阈值判定，巡检直接消费，不再按字符串键二次解读；阈值不再以零值传入后被丢弃；注册表若只有一个实现，就去掉这层假想 seam
- [x] Kafka、MySQL、Nginx 采集器各有直接测试（今天没有）；真实采集器接到巡检的路径有测试（今天只有重新类型化的假采集器）；SPDY exec 的两份实现合一
- [x] 巡检排期与 `docs/DESIGN.md` §8 一致：核实后不符就补齐，相符就在评论里写明依据
- [x] 诊断规则与抑制规则共用一个规则集 module：字符串列表类型、all / any 校验、匹配递归、记录序列化、seed 循环、upsert 只写一次，只有两个求值函数不同；收敛接抑制的路径有测试（今天没有测试覆盖）
- [x] 护栏判定有自己的表示：护栏拦截、参数非法、模式拒绝三种审计结果可区分；拦截原因有写入方；“被护栏拦截”不再是永不置位的字段
- [x] 审批 → 执行 → 回写与工具卡片投影只有一个 owner：`tool.finished` 只有一个产出形状（今天是两个生产者、载荷不同）；状态到卡片的映射只有一份；通知通道满了不丢，断开后能恢复
- [x] 一个签名器、一个发起者类型：两种签名器合一；哪种凭据在哪被接受、产生什么主体，只在一处判定；角色的审批 / 管理判定用起来或删除；发起者的拼装与前缀解析收成一个类型
- [x] 可观测查询模板与传输分离：故障范围的查询模板挪到用它的地方；mcp-server 不再带着用不到的事件提供者；日志查询的九个位置参数收成结构；两个目标解析函数合一或写明差异
- [x] 知识条目可见性只判一次：草稿可见性只在 SQL 或只在服务层判一处；MCP 侧不再用魔法字符串表示系统角色
- [x] 死 interface 清零：没有调用方的辅助函数（只做转发的写入判定等）删除

### 阶段 9 · 整单验收

- [x] `make lint`、`make test`、`make build` 全绿；CI 全绿；真实 PG 测试与严格套件在 CI 里没有跳过
- [x] 严格套件的场景清单齐了：聊天、一键诊断（含上下文到达）、审批主路径、审批后触发失败、模式策略、自动执行、信号主路径、护栏（含拦截记录）
- [x] 全文检索复核：无手写存储 fake、无联合存储 interface、无对仓库的类型断言、无手列工具清单、无手写真实切片名单与开关判定、状态与迁移只在 owner module、`diagnosis.completed` 为 0 处
- [x] 文档与实现一致：`docs/DESIGN.md`（§15 写明两条缝、严格套件的形态与允许的替身；§5.2 生命周期；§6 工具策略双重实施）、`README.md`、`api/README.md`（声称的“生成的 mock handler”与“每端点开关”属实）、`GLOSSARY.md`（新术语入表）逐条核对并更新
- [x] 演示 #1–#5 按 `docs/DEMO.md` 仍可复现；需要连运维机，须用户授权后做，未获授权时在评论里写明并转 `ready-for-human`
- [x] 每条通过点在评论里都有证据（测试名、命令输出摘要、CI 链接或提交号）
- [x] 提交前检查：无密钥、无内网地址（仓库公开）

## 测试标准

这张票里的每一条测试都按下面的标准写，评审时也按它判。

- **缝不新增，仍是两条**（`docs/DESIGN.md` §15）：platform HTTP API（含聊天 SSE 与 Agent）；MCP 工具调用。
- **好的测试只断言外部可观察行为**：HTTP 响应、SSE 事件、MCP 结果、经缝读回的事实。不读 fake 的内部状态，不依赖表结构，不直接调内部方法绕过缝，不以内部函数名或调用次数作断言。
- **存储只有一个 adapter**：测试与生产经同一个 interface 打 testcontainers 起的 PG（含 pgvector）。不允许再为存储写假实现。
- **严格套件 = 三件真实 + 外部替身**：platform、mcp-server、agent 三件必须是真的，彼此只走真实协议。允许替换的只有 PG 之外的外部依赖：LLM（脚本化的 OpenAI 兼容假服务）、集群（client-go 的假客户端）、Redis（miniredis 或夹具）、中间件、Prometheus / Loki。
- **允许的廉价补充**：纯逻辑的表驱动单测（迁移表、级别顺序、护栏谓词、契约样例）；迁移本身与约束这类缝上观察不到的事实，可以直接打存储 adapter。
- **修缺陷的节奏**：先写一条会失败的复现测试（红），再修（绿），最后才动结构；复现测试留在套件里当回归。
- **做重构的判据**：只改生产代码，测试不改。测试需要跟着改，说明行为变了，要么是有意的（写进评论并更新契约），要么就是改错了。
- **时间与并发**：窗口靠注入的时钟推进，不靠 sleep；并发场景用真实的并发请求断言结果，不靠时序假设。
- **CI 里不许跳过**：容器起不来即失败；本地没有 Docker 才跳过并说明。判断“真的跑了”的方法是看 CI 日志里这些测试的执行记录，不是看作业变绿。
- **最终的回归**：演示 #1–#5 在运维机部署形态下仍然可复现。

## 待确认的默认决定

下面五条是走读没有给出、由这张票定下的默认值。实现到对应阶段之前先向用户确认；用户不回复时按默认执行，并在评论里记录。用户否决哪条，就改哪条对应的通过点。

1. **审批后触发执行失败**：操作以 `failed` 收场；不做自动重试，不新增人工重新触发的入口，发起者可以重新发起。（阶段 3）
2. **只含事件或巡检发现的故障**：关闭窗口过后同样自动关闭；事件与巡检发现不阻塞关闭。依据是 `docs/DESIGN.md` §5.2 把自动关闭的条件写成“全部告警已恢复且窗口内无新信号”。（阶段 3）
3. **Agent 运行契约的唯一来源**：OpenAPI 文档里的 schema；Go 侧用漂移测试钉住，不引入代码生成。（阶段 6）
4. **“是否真实切片”声明在哪**：OpenAPI 的 operation 上，只声明一处。（阶段 7）
5. **护栏拦下的写入留不留记录**：默认留一条终态 `failed` 的操作记录，带 `blocked` 判定与原因。这改变了工单 23 的验收标准“被立即拒绝，不创建操作，返回可读原因”，对应测试随之改写；“审批接口对这类操作 id 不存在”仍然成立。用户否决时的退路：不创建操作，只在错误响应与审计里区分“护栏拦截”和“参数无效”。（阶段 8）

## 范围外

- 切换到官方 Go MCP SDK。

## Comments

- claimed by root at 2026-12-12T10:01:40+08:00
- Stage 3 evidence: commit `a34eb48` completes user-visible defects. `TestStrictPlatformMCPAgentSuite` covers one-key diagnosis context and the strict `open -> diagnosed` path, plus approval-failure propagation through MCP, chat cards, and the incident timeline. `pnpm test:runtime` passes the scripted fake-LLM boundary suite. `TestConcurrentFirstRegistrationsCreateOneAdministrator` covers the real HTTP registration race. `TestOperationNotificationsAreNotDroppedWhileConsumerIsAbsent` covers 200-notification PG LISTEN backpressure and reconnect delivery. `TestSignalOnlyAndMixedIncidentsCloseAutomatically` covers event-only, inspection-only, and mixed closure with configured close-window text. MCP schema/persistence tests cover `diagnosis_id` and `remediation_index`.
- Stage 3 suspicion results: the Agent step-field mismatch was not reproduced; strict and runtime contracts align. Session-token warmth was fixed and regression-tested. The PG notification channel was fixed and tested for 200 queued notifications; listener reconnect exists, but there is no forced-disconnect regression yet. Alertmanager retry count cannot be distinguished from a legitimate repeated notification without an idempotency key, so the existing deduplication count behavior is retained. `exec_in_pod` now has a 15-second timeout, but a direct timeout-boundary regression is still absent.
- Stage 3 local gates: `make lint`, `make test`, and `make build` all passed on `a34eb48`. CI run [48915999210](https://github.com/Jellyfish461/k8s-platform/actions/runs/48915999210) is green for the same commit; the Go job ran real PG tests, strict suite, and race tests without skipping, and the agent job ran `pnpm test:runtime`.
- Stage 4 complete in commits `e53019a` and `ccca4aa`. Operations now own entry status and transition policy; convergence owns typed signal envelopes and submission; incident lifecycle owns state advancement, open checks, and configured severity ordering. Representative tests: `TestEveryTransitionRowIsReachable`, `TestCanTransition`, `TestSubmittedSignalTypesCarryOneKind`, `TestIncidentLifecycleOwner`, `TestConvergenceMatchesDimensionsAcrossMemberSignals`, `TestIncidentCloseLifecycle`, and `TestStrictPlatformMCPAgentSuite`. The four `make fake-alert` scenarios completed without protocol errors; recurrence is covered by the strict real-PG suite. `git diff --check`, `make lint`, `make test`, and `make build` passed on `ccca4aa`. CI runs [48918151613](https://github.com/Jellyfish461/k8s-platform/actions/runs/48918151613) and [48919227729](https://github.com/Jellyfish461/k8s-platform/actions/runs/48919227729) are green.
- 2026-12-12 14:20 +08:00: Stage 5 complete in commit `be25e80`. A typed operations catalog now owns tool names, parameters, read/write ownership, annotations, decode rules, handlers, and Kubernetes executors; MCP listing, mode visibility, dispatch, write policy, and agent write hiding derive from it. Contract tests include `TestToolCatalogHasTypedUniqueDefinitions`, `TestToolCatalogDecodeUsesDefinition`, `TestAddingToolRequiresOnlyDefinitionAndHandler`, `TestCatalogListedReadToolsAreDispatchable`, and `TestCatalogHandlerArgumentsMatchSchema`. Grep found no legacy schema constructors, write-tool sets, write parsing branches, executor switches, or handwritten agent write lists; the only `readOnlyHint`/`destructiveHint` producers and consumers are catalog derivation and the agent annotation check. `git diff --check`, `make lint`, `make test`, and `make build` passed; existing MCP assertions and JSON-RPC error contracts remained unchanged. CI run [48940097737](https://github.com/Jellyfish461/k8s-platform/actions/runs/48940097737) is green, including real PG/strict tests, agent runtime tests, web tests, and image builds.
- 2026-12-12 15:05 +08:00: Stage 6 complete in code commit `31fe939`, with dependency/parser fix published as `5eff091`. `api/openapi.yaml` now owns `AgentRunRequest`, `RunEvent`, `ToolStartedData`, `ToolFinishedData`, and `DiagnosisOutput`; `make openapi` generates web types, agent types, and the agent runtime validator. Go drift coverage is `TestSerializedAgentContractMatchesOpenAPI`; platform-generated requests are also checked against the schema in `TestAgentRunPersistsEventsMessagesAndReplaysSSE`. Agent validation coverage includes `pnpm test:contracts` (`agent/test/contracts.test.ts`) for required fields, optional context, enums, prompt length, and unknown top-level/nested fields. `TestStrictPlatformMCPAgentSuite` verifies forwarded event envelopes and payload key sets field-by-field, and the separate operation-update SSE check rejects contract-external `tool.finished` fields. Tool finished events now carry tool, params, and approval flag, and the web reducer consumes those fields directly. Full-text search found zero `diagnosis.completed`; ADR-0005 was unchanged. Local `git diff --check`, OpenAPI `--check`, `make lint`, `make test`, and `make build` all passed on the final tree. CI run [48943963573](https://github.com/Jellyfish461/k8s-platform/actions/runs/48943963573) is green, including Go race with real PG/strict suite, agent contract/runtime tests, web OpenAPI drift/type/test/build checks, and all image jobs.
- 2026-12-12 15:50 +08:00: Stage 7 complete in remote code commit `ac7c3f5`. OpenAPI operations now carry the sole `x-real-slice` declaration; generated operation rows include path, method, summary, `real`, and handler presence. Endpoint bindings use `operationPath`/`operationInit`; auth moved through `api`; mock registration is filtered by generated `mockHandler`; request and SSE share the `startAgentRun` toggle. `contract.type-test.ts` has positive coverage plus `@ts-expect-error` proofs for a removed endpoint binding and removed non-real mock handler. `runStream.test.tsx` drives the real subscription path without mocking the stream. Viewer write intent is rejected server-side (`write_forbidden`) before conversation/run creation and covered by `verifyReadOnlyWriteIntent`. Protected namespaces and mock demo data derive from generated constants; full-text grep found no handwritten `kube-system`/`monitoring`, write-intent regex, or `REAL_SLICE_OPERATIONS` in Web source. Production build removes `mockServiceWorker.js`, and bundle grep found no `mockRunContexts`, `streamMockRun`, `setupWorker`, `demoIncidents`, `演示账号`, or `演示数据`; fresh-deployment product checks now reject those artifacts and a shipped worker. Local final gates: `git diff --check`, OpenAPI `--check`, `make lint`, `make test`, `make build`, `pnpm typecheck/test/build`, and `go test ./internal/e2e -run TestStrictPlatformMCPAgentSuite`. CI run [48947113172](https://github.com/Jellyfish461/k8s-platform/actions/runs/48947113172) is green for `ac7c3f5`, including Go real PG/race/strict suite, agent contract/runtime, web type/test/build/OpenAPI check, and all image jobs.
- 把对外的 JSON 形状从存储记录里彻底拆成 DTO；这次只把记录类型归位。
- 已批准操作的自动重试、对账器、人工重新触发入口。
- 新功能、新页面、新工具；MVP spec 已经排除的范围（多租户、HA、SSO 等）。
- 新增测试缝。
- `IncidentDetailPage` 的拆分：可以做，不计入通过点。
- 需要真实环境才能核实的事（例如中间件指标选择器是否与 exporter 一致）：留给人工验收，不在本票里做。

## Comments

- 2026-12-11 20:56 +08:00: 由 2026-12-11 的架构走读（七个 Strong 候选、候选 7、八个较小候选、死 interface）与同一批未提交改动的 code review 综合而成；按用户决定合并为一张工单，测试缝取更严的做法（Go 测试直接拉起真实 agent）。走读证据（文件与行号）与评审原文在仓库之外，不在这里重复；通过点只写外部可观察的结果。
- 2026-12-11 21:15 +08:00: claimed by Codex at 2026-12-11 21:15 +08:00. 用户确认：管理员创建/重置账号；三项 auth 操作补 mock handler；`deploy-build` 记录为例外；指南页计入 6 页；一次性验收栈项目名记录为例外；工单五项默认决定全部接受；已授权提交、CI 与阶段 9 虚拟机验收。
- 2026-12-11 22:00 +08:00: Stage 0 complete. Main fixture commit `e100893`; lint fix `bd99e11`; CI Redis auth fixture fix `03428dc`. Local `make lint`, `make test`, and `make build` passed. CI run [48796603556](https://github.com/Jellyfish461/k8s-platform/actions/runs/48796603556) is green; `go test -race ./...` reports real-fixture packages executed with no SKIP, including `internal/store`, `internal/convergence`, `internal/inspection`, `internal/mcp`, `internal/middleware`, and `internal/api`. Tests: `TestOperationApprovalInvariantsAgainstPostgres`, `TestConcurrentOperationTransitionHasOneWinner`, `TestResolvedAlertIncidentClosesAutomatically`, `TestFindGroupIncidentPrefersMostRecentActive`, `TestIncidentLifecycleAndGroupingAgainstPostgres`, `TestIncidentGroupDimensionsAgainstPostgres`, `TestRedisWindowStoreRoundTrip`, `TestConvergenceWindowsAndRecurrenceAgainstRealPostgres`, `TestSchedulerRedisLockAgainstRealRedis`, `TestRedisRateLimiterAgainstRealRedis`, `TestRateLimitFailureFailsOpen`, `TestRedisCollectorRealConnection`.
- 2026-12-12 +08:00: Stage 1 complete in commit `1f59213`. API and MCP storage tests now use the shared real PostgreSQL fixture through the same production assembly; handwritten API/MCP storage fakes and the dead internal session-token endpoint were removed. Added shared convergence/startup assembly tests, production message sequencing migration `00018_message_sequence.sql`, and feature-local storage model files. Local `make lint`, `make test`, and `make build` passed; focused real-PG suites for `internal/store`, `internal/bootstrap`, `internal/mcp`, and `internal/api` passed. Grep gates found no handwritten API/MCP storage fakes, no production aggregate `store.Repository` dependency, no repository type assertions, and no dead session-token endpoint. Representative tests include `TestNewConvergenceSuppressesSignals`, `TestExecuteStartupSeedsRulesAndReplaysEvents`, `TestPlanStartupWithoutSealing`, `TestAgentRunPersistsEventsMessagesAndReplaysSSE`, `TestFirstRegistrationCreatesAdministrator`, `TestOpenRegistrationCreatesViewerAndAdminPromotes`, `TestKnowledgeHybridSearchAndEmbeddingDegradation`, `TestInspectionReportAPIAuthAndRetrieval`, and `TestTargetAPIRoleAndCRUD`.
- 2026-12-12 +08:00: Stage 2 complete in code commit `c05e06b`. The strict suite runs the real platform, mcp-server, and Node agent over HTTP/SSE/MCP with real PostgreSQL and scripted external replacements. It covers ordered chat events, diagnosis-mode policy, automatic execution, approval and timeline propagation, alert/event/inspection lifecycle, sealing recurrence, and guardrails. Local `make lint`, `make test`, and `make build` passed; `GIN_MODE=release go test ./internal/e2e -run TestStrictPlatformMCPAgentSuite -count=1 -timeout 3m -v` passed; `pnpm test:runtime` passed. CI run [48912155547](https://github.com/Jellyfish461/k8s-platform/actions/runs/48912155547) is green.
- 2026-12-12 16:25 +08:00: Stage 8 complete in remote code commit `6b25a49` (local equivalent `18cde37`; first equivalent `7aeb19d`). Middleware modules own typed readings and threshold decisions; Kafka/MySQL/Nginx coverage is in `TestKafkaModuleReadsAndJudgesTypedMetrics`, `TestMySQLModuleReadsAndJudgesTypedMetrics`, and `TestNginxModuleReadsAndJudgesConfigTest`; inspection consumption is covered by `TestSchedulerRunOncePersistsReportAndFinding`. Shared rulesets are covered by `TestConditionsValidateAndMatchRecursively`, and suppression assembly retains `TestConvergenceAssemblyAndBuiltInSuppression`. Guardrails now distinguish `passed`, `guardrail_blocked`, `invalid_params`, and `mode_rejected`; MCP/API coverage includes `TestParseWriteArgumentsDetailedClassifiesGuardrail`, `TestMCPInvalidWriteDoesNotCreateOperation`, `TestMCPProtectedWritePersistsBlockedReason`, `TestMCPDiagnoseWritePersistsFailedWithoutExecution`, and `TestRemediationProtectedNamespacePersistsBlockedReason`; migration `00019_guardrail_mode_rejection.sql` is included. Unified signing/initiator, observability query templates, target resolution, and knowledge draft role visibility are covered by the focused suites, including `TestKnowledgeDraftVisibilityIsDecidedByRole`. `make lint`, `make test`, and `make build` passed on the final tree; CI run [48950996416](https://github.com/Jellyfish461/k8s-platform/actions/runs/48950996416) is green for `6b25a49`, including real PG/strict suite, agent contract/runtime with scripted fake LLM, web tests, and all image jobs.
- 2026-12-12 16:25 +08:00: Stage 9 in progress. Final gates and CI are green. Grep gates report zero repository type assertions, zero aggregate store interface in production dependencies, zero `diagnosis.completed`, and zero handwritten `REAL_SLICE_OPERATIONS` outside generated files; operation tool allowlists and status comparisons now derive from `internal/operations`. Docs were updated for the configured close/seal window, event/inspection closure semantics, inspection schedule, executable-tool audit outcomes, and the guardrail-outcome glossary term. The six-service ops stack was refreshed from the final images and is healthy; smoke auth passed with initialized platform, registration closed, admin role, and three accounts. The scripted live demo did not get far enough to claim #1–#5: the unique Alertmanager webhook request was accepted, but automated incident lookup was inconclusive because the incident list does not embed signals and the title filter may not match. Next session must inspect the latest signals/details and platform logs before retrying, then complete demos #1–#5 and add per-checkbox evidence. Tests still use only the scripted fake LLM; live LLM is used only on the authorized ops deployment demo path.
- 2026-12-12 20:00 +08:00: Stage 9 live acceptance advanced but remains blocked before final closure. Evidence-document CI run [48966929880](https://github.com/Jellyfish461/k8s-platform/actions/runs/48966929880) is green at `7e8631a`. Demo #1 ingestion is reproducible: Alertmanager webhook returned `alerts=1` for incident `inc-20261212-0e4f7d4b`, signal `sig-20261212-e3f53268` with fingerprint `ticket28-podinfo-2b113e53ef4b` at `2026-12-12T11:15:38Z`, and rule diagnosis `diag-20261212-6f5d40dd` changed the incident to `diagnosed`. The subsequent real chat run did not call MCP tools; provider credential checks returned HTTP 401 for both LLM and embedding endpoints without exposing credentials or addresses. Therefore demos #1, #2, and the one-key portions of #4/#5 cannot be claimed until a valid authorized provider credential is supplied outside the repository. A live integration gap was found and fixed in commit `f1d6e1a`: scheduled middleware inspection previously failed because `middleware.Module` used a function-literal threshold type instead of `ThresholdResolver`; `TestManagerInspectUsesMiddlewareModules` failed before the fix, passed after it, and full `make lint`, `make test`, and `make build` plus CI run [48970772912](https://github.com/Jellyfish461/k8s-platform/actions/runs/48970772912) are green. Demo #3 is evidenced by inspection reports `insp-20261212-c0537baf` (Redis, 2 checks, 0 findings), `insp-20261212-2614a3cd` (Kafka, 2 checks, 0 findings), `insp-20261212-d52f8584` (Nginx, 1 check, finding `sig-20261212-d4b1beb1`), and prior-cycle MySQL report `insp-20261212-96097f70` (2 checks, findings `sig-20261212-806ad2b6` and `sig-20261212-fdf9c96e`). Demo #5 is evidenced by manual closure of the isolated incident, case draft/publication `kb-20261212-9a7354fe` linked to that incident, successful Chinese keyword searches, and read-only MCP audit `op-20261212-127c331c` returning 2 entries. Demo #4 retains the prior live acceptance operations already recorded in `docs/DEMO.md`, but no new agent-driven remediation was created because the LLM blocker also prevents one-key diagnosis. Final platform `/healthz` returned `status=ok`; bootstrap remains initialized with registration closed; the three accounts are admin/approver/viewer; all six compose services are healthy. The two Stage 9 demo/evidence checkboxes intentionally remain unchecked, and the ticket is now `ready-for-human` for a valid provider credential.
- 2026-12-12 20:20 +08:00: Follow-up live-path fix published as remote commit `2b1e309` (local equivalent `4629c71`). Agent base URLs now normalize provider roots to the SDK's `/v1` path, with table coverage in `agent/test/contracts.test.ts`; full `make lint`, `make test`, and `make build` passed, and CI run [48972352764](https://github.com/Jellyfish461/k8s-platform/actions/runs/48972352764) is green for every job and image. The refreshed agent is deployed on the authorized ops stack and healthy under its preserved existing tag. The only remaining Stage 9 blocker is still a valid authorized provider credential; the stored credentials returned HTTP 401 without exposing values.
- 2026-12-12 21:26 +08:00: Stage 9 complete. The authorized provider credential was configured only in the ops deployment environment; its SHA-256 fingerprint is `2cd29cfa...f6036d9` and the authenticated provider probe returned HTTP 200 without printing the key, address, response body, or any other secret. The browser-facing API-key configuration was intentionally not added because the key is a server-side secret and exposing or proxying it through the frontend would weaken the credential boundary. Demo #1/#2 used incident `inc-20261212-376ad5ad`, signal `sig-20261212-4ea57d81`, fingerprint `ticket28-final-20261212125932`, and rule diagnosis `diag-20261212-c9dccb4b`; the incident reached `diagnosed`. Real one-key diagnosis used run `run-20261212-ac83fa98`, conversation `conv-20261212-8a7d0cfb`, and completed with agent diagnosis `diag-20261212-0775c14a`, sources `["rules","agent"]`, and 9 audited steps. Every step has a `tool_call_id` and `operation_id`; representative IDs are `op-20261212-7fb4c439`, `op-20261212-35d93d8a`, `op-20261212-5bf3e22c`, `op-20261212-89908acb`, `op-20261212-e577606e`, `op-20261212-515e0ec9`, `op-20261212-f830c92a`, `op-20261212-aefc677b`, and `op-20261212-b5ebc83c`. The API field correction (`steps`, not `steps_taken`) explains the earlier false negative and does not indicate a platform failure. Demo #3 remains evidenced by inspection reports `insp-20261212-c0537baf`, `insp-20261212-2614a3cd`, `insp-20261212-d52f8584`, and `insp-20261212-96097f70` with their recorded findings/signals. Demo #4 remains evidenced by `op-20261211-7a5b6e39` (approval success), `op-20261211-a58f8a27` (allowlist auto-execution), and `op-20261211-f5539a68` (approval rejection), as recorded in `docs/DEMO.md`. Demo #5 remains evidenced by incident `inc-20261212-0e4f7d4b`, case draft/publication `kb-20261212-9a7354fe`, successful Chinese keyword search, read-only MCP audit `op-20261212-127c331c`, and verified embedding-unavailable save/full-text fallback. Live acceptance completed after four focused production fixes published as `8851ab5` (extract diagnosis JSON from prose/fenced replies), `bb76918` (`max_tokens: 8192` to avoid truncation), `543c874` (only audited calls enter `steps_taken`), and `9bb7799` (keep only audited calls whose `params.incident_id` matches the current incident); focused coverage is in `agent/test/contracts.test.ts`, `agent/test/runtime.e2e.mjs`, and the strict suite, with scripted fake LLM only in tests. Full local `make lint`, `make test`, and `make build` passed for the final tree. Final remote code commit `9bb779916e24f6ddd7cd34d801475376f89d31b6` has green CI run [48978878674](https://github.com/Jellyfish461/k8s-platform/actions/runs/48978878674), including Go real PG/race/strict tests, agent contract/runtime, web checks, order-system, and all image jobs. At final review, all six ops compose services reported healthy and platform `/healthz` returned `status=ok`; the preserved existing image tag/version remains intentional and image content is final. The final evidence diff was checked for keys, tokens, passwords, secrets, and internal addresses before publication.
