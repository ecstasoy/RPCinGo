# kunhua.sh 实验室整合任务

本文的 P0–P4 仅表示网站整合的交付顺序。原 [RPCinGo 交互演示计划](PLAN.md) 的 M6 继续指本地一键启动，Gorder 的 Flash Sale Lab 也保留自己的编号。P0.1–P0.6 已完成，见[采集命令与记录格式](README.md#capture-real-experiments)。P1 已实现[静态回放与导出](README.md#static-replay)。P2.1–P2.6 已在 kunhua.sh 本地实现。P2.7 已完成静态预览与本地回滚演练。P2.5 扩展已支持四策略对比，正式包由已推送的干净提交重新采集。P3 已上线。P4 已在 RPCinGo 和 kunhua.sh 本地实现并通过浏览器验收，见[构建与验证](README.md#browser-experiments)。

**首次发布目标**　访客从中英文 Projects 进入 RPC 实验室，能回放真实请求、观察一次节点故障和一次熔断恢复，能打开与录制版本一致的源代码。关掉本地 Go 服务和 etcd 后，公网演示仍然可用。现有 Live 保留在本地。

| 阶段 | 交付物 | RPCinGo | kunhua.sh | gorder | 依赖 |
| --- | --- | --- | --- | --- | --- |
| P0 | 可复现的真实实验记录 | 采集与校验 | — | — | 无 |
| P1 | 纯静态 RPC 回放包 | 回放、源码、打包 | — | — | P0 格式确认后可开始 |
| P2 | 中英文 RPC 项目入口与首发 | 嵌入适配、文案 | 页面、导入、验收与回滚 | — | P1 产物，站点外壳可提前做 |
| P3 | Gorder 接入与两个实验室统一发布 | 产物发布 | 导入与验证 | 静态导出、产物发布 | P2 的接入约定 |
| P4 | 浏览器自定义实验 | Go WASM 与本地验证 | 按需加载与页面验收 | — | P2，可与 P3 并行 |

**范围**　只涉及 [RPCinGo](https://github.com/ecstasoy/RPCinGo)、[kunhua.sh](https://github.com/ecstasoy/kunhua.sh)、[gorder](https://github.com/ecstasoy/gorder)。下表路径相对各仓库根目录。RPC 的简写 `playground/` 指 `examples/playground/`。新文件名和命令均为建议。P0–P2 不依赖 Gorder 的改动，首发不改站点 `api/`、Caddy、生产 etcd 或公网进程控制。

## P0 · 真实数据采集

| Task | 仓库与落点 | 工作与完成条件 |
| --- | --- | --- |
| P0.1 | RPCinGo · `playground/README.md`、`state.go`、`lab.go` | 定义版本化记录格式，包含场景、参数、源码版本、相对时间、状态、请求和操作。用一个成功请求和一个熔断拒绝样例验证可解析，拒绝记录不补造服务端响应。 |
| P0.2 | RPCinGo · `playground/lab.go`、`runner.go`、新增 `capture.go` | 在请求完成时采集，按请求编号关联快照和事件。当前 SSE 每 500 ms 推送、仅保留最近 12 条请求，不能只拼接 SSE。高于 24 req/s 的测试中对账，完整记录无缺号或重复。 |
| P0.3 | RPCinGo · `playground/main.go`、新增 `scenarios.go` | 增加可重复的采集入口。使用独立测试注册前缀、受控请求内容和超时，依据真实状态推进。失败时清理本轮进程和注册，不影响已运行的 Live。 |
| P0.4 | RPCinGo · `playground/scenarios.go` | 录制三节点轮询基线和 B 宕机恢复。能定位一次成功请求、B 退出、租约消失、候选集更新、B 再次成功响应，分别保留观测时刻。 |
| P0.5 | RPCinGo · `playground/breaker_integration_test.go`、`scenarios.go` | 录制报错、熔断拒绝、清除故障、半开探测和恢复。至少包含一次真实拒绝与成功探测，缺少关键状态时采集失败。 |
| P0.6 | RPCinGo · 新增 `playground/capture_test.go`、`README.md` | 导出仅允许列出的字段。用固定演示消息替代个人输入，排除主机地址、绝对路径、凭据及未清洗错误，保留节点代号。校验事件顺序、计数、脱敏和退出清理，记录复现命令。 |

**可延后**　四种选址算法各录一轮、3 → 10 → 100 节点扩容、连接池复用。连接复用须先增加可验证的连接观测，不能仅凭请求成功推断。

## P1 · 静态回放与源码

| Task | 仓库与落点 | 工作与完成条件 |
| --- | --- | --- |
| P1.1 | RPCinGo · `playground/web/app.js`、`lab.js` | 分开 Live 与 Replay 的数据入口，复用拓扑、请求和源码展示。静态模式不创建 EventSource、不发送控制 POST、不反复重连 localhost。 |
| P1.2 | RPCinGo · `playground/web/index.html`、新增 `replay.js` | 增加场景选择、播放、暂停、单步、拖动和重播。退回早期时刻后，节点、熔断器、事件和请求详情同步回退，不显示未来事件。 |
| P1.3 | RPCinGo · `playground/web/lab.js`、`lab.css` | 区分“实测回放”和“本地实时”。回放隐藏会修改集群的控件，展示录制参数和本地运行入口。明确哪些步骤依据源码解释，哪些时间为实测。 |
| P1.4 | RPCinGo · `playground/source.go`、`web/lab.js` | 构建时导出函数片段、路径及行号，替换固定的 `f92ee15`。发布包使用已提交且 GitHub 可访问的同一版本，抽查客户端、选址、服务端三个源码链接。 |
| P1.5 | RPCinGo · 新增 `scripts/export-playground.sh`、`playground/README.md` | 生成静态资源、场景索引、按需读取的记录、源码和带版本与校验和的清单。支持子路径和独立静态预览，不提交本机临时目录。 |
| P1.6 | RPCinGo · `playground/http_test.go`、新增回放测试 | 关闭 Go 与 etcd，用普通静态文件服务器在非根路径回放三组实验。覆盖损坏记录、缺失源码、场景切换，回归原有 Live 的 SSE 和控制功能。 |

## P2 · 接入 kunhua.sh，完成 RPC 首发

| Task | 仓库与落点 | 工作与完成条件 |
| --- | --- | --- |
| P2.1 | kunhua.sh · `web/lib/projects.ts`、`content/projects/rpcingo.md`、`web/components/pages/ProjectsPage.tsx` | 复用可选 `demo` 字段，按当前语言生成实验室链接。保留 code 和既有 live，检查其他项目未出现空入口。 |
| P2.2 | kunhua.sh · `web/app/(zh)/projects/rpcingo/lab/page.tsx`、`web/app/(en)/en/projects/rpcingo/lab/page.tsx`、`web/components/pages/RpcPage.tsx` | 两条静态路由共用站点布局、主题切换、语言切换、页脚和机器状态。支持直接打开、刷新、返回 Projects 对应锚点。 |
| P2.3 | RPCinGo · `playground/web/` | 导出可挂载的实验内容，保留独立预览入口。限定 CSS 和 DOM 查询范围，移除嵌入模式中重复的导航、主题脚本与页脚。离开页面后清除定时器、监听器。 |
| P2.4 | RPCinGo · `playground/web/`，kunhua.sh · `web/components/RpcReplay.tsx` | 站点传入语言和带版本的模块地址，嵌入组件跟随站点主题。补齐场景、说明、错误和无障碍标签的中英文文案。两个语言入口复用同一份数据，切换主题时图表同步。 |
| P2.5 | kunhua.sh · 新增 `web/scripts/import-rpcingo.mjs`、`web/public/demos/rpcingo/` | 首版手动导入固定版本，检查清单、校验和和允许的文件路径。静态资源与路由分开，确保构建后的 `web/out/` 可用，普通网站构建不依赖本机 RPC 仓库。 |
| P2.6 | kunhua.sh · `test/output.test.mjs`、`./check web` | 通过既有全站检查，补查中英文入口、资源、锚点、页脚和版本。浏览器覆盖手机、桌面、深浅色、键盘操作及无后端回放。 |
| P2.7 | kunhua.sh · `.github/workflows/web.yml`、`deploy/release.sh`（优先复用） | 预览完整静态导出，检查首屏只加载当前场景，记录包体和载入时间。随网站正常发版，验证上一版页面和资源可一起回滚。 |

**首发验收**　两个入口 `/projects/rpcingo/lab/` 和 `/en/projects/rpcingo/lab/` 均能从 Projects 进入。访客可对同一条请求查看选址、响应和源码，能区分节点摘除与熔断拒绝。无需启动 RPC 后端，页面不调用 RPC 控制接口。

**初版预览验收记录（v1）**　初版预览含 518 次调用。中文首屏只加载轮询场景，回放模块、样式、清单、源码和该场景合计 203,230 字节（解压后，不含主站）。本机 Chromium 单次从页面导航到播放按钮可用约 120 ms。英文另取 13,441 字节的文案。站点使用 `web/demos/rpcingo/pin.json` 固定版本，已用临时 `SITE_ROOT` 验证两个版本互切时两种语言的页面和资源摘要匹配。该结果只代表本地静态服务。

### P2.5 扩展 · 四种负载均衡策略对比

四组实验都使用三个节点，每秒 30 次请求，对比前 90 次成功调用。页面按调用序号同步展示最近 12 次选址和累计分配，可以跳转到指定调用和对应版本的 Go 实现。加权轮询使用 3∶2∶1。一致性哈希使用 30 个固定键，分别在三节点时发送三轮、B 摘除后发送一轮，按真实虚拟节点位置绘制内外环。等待摘除时的探测只进入时间轴。详见[采集和回放说明](README.md#capture-real-experiments)。

## P3 · Gorder 与版本发布

| Task | 仓库与落点 | 工作与完成条件 |
| --- | --- | --- |
| P3.1 | gorder · `public/lab/`、`scripts/lab/`、`Makefile` | 复用已有 `orders.js`、`run.js`、`sources.js` 与回放测试，导出和 RPC 同结构的资源清单。保留 Gorder 自己的业务记录格式。 |
| P3.2 | gorder · `public/lab/` | 适配站点挂载与中英文，检查 Overview、订单和秒杀互链。公网包只保留可离线使用的回放、Trace 与源码，排除本机 Live 和 Stripe 操作。 |
| P3.3 | kunhua.sh · `content/projects/gorder.md`、`web/app/`、`web/components/labs/` | 复用 P2 外壳及导入脚本，增加中英文 Gorder 路由。验证两项目往返、刷新和主题切换，检查无样式或事件残留。 |
| P3.4 | RPCinGo、gorder · 各自 `.github/workflows/` | 各仓库从固定版本构建、测试和发布带校验和的静态包；任一项目单独更新无需重新录制另一个项目。 |
| P3.5 | kunhua.sh · `web/scripts/import-lab.mjs`、`.github/workflows/web.yml`、`test/` | 用版本清单锁定两个包，更新时校验并生成可审查的差异。损坏产物阻止发布，保留上一版。定期验证源链接、包大小、移动端和站点回滚。 |

## P4 · 浏览器自定义实验

| Task | 仓库与落点 | 工作与完成条件 |
| --- | --- | --- |
| P4.1 | RPCinGo · `pkg/loadbalancer/`、`pkg/circuitbreaker/`、新增 WASM 入口 | 先验证 Go 的 js/wasm 构建依赖、时钟和包体。先跑通三节点轮询，确认可直接复用哪些算法，再决定是否需要抽离核心逻辑。 |
| P4.2 | RPCinGo · WASM 入口、`playground/web/` | 接入 1–100 个虚拟节点、权重、哈希键和四种选址算法。确定性算法与 Go 原生结果逐项对照，随机算法检查合法选择及分布。 |
| P4.3 | RPCinGo · `playground/web/`、熔断器测试 | 加入请求速率、失败比例和熔断参数。验证打开、半开、关闭及重置。展示真实算法和模拟网络、注册发现的边界，禁止将模拟时延标为实测性能。 |
| P4.4 | RPCinGo · 导出脚本，kunhua.sh · `web/components/labs/`、`test/` | 仅进入 Explore 时加载 WASM 和匹配版本的运行时。失败可回到 Replay，两标签页参数互不影响，离开后无持续计算。 |

**实现与验证**　浏览器入口为 `/projects/rpcingo/explore/`，英文版增加 `/en` 前缀。Go 引擎在 `examples/playground/explore/`，主站用 `RpcExplore.tsx` 控制独立 Worker。RPC 网络适配层依赖 Jaeger 的 Unix 套接字，已与熔断核心分开编译。用 Go 1.26.5 构建时，模块为 3,744,658 字节，gzip 后约 1.06 MB。1、3、100 节点的轮询、加权和哈希各验证 300 次，2,700 次选址与原生 Go 逐次一致。随机策略以 6,000 次采样检查合法节点和分布。一致性哈希支持单个固定 Key 和 1–10,000 名模拟用户，默认从 100 名用户中随机抽取。用户数与节点数分别设置，调整节点数时保留原有 Key。

## Live · 每位访客独立控制限时集群

- RPCinGo 提供独立会话、真实 Go 节点、etcd 注册前缀和流量状态。每组 1–5 个进程，最多并发 6 组。每次最长 10 分钟，断开且无操作 60 秒后回收。见[启动和验收步骤](README.md#per-visitor-live-sessions)。
- kunhua.sh 在构建时启用 `RPCINGO_LIVE=1`，让首页和项目页优先进入中英文 Live。回放与 1–100 节点浏览器实验各自保留入口。服务未启用时默认构建保持静态体验。
- 本机预览与公网发布分开。公网通过独立账号运行 Live 与专用 etcd 容器，限制 CPU、内存、任务数及入口请求频率。Caddy 通过 Unix 套接字只代理同源 `/api/rpcingo/live/`。现有 8090 共享集群和注册中心不对外开放。

## 建议开始顺序

1. 先做 RPCinGo 的 P0.1、P0.2、P0.4 基线部分和 P1.1，打通一次真实成功请求到静态页面的完整路径。
2. 用这份样例验证 P2.1–P2.3 的网站入口与主题，再完成故障场景、源码绑定、双语与首发验收。
3. RPC 首发后推进 P3 和 P4。随后通过 Live 验证独立集群、断线回收和资源上限。
