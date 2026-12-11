package middleware

import (
	"context"
	"fmt"
	"time"

	"github.com/IBM/sarama"

	"k8s-platform/internal/store"
)

type KafkaCollector struct {
	admin func(addresses []string) (sarama.ClusterAdmin, sarama.Client, error)
}

func NewKafkaCollector() *KafkaCollector {
	return &KafkaCollector{admin: defaultKafkaAdmin}
}

func (c *KafkaCollector) Name() string {
	return "kafka"
}

func (c *KafkaCollector) Collect(ctx context.Context, target store.Target, _ Credentials) ([]store.TargetCheck, map[string]any, error) {
	admin, client, err := c.admin([]string{targetEndpoint(target)})
	if err != nil {
		return nil, nil, fmt.Errorf("连接 Kafka: %w", err)
	}
	defer func() { _ = admin.Close() }()
	defer func() { _ = client.Close() }()

	groups, err := admin.ListConsumerGroups()
	if err != nil {
		return nil, nil, fmt.Errorf("读取 Kafka 消费组: %w", err)
	}
	groupLags := make([]map[string]any, 0, len(groups))
	totalLag := int64(0)
	for group := range groups {
		offsets, err := admin.ListConsumerGroupOffsets(group, nil)
		if err != nil {
			return nil, nil, fmt.Errorf("读取消费组 %s 偏移量: %w", group, err)
		}
		groupLag := int64(0)
		for topic, blocks := range offsets.Blocks {
			for partition, block := range blocks {
				if block.Offset < 0 {
					continue
				}
				newest, err := client.GetOffset(topic, partition, sarama.OffsetNewest)
				if err != nil {
					return nil, nil, fmt.Errorf("读取 topic %s/%d 最新偏移量: %w", topic, partition, err)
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

	underReplicatedPartitions := 0
	topicNames := make([]string, 0)
	topics, err := admin.ListTopics()
	if err != nil {
		return nil, nil, fmt.Errorf("读取 Kafka topic: %w", err)
	}
	for name := range topics {
		topicNames = append(topicNames, name)
	}
	if len(topicNames) > 0 {
		topicMetadata, err := admin.DescribeTopics(topicNames)
		if err != nil {
			return nil, nil, fmt.Errorf("读取 Kafka topic 元数据: %w", err)
		}
		for _, topic := range topicMetadata {
			for _, partition := range topic.Partitions {
				if len(partition.Isr) < len(partition.Replicas) {
					underReplicatedPartitions++
				}
			}
		}
	}

	checks := []store.TargetCheck{{
		Key:     "consumer_group_lag",
		Label:   "消费组总延迟",
		Status:  "ok",
		Value:   float64(totalLag),
		Message: fmt.Sprintf("%d 个消费组", len(groupLags)),
	}}
	checks = append(checks, store.TargetCheck{
		Key:     "under_replicated_partitions",
		Label:   "未同步副本分区",
		Status:  map[bool]string{true: "crit", false: "ok"}[underReplicatedPartitions > 0],
		Value:   float64(underReplicatedPartitions),
		Message: fmt.Sprintf("%d 个 topic", len(topicNames)),
	})
	details := map[string]any{
		"consumer_groups":             groupLags,
		"total_lag":                   totalLag,
		"under_replicated_partitions": underReplicatedPartitions,
	}
	return checks, details, nil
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
