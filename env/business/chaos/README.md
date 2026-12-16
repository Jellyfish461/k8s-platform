# 故障库

`scripts/fault-library.sh` 提供可重复注入和恢复的故障场景。所有资源都在
`business` 或 `middleware` 命名空间，不触碰 `monitoring`、`kube-system`。每条场景的
标准根因、注入命令与恢复命令可通过 `sh scripts/fault-library.sh list` 查看；脚本也提供
`catalog` 机器可读输出，供评分脚本使用。

| 故障 | 标准根因 | 注入 | 恢复 |
|---|---|---|---|
| `bad-env` | 工作负载环境变量配置错误导致容器启动失败 | `sh scripts/fault-library.sh inject bad-env` | `sh scripts/fault-library.sh recover bad-env` |
| `bad-configmap` | ConfigMap 内容错误导致容器启动失败 | `sh scripts/fault-library.sh inject bad-configmap` | `sh scripts/fault-library.sh recover bad-configmap` |
| `bad-image` | 镜像标签不存在导致 ImagePullBackOff | `sh scripts/fault-library.sh inject bad-image` | `sh scripts/fault-library.sh recover bad-image` |
| `hpa-downscale` | HPA 上限被下调导致副本不足 | `sh scripts/fault-library.sh inject hpa-downscale` | `sh scripts/fault-library.sh recover hpa-downscale` |
| `mysql-slow` | MySQL 慢查询拖慢数据库 | `sh scripts/fault-library.sh inject mysql-slow` | `sh scripts/fault-library.sh recover mysql-slow` |
| `kafka-lag` | 消费者暂停导致 Kafka 消费积压 | `sh scripts/fault-library.sh inject kafka-lag` | `sh scripts/fault-library.sh recover kafka-lag` |
| `api-errors` | MySQL Service 指向错误端口导致 API 数据库报错 | `sh scripts/fault-library.sh inject api-errors` | `sh scripts/fault-library.sh recover api-errors` |
| `oom-killed` | 容器内存超限被 OOMKilled | `sh scripts/fault-library.sh inject oom-killed` | `sh scripts/fault-library.sh recover oom-killed` |
| `node-disk-pressure` | 节点磁盘压力触发驱逐风险 | `sh scripts/fault-library.sh inject node-disk-pressure` | `sh scripts/fault-library.sh recover node-disk-pressure` |
| `pvc-nearly-full` | PVC 用量接近容量上限 | `sh scripts/fault-library.sh inject pvc-nearly-full` | `sh scripts/fault-library.sh recover pvc-nearly-full` |
| `crashloop-no-alert` | 未配置告警的 CrashLoop 只能靠巡检发现 | `sh scripts/fault-library.sh inject crashloop-no-alert` | `sh scripts/fault-library.sh recover crashloop-no-alert` |

## 安全约束

- 注入前脚本先清理同一故障的旧资源，因此重复注入是幂等的。
- 注入过程中任意命令失败时，`trap` 会调用对应恢复逻辑自动清理。
- `node-disk-pressure` 不向共享 VM 的根磁盘写入大文件，而是向 `business` 命名空间写入一条
  `NodeHasDiskPressure` Warning 事件，让平台走与真实 kubelet 事件相同的信号链；恢复时删除该事件。
- `mysql-slow` 只在 `platform` 库创建临时表并执行 `SELECT SLEEP(1.2)`，恢复时删除表并清理
  `performance_schema` 摘要，避免污染下一次评测。
- `kafka-lag` 会暂停 `order-worker` Deployment，注入前把原始副本数记录在对象注解里，恢复时
  写回副本数、等待 Deployment 滚动收敛并移除注解，避免恢复期的 Pending 状态干扰下一轮评测。
- `api-errors` 只把 MySQL Service 的 `targetPort` 改为 3307，等待 EndpointSlice 端口传播后
  驱动订单请求并终止 `order-web-api` 与 `order-worker` 已有的 MySQL 会话，等待
  `OrderDatabaseErrorRateHigh` 告警确认后返回；它不重启或滚动重启任何工作负载。恢复时把原
  `targetPort` 写回 Service，等待端口恢复传播并移除注解。
- `pvc-nearly-full` 只使用 `business` 下 256Mi 的临时 PVC，在 `k8s-worker2` 写入 235Mi
  后由故障自带的导出器和 PodMonitor 暴露按 PVC 声明的容量与用量，巡检据此读取超过 90% 的
  指标；恢复时删除工作负载、PVC 与 PodMonitor。
- `crashloop-no-alert` 只创建会退出失败的 Deployment，不创建额外告警规则，用来验证
  Kubernetes Warning 事件与 CrashLoop 巡检发现链路。

## 查看状态

```sh
sh scripts/fault-library.sh list
sh scripts/fault-library.sh status bad-env
```

默认使用 kubeconfig context `k8s-business`；可用 `KUBE_CONTEXT` 覆盖。

## 评测

`scripts/fault-score.sh` 逐条注入故障、等待故障与诊断、与标准根因比对，输出规则诊断和
Agent 诊断的首位命中、前三命中、耗时与工具调用数。评测只对着运维栈跑，不进 CI；评分逻辑
本身在 `internal/evaluation` 有表驱动单测。

```sh
PLATFORM_BASE_URL=http://127.0.0.1:18080 \
PLATFORM_ADMIN_EMAIL=<admin-email> \
PLATFORM_ADMIN_PASSWORD=<admin-password> \
sh scripts/fault-score.sh --reset --faults all
```

常用参数：`--faults bad-env,bad-image` 只跑指定故障；`--no-agent` 只测规则诊断；
`--json` 输出机器可读报告；`--incident-timeout 6m` 和 `--agent-timeout 3m` 控制等待上限。
脚本默认在每条故障评测后恢复现场并关闭对应故障，避免下一条故障混入旧信号。
