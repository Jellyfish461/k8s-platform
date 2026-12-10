-- +goose Up
CREATE EXTENSION IF NOT EXISTS vector;
CREATE EXTENSION IF NOT EXISTS pg_trgm;

CREATE TABLE knowledge_entries (
    id text PRIMARY KEY,
    type text NOT NULL,
    title text NOT NULL,
    summary text NOT NULL DEFAULT '',
    body text NOT NULL,
    tags jsonb NOT NULL DEFAULT '[]'::jsonb,
    middleware_type text,
    incident_ref text,
    status text NOT NULL DEFAULT 'draft',
    embedding vector(1024),
    embedding_status text NOT NULL DEFAULT 'pending',
    embedding_error text,
    embedding_updated_at timestamptz,
    created_by uuid,
    search_text text GENERATED ALWAYS AS (
        lower(
            title || ' ' || summary || ' ' || body || ' ' ||
            translate(tags::text, '[]"', '  ') || ' ' ||
            coalesce(middleware_type, '') || ' ' ||
            coalesce(incident_ref, '')
        )
    ) STORED,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT knowledge_entries_type_check CHECK (type IN ('sop', 'case')),
    CONSTRAINT knowledge_entries_status_check CHECK (status IN ('draft', 'published')),
    CONSTRAINT knowledge_entries_embedding_status_check CHECK (
        embedding_status IN ('pending', 'ready', 'failed')
    ),
    CONSTRAINT knowledge_entries_middleware_type_check CHECK (
        middleware_type IS NULL OR
        middleware_type IN ('redis', 'kafka', 'mysql', 'nginx')
    )
);

CREATE INDEX knowledge_entries_search_text_trgm_idx
    ON knowledge_entries USING gin (search_text gin_trgm_ops);
CREATE INDEX knowledge_entries_embedding_hnsw_idx
    ON knowledge_entries USING hnsw (embedding vector_cosine_ops);
CREATE INDEX knowledge_entries_type_status_idx
    ON knowledge_entries (type, status, created_at DESC);
CREATE INDEX knowledge_entries_incident_ref_idx
    ON knowledge_entries (incident_ref);

INSERT INTO knowledge_entries (
    id, type, title, summary, body, tags, middleware_type, status
)
VALUES
(
    'SOP-CrashLoop',
    'sop',
    'Pod CrashLoopBackOff 排查 SOP',
    '按退出码、最近变更、探针和依赖的顺序排查容器反复重启。',
    E'# Pod CrashLoopBackOff 排查 SOP\n\n## 适用场景\n\n- 容器反复退出并进入 BackOff。\n- Prometheus 报 KubePodCrashLooping。\n\n## 排查步骤\n\n1. 执行 `kubectl describe pod`，确认 `lastState.terminated.exitCode` 和 reason。\n2. 查看容器末尾日志，区分启动失败、配置错误和依赖不可达。\n3. 对比最近镜像、环境变量、ConfigMap、Secret 与工作负载变更。\n4. 检查 liveness/readiness 探针、资源限制和启动依赖。\n\n## 处置建议\n\n- 配置错误先回滚到上一个稳定版本。\n- 依赖故障先恢复依赖，再确认应用能完成启动。\n\n## 完成标准\n\n- Pod Ready，且连续 10 分钟无新的 CrashLoop 事件。',
    '["Pod", "CrashLoopBackOff", "应用"]'::jsonb,
    NULL,
    'published'
),
(
    'SOP-OOMKilled',
    'sop',
    '容器 OOMKilled 排查 SOP',
    '核对退出码、内存曲线、limit 配置和内存增长来源。',
    E'# 容器 OOMKilled 排查 SOP\n\n## 适用场景\n\n- 退出码 137 且 `terminated.reason=OOMKilled`。\n- 容器内存工作集接近或超过 limit。\n\n## 排查步骤\n\n1. 确认 Pod 终止原因是 OOMKilled，而不是节点级 OOM。\n2. 对比故障窗口内 `container_memory_working_set_bytes` 与 memory limit。\n3. 检查 JVM/Go/Python 等运行时堆配置是否超过容器限额。\n4. 对比版本、流量、缓存和 GC 曲线，识别泄漏或突发增长。\n\n## 处置建议\n\n- 确认非泄漏后按实际峰值上调 memory request/limit。\n- 疑似版本缺陷先回滚，并保留内存曲线证据。\n\n## 完成标准\n\n- 容器不再 OOMKilled，内存峰值留有安全余量。',
    '["Pod", "OOMKilled", "内存"]'::jsonb,
    NULL,
    'published'
),
(
    'SOP-NodeNotReady',
    'sop',
    'Node NotReady 恢复 SOP',
    '先恢复 kubelet 与节点基础资源，再处理节点上的业务负载。',
    E'# Node NotReady 恢复 SOP\n\n## 适用场景\n\n- Kubernetes 节点进入 NotReady。\n- Prometheus 报 KubeNodeNotReady，或节点持续失联。\n\n## 排查步骤\n\n1. 查看 Node condition、kubelet 日志和容器运行时状态。\n2. 检查 MemoryPressure、DiskPressure、PIDPressure 和驱逐事件。\n3. 验证节点到 API Server、CNI、NTP 和镜像仓库的连通性。\n4. 确认节点上的系统守护进程和磁盘 I/O 是否异常。\n\n## 处置建议\n\n- 先恢复 kubelet、磁盘、内存或网络等节点根因。\n- 短期无法恢复时 cordon 并 drain，将负载迁到健康节点。\n\n## 完成标准\n\n- 节点 Ready，Pod 调度恢复，且无新的节点压力告警。',
    '["Node", "NotReady", "kubelet"]'::jsonb,
    NULL,
    'published'
),
(
    'SOP-KafkaConsumerLag',
    'sop',
    'Kafka 消费延迟排查 SOP',
    '先定位瓶颈分区和消费组状态，再判断处理能力或数据积压。',
    E'# Kafka 消费延迟排查 SOP\n\n## 适用场景\n\n- 消费组 total lag 超过阈值且持续增长。\n- 巡检发现 `kafka.consumer_group_lag` 异常。\n\n## 排查步骤\n\n1. 按分区查看 lag 分布，确认是均匀积压还是热点分区。\n2. 检查消费组是否活跃、成员数量、rebalance 记录和暂停状态。\n3. 对比消费者吞吐、下游数据库/Redis 调用延迟和处理错误。\n4. 核对 topic 分区数、消息速率、批量大小与 consumer 并发。\n\n## 处置建议\n\n- 下游瓶颈先扩容依赖或优化慢查询。\n- 热点分区评估 key 设计与分区数。\n- 短期积压可扩容消费者实例，但不要超过分区数。\n\n## 完成标准\n\n- lag 稳定下降并回到阈值内，消费组无持续 rebalance。',
    '["Kafka", "消费延迟", "lag"]'::jsonb,
    'kafka',
    'published'
),
(
    'SOP-RedisMemory',
    'sop',
    'Redis 内存异常排查 SOP',
    '定位内存增长来源，区分大 Key、淘汰策略不足和真实容量不足。',
    E'# Redis 内存异常排查 SOP\n\n## 适用场景\n\n- `used_memory/maxmemory` 超过告警阈值。\n- Redis 出现驱逐、写入失败或延迟上升。\n\n## 排查步骤\n\n1. 记录 used_memory、used_memory_rss、maxmemory 和内存碎片率。\n2. 检查 evicted_keys、命中率、连接数和慢查询。\n3. 抽样识别大 Key、过期策略异常的新 Key 和业务写入来源。\n4. 核对 maxmemory-policy、TTL 设置和最近缓存变更。\n\n## 处置建议\n\n- 误用 Redis 做持久存储时迁移数据并设置 TTL。\n- 大 Key 分片或异步清理，避免阻塞。\n- 真实容量不足先扩容，并同步调整告警容量水位。\n\n## 完成标准\n\n- 内存低于阈值，写入恢复，驱逐不再持续增长。',
    '["Redis", "内存", "maxmemory"]'::jsonb,
    'redis',
    'published'
)
ON CONFLICT (id) DO NOTHING;

-- +goose Down
DROP TABLE knowledge_entries;
DROP EXTENSION IF EXISTS pg_trgm;
DROP EXTENSION IF EXISTS vector;
