package middleware

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"k8s-platform/internal/store"
)

func staticThresholds(thresholds map[string]store.InspectionThreshold) ThresholdResolver {
	return func(key string) store.InspectionThreshold {
		if threshold, found := thresholds[key]; found {
			return threshold
		}
		return store.InspectionThreshold{}
	}
}

func TestKafkaModuleReadsAndJudgesTypedMetrics(t *testing.T) {
	reading := kafkaReading{
		ConsumerGroupLag:          11000,
		UnderReplicatedPartitions: 2,
		ConsumerGroupCount:        2,
		TopicCount:                3,
		Groups:                    []map[string]any{{"group": "orders", "lag": int64(11000)}},
	}
	collector := NewKafkaCollectorWithReader(func(context.Context, store.Target) (kafkaReading, error) {
		return reading, nil
	})
	target := store.Target{ID: "tgt-kafka", Type: "kafka"}
	thresholds := staticThresholds(map[string]store.InspectionThreshold{
		"kafka.consumer_group_lag":          {Warn: 1000, Crit: 10000},
		"kafka.under_replicated_partitions": {Warn: 1, Crit: 3},
	})
	checks, details, err := collector.Inspect(context.Background(), target, Credentials{}, thresholds)
	if err != nil {
		t.Fatalf("inspect kafka: %v", err)
	}
	if len(checks) != 2 || checks[0].Status != "crit" || *checks[0].Observed != 11000 {
		t.Fatalf("lag check = %+v", checks)
	}
	if checks[1].Status != "warn" || *checks[1].Observed != 2 || *checks[1].Threshold != 3 {
		t.Fatalf("replica check = %+v", checks[1])
	}
	if details["total_lag"] != reading.ConsumerGroupLag || len(details["consumer_groups"].([]map[string]any)) != 1 {
		t.Fatalf("kafka details = %+v", details)
	}
	rawChecks, _, err := collector.Collect(context.Background(), target, Credentials{})
	if err != nil {
		t.Fatalf("collect kafka: %v", err)
	}
	if len(rawChecks) != 2 || rawChecks[0].Value != 11000 || rawChecks[1].Status != "crit" {
		t.Fatalf("kafka target checks = %+v", rawChecks)
	}
}

func TestMySQLModuleReadsAndJudgesTypedMetrics(t *testing.T) {
	reading := mysqlReading{
		Reachable: true, ThreadsConnected: 320, MaxUsedConnections: 400, SlowQueryCount: 51,
		SlowQueries: []mysqlSlowQuery{{Digest: "SELECT", AverageSeconds: 1.2}},
	}
	collector := NewMySQLCollectorWithReader(func(_ context.Context, _ store.Target, credentials Credentials) (mysqlReading, error) {
		if credentials["mysql-password"] != "secret" {
			t.Fatalf("collector did not receive credentials")
		}
		return reading, nil
	})
	target := store.Target{ID: "tgt-mysql", Type: "mysql"}
	thresholds := staticThresholds(map[string]store.InspectionThreshold{
		"mysql.slow_query_count":  {Warn: 10, Crit: 50},
		"mysql.connected_threads": {Warn: 150, Crit: 300},
	})
	checks, details, err := collector.Inspect(context.Background(), target, Credentials{"mysql-password": "secret"}, thresholds)
	if err != nil {
		t.Fatalf("inspect mysql: %v", err)
	}
	if len(checks) != 2 || checks[0].Status != "crit" || *checks[0].Observed != 51 || checks[1].Status != "crit" {
		t.Fatalf("mysql checks = %+v", checks)
	}
	if len(details["top_statements"].([]mysqlSlowQuery)) != 1 {
		t.Fatalf("mysql details = %+v", details)
	}
	rawChecks, _, err := collector.Collect(context.Background(), target, Credentials{"mysql-password": "secret"})
	if err != nil {
		t.Fatalf("collect mysql: %v", err)
	}
	if len(rawChecks) != 4 || rawChecks[1].Value != 320 || rawChecks[2].Value != 400 {
		t.Fatalf("mysql target checks = %+v", rawChecks)
	}
}

type passingNginxTester struct{}

func (passingNginxTester) TestConfig(context.Context, string, string, ...string) (string, error) {
	return "syntax is ok", nil
}

func TestNginxModuleReadsAndJudgesConfigTest(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("Active connections: 4\nserver accepts handled requests\n 10 10 20\nReading: 0 Writing: 1 Waiting: 3\n"))
	}))
	t.Cleanup(server.Close)
	host, portText, _ := net.SplitHostPort(strings.TrimPrefix(server.URL, "http://"))
	port, _ := strconv.Atoi(portText)
	target := store.Target{ID: "tgt-nginx", ClusterID: "tgt-cluster", Type: "nginx", Address: host, Port: port, SecretRef: &store.TargetSecretRef{Namespace: "middleware", Name: "nginx"}}
	collector := NewNginxCollector(passingNginxTester{}, fixedTargetLookup{target: store.Target{
		ID: "tgt-cluster", Kind: "cluster", KubeconfigPath: "/tmp/kubeconfig",
	}})
	checks, details, err := collector.Inspect(context.Background(), target, Credentials{}, staticThresholds(nil))
	if err != nil {
		t.Fatalf("inspect nginx: %v", err)
	}
	if len(checks) != 1 || checks[0].Status != "ok" || checks[0].Summary != "syntax is ok" {
		t.Fatalf("nginx check = %+v", checks)
	}
	stub, _ := details["stub_status"].(map[string]any)
	if stub["active_connections"] != int64(4) || stub["requests"] != int64(20) {
		t.Fatalf("nginx details = %+v", details)
	}
	rawChecks, _, err := collector.Collect(context.Background(), target, Credentials{})
	if err != nil {
		t.Fatalf("collect nginx: %v", err)
	}
	if len(rawChecks) != 4 || rawChecks[1].Value != 4 || rawChecks[3].Status != "ok" {
		t.Fatalf("nginx target checks = %+v", rawChecks)
	}
}
