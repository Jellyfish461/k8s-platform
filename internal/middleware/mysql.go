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
	limit int
	open  func(driverName, dataSourceName string) (*sql.DB, error)
}

func NewMySQLCollector() *MySQLCollector {
	return &MySQLCollector{limit: 10, open: sql.Open}
}

func (c *MySQLCollector) Name() string {
	return "mysql"
}

func (c *MySQLCollector) Collect(ctx context.Context, target store.Target, credentials Credentials) ([]store.TargetCheck, map[string]any, error) {
	password, err := credentialKey(credentials, "mysql-password")
	if err != nil {
		return nil, nil, err
	}
	dsn := fmt.Sprintf(
		"platform:%s@tcp(%s)/?parseTime=false&timeout=5s&readTimeout=10s&writeTimeout=5s&allowNativePasswords=true",
		password,
		targetEndpoint(target),
	)
	db, err := c.open("mysql", dsn)
	if err != nil {
		return nil, nil, fmt.Errorf("create MySQL client: %w", err)
	}
	defer func() { _ = db.Close() }()
	pingCtx, cancelPing := context.WithTimeout(ctx, 5*time.Second)
	defer cancelPing()
	if err := db.PingContext(pingCtx); err != nil {
		return nil, nil, fmt.Errorf("MySQL 连接失败: %w", redactError(err, credentials))
	}

	queryCtx, cancelQuery := context.WithTimeout(ctx, 10*time.Second)
	defer cancelQuery()
	rows, err := db.QueryContext(queryCtx, `
		SELECT
			DIGEST_TEXT,
			COUNT_STAR,
			ROUND(SUM_TIMER_WAIT / 1000000000000, 3),
			ROUND(AVG_TIMER_WAIT / 1000000000000, 6),
			COALESCE(SUM_ROWS_EXAMINED, 0),
			COALESCE(SUM_ROWS_SENT, 0),
			COALESCE(SCHEMA_NAME, '')
		FROM performance_schema.events_statements_summary_by_digest
		WHERE SCHEMA_NAME NOT IN ('mysql', 'performance_schema', 'sys', 'information_schema')
		ORDER BY SUM_TIMER_WAIT DESC
		LIMIT ?
	`, c.limit)
	if err != nil {
		return nil, nil, fmt.Errorf("读取 MySQL performance_schema: %w", redactError(err, credentials))
	}
	defer func() { _ = rows.Close() }()
	slowQueries := make([]map[string]any, 0)
	for rows.Next() {
		var digest string
		var count int64
		var totalSeconds, averageSeconds float64
		var rowsExamined, rowsSent int64
		var schema string
		if err := rows.Scan(&digest, &count, &totalSeconds, &averageSeconds, &rowsExamined, &rowsSent, &schema); err != nil {
			return nil, nil, fmt.Errorf("scan MySQL 查询摘要: %w", err)
		}
		slowQueries = append(slowQueries, map[string]any{
			"digest":        digest,
			"count":         count,
			"total_seconds": totalSeconds,
			"avg_seconds":   averageSeconds,
			"rows_examined": rowsExamined,
			"rows_sent":     rowsSent,
			"schema":        schema,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, nil, fmt.Errorf("读取 MySQL 查询摘要: %w", err)
	}

	var threadsConnected, maxUsedConnections int64
	if err := db.QueryRowContext(queryCtx,
		`SELECT MAX(CASE WHEN VARIABLE_NAME = 'Threads_connected' THEN VARIABLE_VALUE END),
			MAX(CASE WHEN VARIABLE_NAME = 'Max_used_connections' THEN VARIABLE_VALUE END)
		 FROM performance_schema.global_status
		 WHERE VARIABLE_NAME IN ('Threads_connected', 'Max_used_connections')`,
	).Scan(&threadsConnected, &maxUsedConnections); err != nil {
		return nil, nil, fmt.Errorf("读取 MySQL 连接数: %w", redactError(err, credentials))
	}

	checks := []store.TargetCheck{
		{Key: "ping", Label: "PING", Status: "ok", Message: "MySQL 可达"},
		{Key: "connected_threads", Label: "当前连接数", Status: "ok", Value: float64(threadsConnected)},
		{Key: "max_used_connections", Label: "历史最大连接数", Status: "ok", Value: float64(maxUsedConnections)},
		{Key: "top_statements", Label: "按耗时 Top 语句", Status: "ok", Value: float64(len(slowQueries))},
	}
	details := map[string]any{
		"top_statements": slowQueries,
		"connections": map[string]any{
			"threads_connected":    threadsConnected,
			"max_used_connections": maxUsedConnections,
		},
	}
	return checks, details, nil
}
