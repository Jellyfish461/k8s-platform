# 25: 知识库——条目、混合检索、search_knowledge、案例沉淀 → 演示 #5

**What to build:** 让经验可沉淀、被使用：知识条目（SOP / 案例）的 CRUD API 与页面（Markdown 编辑、标签、中间件类型、关联故障、全文搜索）；迁移 seed 五篇 SOP（Pod CrashLoop、OOMKilled、Node NotReady、Kafka 消费延迟、Redis 内存）；混合检索：PG 全文（zhparser 或 pg_trgm）+ pgvector（1024 维），embedding 经 OpenAI 兼容 endpoint（默认 SiliconFlow `BAAI/bge-m3`，备用 Ollama）在创建/更新时异步生成，结果合并排序；`search_knowledge` 工具；规则 `kb_refs` 在一键诊断 prompt 中附 SOP 正文；故障关闭时“沉淀为案例”生成预填草稿（信号、诊断、处置、关联故障）。**演示 #5**：关闭一个 CrashLoop 故障并沉淀为案例；下一次同类故障的一键诊断上下文引用了 SOP，Agent 回答引用知识条目。

**Blocked by:** 19

**Status:** done

- [x] 知识库页可新建 / 编辑 / 搜索 SOP 与案例；全文搜索对中文可用
- [x] 混合检索：关键词与语义各命中一次的测试；embedding endpoint 不可达时降级为仅全文并有提示
- [x] `search_knowledge` 工具可用，鉴权与操作记录同 10
- [x] 一键诊断的 prompt 中包含 kb_refs 引用的 SOP 正文（用假 LLM 捕获请求体断言）
- [x] “沉淀为案例”生成带预填内容的草稿并关联原故障
- [x] 演示 #5 跑通，记录进 `docs/DEMO.md`
- [x] 测试（API 缝 + MCP 缝）：CRUD、检索两条、降级一条、案例生成一条
- [x] 若 09b 已完成：知识库页（列表、搜索、编辑器、案例入口）从 mock 切到真实数据；否则做最小页面
## Comments

- 2026-12-09 14:55 +08:00: 仓库已推送（https://github.com/Jellyfish461/k8s-platform），可按 `docs/agents/issue-tracker.md` 末节切换到 GitHub Issues。
- 2026-12-10 22:17 +08:00: claimed by /root/ticket25_impl at 2026-12-10 22:17 +08:00
- 2026-12-11 11:52 +08:00: Live acceptance passed on `6ae923196233cabb89f7e23117d5b540a28619bb`: Chinese SOP create/search/update succeeded; case draft `kb-20261211-16d639d7` links `inc-20261210-3f65456a`; MCP `search_knowledge` audit is `op-20261211-b085a88d` with `succeeded`. Five duplicate acceptance drafts were removed, preserving this evidence entry. CI run `48705921453` is green.
