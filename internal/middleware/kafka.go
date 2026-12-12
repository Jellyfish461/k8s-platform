package middleware

import (
	"context"
	"fmt"
	"time"

	"github.com/IBM/sarama"

	"k8s-platform/internal/store"
)

type KafkaCollector struct {
	admin  func(addresses []string) (sarama.ClusterAdmin, sarama.Client, error)
	reader func(ctx context.Context, target store.Target) (kafkaReading, error)
}

func NewKafkaCollector() *KafkaCollector {
	return &KafkaCollector{admin: defaultKafkaAdmin}
}

func NewKafkaCollectorWithReader(reader func(ctx context.Context, target store.Target) (kafkaReading, error)) *KafkaCollector {
	return &KafkaCollector{admin: defaultKafkaAdmin, reader: reader}
}

func (collector *KafkaCollector) Name() string {
	return "kafka"
}

type kafkaReading struct {
	ConsumerGroupLag          int64
	UnderReplicatedPartitions int64
	ConsumerGroupCount        int
	TopicCount                int
	Groups                    []map[string]any
}

func (collector *KafkaCollector) Inspect(
	ctx context.Context,
	target store.Target,
	credentials Credentials,
	thresholds ThresholdResolver,
) ([]store.InspectionCheck, map[string]any, error) {
	reading, err := collector.read(ctx, target)
	if err != nil {
		return nil, nil, err
	}
	lagThreshold := thresholds("kafka.consumer_group_lag")
	lagStatus, lagSummary := thresholdDecision(float64(reading.ConsumerGroupLag), lagThreshold, "条", "消费组总延迟")
	lagDetail := fmt.Sprintf("total_lag %d", reading.ConsumerGroupLag)
	replicaThreshold := thresholds("kafka.under_replicated_partitions")
	replicaStatus, replicaSummary := thresholdDecision(float64(reading.UnderReplicatedPartitions), replicaThreshold, "个", "未同步副本分区")
	replicaDetail := fmt.Sprintf("under_replicated_partitions %d", reading.UnderReplicatedPartitions)
	details := map[string]any{
		"consumer_groups":             reading.Groups,
		"total_lag":                   reading.ConsumerGroupLag,
		"under_replicated_partitions": reading.UnderReplicatedPartitions,
	}
	checks := []store.InspectionCheck{
		inspectionCheck("kafka.consumer_group_lag", "Kafka 消费延迟", "kafka_consumer_group_lag", lagStatus, lagSummary, lagDetail, float64(reading.ConsumerGroupLag), lagThreshold.Crit, "条", details),
		inspectionCheck("kafka.under_replicated_partitions", "Kafka 未同步副本分区", "kafka_under_replicated_partitions", replicaStatus, replicaSummary, replicaDetail, float64(reading.UnderReplicatedPartitions), replicaThreshold.Crit, "个", details),
	}
	return checks, details, nil
}

func (collector *KafkaCollector) Collect(ctx context.Context, target store.Target, _ Credentials) ([]store.TargetCheck, map[string]any, error) {
	reading, err := collector.read(ctx, target)
	if err != nil {
		return nil, nil, err
	}
	checks := []store.TargetCheck{{
		Key:     "consumer_group_lag",
		Label:   "消费组总延迟",
		Status:  "ok",
		Value:   float64(reading.ConsumerGroupLag),
		Message: fmt.Sprintf("%d 个消费组", reading.ConsumerGroupCount),
	}}
	checks = append(checks, store.TargetCheck{
		Key:     "under_replicated_partitions",
		Label:   "未同步副本分区",
		Status:  map[bool]string{true: "crit", false: "ok"}[reading.UnderReplicatedPartitions > 0],
		Value:   float64(reading.UnderReplicatedPartitions),
		Message: fmt.Sprintf("%d 个 topic", reading.TopicCount),
	})
	details := map[string]any{
		"consumer_groups":             reading.Groups,
		"total_lag":                   reading.ConsumerGroupLag,
		"under_replicated_partitions": reading.UnderReplicatedPartitions,
	}
	return checks, details, nil
}

func (collector *KafkaCollector) read(ctx context.Context, target store.Target) (kafkaReading, error) {
	if collector.reader != nil {
		return collector.reader(ctx, target)
	}
	admin, client, err := collector.admin([]string{targetEndpoint(target)})
	if err != nil {
		return kafkaReading{}, fmt.Errorf("连接 Kafka: %w", err)
	}
	defer func() { _ = admin.Close() }()
	defer func() { _ = client.Close() }()

	groups, err := admin.ListConsumerGroups()
	if err != nil {
		return kafkaReading{}, fmt.Errorf("读取 Kafka 消费组: %w", err)
	}
	groupLags := make([]map[string]any, 0, len(groups))
	totalLag := int64(0)
	for group := range groups {
		offsets, err := admin.ListConsumerGroupOffsets(group, nil)
		if err != nil {
			return kafkaReading{}, fmt.Errorf("读取消费组 %s 偏移量: %w", group, err)
		}
		groupLag := int64(0)
		for topic, blocks := range offsets.Blocks {
			for partition, block := range blocks {
				if block.Offset < 0 {
					continue
				}
				newest, err := client.GetOffset(topic, partition, sarama.OffsetNewest)
				if err != nil {
					return kafkaReading{}, fmt.Errorf("读取 topic %s/%d 最新偏移量: %w", topic, partition, err)
				}
				if newest < 0 {
					continue
				}
				if lag := newest - block.Offset; lag > 0 {
					groupLag += lag
				}
			}
		}
		totalLag += groupLag
		groupLags = append(groupLags, map[string]any{"group": group, "lag": groupLag})
	}

	underReplicated := int64(0)
	topics, err := admin.ListTopics()
	if err != nil {
		return kafkaReading{}, fmt.Errorf("读取 Kafka topic 列表: %w", err)
	}
	topicNames := make([]string, 0, len(topics))
	for name := range topics {
		topicNames = append(topicNames, name)
	}
	if len(topicNames) > 0 {
		metadata, err := admin.DescribeTopics(topicNames)
		if err != nil {
			return kafkaReading{}, fmt.Errorf("读取 Kafka topic 元数据: %w", err)
		}
		for _, topic := range metadata {
			for _, partition := range topic.Partitions {
				if len(partition.Isr) < len(partition.Replicas) {
					underReplicated++
				}
			}
		}
	}
	return kafkaReading{
		ConsumerGroupLag:          totalLag,
		UnderReplicatedPartitions: underReplicated,
		ConsumerGroupCount:        len(groupLags),
		TopicCount:                len(topicNames),
		Groups:                    groupLags,
	}, nil
}

func defaultKafkaAdmin(addresses []string) (sarama.ClusterAdmin, sarama.Client, error) {
	config := sarama.NewConfig()
	config.Version = sarama.V2_8_0_0
	config.Net.DialTimeout = 5 * time.Second
	config.Net.ReadTimeout = 10 * time.Second
	config.Net.WriteTimeout = 5 * time.Second
	admin, err := sarama.NewClusterAdmin(addresses, config)
	if err != nil {
		return nil, nil, err
	}
	client, err := sarama.NewClient(addresses, config)
	if err != nil {
		_ = admin.Close()
		return nil, nil, err
	}
	return admin, client, nil
}
