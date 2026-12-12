package middleware

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	_ "github.com/go-sql-driver/mysql"

	"k8s-platform/internal/store"
)

type MySQLCollector struct {
	limit  int
	open   func(driverName, dataSourceName string) (*sql.DB, error)
	reader func(ctx context.Context, target store.Target, credentials Credentials) (mysqlReading, error)
}

func NewMySQLCollector() *MySQLCollector {
	return &MySQLCollector{limit: 10, open: sql.Open}
}

func NewMySQLCollectorWithReader(reader func(ctx context.Context, target store.Target, credentials Credentials) (mysqlReading, error)) *MySQLCollector {
	return &MySQLCollector{limit: 10, open: sql.Open, reader: reader}
}

func (collector *MySQLCollector) Name() string {
	return "mysql"
}

type mysqlSlowQuery struct {
	Digest         string  `json:"digest"`
	Count          int64   `json:"count"`
	TotalSeconds   float64 `json:"total_seconds"`
	AverageSeconds float64 `json:"avg_seconds"`
	RowsExamined   int64   `json:"rows_examined"`
	RowsSent       int64   `json:"rows_sent"`
	Schema         string  `json:"schema"`
}

type mysqlReading struct {
	Reachable          bool
	ThreadsConnected   int64
	MaxUsedConnections int64
	SlowQueries        []mysqlSlowQuery
	SlowQueryCount     int
}

func (collector *MySQLCollector) Inspect(
	ctx context.Context,
	target store.Target,
	credentials Credentials,
	thresholds ThresholdResolver,
) ([]store.InspectionCheck, map[string]any, error) {
	reading, err := collector.read(ctx, target, credentials)
	if err != nil {
		return nil, nil, err
	}
	slowThreshold := thresholds("mysql.slow_query_count")
	slowStatus, slowSummary := thresholdDecision(float64(reading.SlowQueryCount), slowThreshold, "条", "平均耗时超过 1 秒的语句")
	slowDetail := fmt.Sprintf("top_statements %d", len(reading.SlowQueries))
	connectionThreshold := thresholds("mysql.connected_threads")
	connectionStatus, connectionSummary := thresholdDecision(float64(reading.ThreadsConnected), connectionThreshold, "个", "当前连接数")
	connectionDetail := fmt.Sprintf("threads_connected %d", reading.ThreadsConnected)
	slowDetails := map[string]any{"top_statements": reading.SlowQueries}
	details := map[string]any{
		"top_statements": reading.SlowQueries,
		"connections": map[string]any{
			"threads_connected":    reading.ThreadsConnected,
			"max_used_connections": reading.MaxUsedConnections,
		},
	}
	checks := []store.InspectionCheck{
		inspectionCheck("mysql.slow_query_count", "MySQL 慢查询", "mysql_slow_query_count", slowStatus, slowSummary, slowDetail, float64(reading.SlowQueryCount), slowThreshold.Crit, "条", slowDetails),
		inspectionCheck("mysql.connected_threads", "MySQL 连接数", "mysql_connected_threads", connectionStatus, connectionSummary, connectionDetail, float64(reading.ThreadsConnected), connectionThreshold.Crit, "个", details),
	}
	return checks, details, nil
}

func (collector *MySQLCollector) Collect(ctx context.Context, target store.Target, credentials Credentials) ([]store.TargetCheck, map[string]any, error) {
	reading, err := collector.read(ctx, target, credentials)
	if err != nil {
		return nil, nil, err
	}
	checks := []store.TargetCheck{
		{Key: "ping", Label: "PING", Status: "ok", Message: "MySQL 可达"},
		{Key: "connected_threads", Label: "当前连接数", Status: "ok", Value: float64(reading.ThreadsConnected)},
		{Key: "max_used_connections", Label: "历史最大连接数", Status: "ok", Value: float64(reading.MaxUsedConnections)},
		{Key: "top_statements", Label: "按耗时 Top 语句", Status: "ok", Value: float64(len(reading.SlowQueries))},
	}
	statements := make([]map[string]any, 0, len(reading.SlowQueries))
	for _, query := range reading.SlowQueries {
		statements = append(statements, map[string]any{
			"digest": query.Digest, "count": query.Count, "total_seconds": query.TotalSeconds,
			"avg_seconds": query.AverageSeconds, "rows_examined": query.RowsExamined,
			"rows_sent": query.RowsSent, "schema": query.Schema,
		})
	}
	details := map[string]any{
		"top_statements": statements,
		"connections": map[string]any{
			"threads_connected":    reading.ThreadsConnected,
			"max_used_connections": reading.MaxUsedConnections,
		},
	}
	return checks, details, nil
}

func (collector *MySQLCollector) read(ctx context.Context, target store.Target, credentials Credentials) (mysqlReading, error) {
	if collector.reader != nil {
		return collector.reader(ctx, target, credentials)
	}
	password, err := credentialKey(credentials, "mysql-password")
	if err != nil {
		return mysqlReading{}, err
	}
	dsn := fmt.Sprintf(
		"platform:%s@tcp(%s)/?parseTime=false&timeout=5s&readTimeout=10s&writeTimeout=5s&allowNativePasswords=true",
		password,
		targetEndpoint(target),
	)
	database, err := collector.open("mysql", dsn)
	if err != nil {
		return mysqlReading{}, fmt.Errorf("create MySQL client: %w", err)
	}
	defer func() { _ = database.Close() }()
	pingCtx, cancelPing := context.WithTimeout(ctx, 5*time.Second)
	defer cancelPing()
	if err := database.PingContext(pingCtx); err != nil {
		return mysqlReading{}, fmt.Errorf("MySQL 连接失败: %w", redactError(err, credentials))
	}

	queryCtx, cancelQuery := context.WithTimeout(ctx, 10*time.Second)
	defer cancelQuery()
	rows, err := database.QueryContext(queryCtx, `
		SELECT DIGEST_TEXT, COUNT_STAR,
			ROUND(SUM_TIMER_WAIT / 1000000000000, 3),
			ROUND(AVG_TIMER_WAIT / 1000000000000, 6),
			COALESCE(SUM_ROWS_EXAMINED, 0), COALESCE(SUM_ROWS_SENT, 0),
			COALESCE(SCHEMA_NAME, '')
		FROM performance_schema.events_statements_summary_by_digest
		WHERE SCHEMA_NAME NOT IN ('mysql', 'performance_schema', 'sys', 'information_schema')
		ORDER BY SUM_TIMER_WAIT DESC LIMIT ?
	`, collector.limit)
	if err != nil {
		return mysqlReading{}, fmt.Errorf("读取 MySQL performance_schema: %w", redactError(err, credentials))
	}
	defer func() { _ = rows.Close() }()
	queries := make([]mysqlSlowQuery, 0, collector.limit)
	for rows.Next() {
		var query mysqlSlowQuery
		if err := rows.Scan(&query.Digest, &query.Count, &query.TotalSeconds, &query.AverageSeconds,
			&query.RowsExamined, &query.RowsSent, &query.Schema); err != nil {
			return mysqlReading{}, fmt.Errorf("scan MySQL 查询摘要: %w", err)
		}
		queries = append(queries, query)
	}
	if err := rows.Err(); err != nil {
		return mysqlReading{}, fmt.Errorf("读取 MySQL 查询摘要: %w", err)
	}

	var threadsConnected, maxUsedConnections int64
	if err := database.QueryRowContext(queryCtx, `
		SELECT MAX(CASE WHEN VARIABLE_NAME = 'Threads_connected' THEN VARIABLE_VALUE END),
			MAX(CASE WHEN VARIABLE_NAME = 'Max_used_connections' THEN VARIABLE_VALUE END)
		 FROM performance_schema.global_status
		 WHERE VARIABLE_NAME IN ('Threads_connected', 'Max_used_connections')
	`).Scan(&threadsConnected, &maxUsedConnections); err != nil {
		return mysqlReading{}, fmt.Errorf("读取 MySQL 连接数: %w", redactError(err, credentials))
	}
	slowCount := 0
	for _, query := range queries {
		if query.AverageSeconds >= 1 {
			slowCount++
		}
	}
	return mysqlReading{
		Reachable: true, ThreadsConnected: threadsConnected, MaxUsedConnections: maxUsedConnections,
		SlowQueries: queries, SlowQueryCount: slowCount,
	}, nil
}
