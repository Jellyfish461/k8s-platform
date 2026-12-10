package demo

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

var ErrOrderNotFound = errors.New("order not found")

type ProductStore interface {
	Product(ctx context.Context, productID string) (Product, error)
	Ping(ctx context.Context) error
}

type OrderStore interface {
	Order(ctx context.Context, orderID string) (Order, error)
	Ping(ctx context.Context) error
}

type OrderSink interface {
	Insert(ctx context.Context, event OrderCreatedEvent) (bool, error)
	Ping(ctx context.Context) error
}

type MySQLStore struct {
	db *sql.DB
}

func NewMySQLStore(db *sql.DB) *MySQLStore {
	return &MySQLStore{db: db}
}

func (store *MySQLStore) Ping(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	return store.db.PingContext(ctx)
}

func (store *MySQLStore) Product(ctx context.Context, productID string) (Product, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	const query = "SELECT id, name, price_cents FROM products WHERE id = ?"
	var product Product
	err := store.db.QueryRowContext(ctx, query, productID).Scan(
		&product.ID,
		&product.Name,
		&product.PriceCents,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return Product{}, ErrOrderNotFound
	}
	if err != nil {
		return Product{}, fmt.Errorf("load product: %w", err)
	}
	return product, nil
}

func (store *MySQLStore) Order(ctx context.Context, orderID string) (Order, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	const query = `
SELECT id, customer_id, product_id, quantity, unit_price_cents, total_cents,
       status, created_at, processed_at
  FROM orders
 WHERE id = ?`
	var order Order
	var processedAt sql.NullTime
	err := store.db.QueryRowContext(ctx, query, orderID).Scan(
		&order.ID,
		&order.CustomerID,
		&order.ProductID,
		&order.Quantity,
		&order.UnitPriceCents,
		&order.TotalCents,
		&order.Status,
		&order.CreatedAt,
		&processedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return Order{}, ErrOrderNotFound
	}
	if err != nil {
		return Order{}, fmt.Errorf("load order: %w", err)
	}
	if processedAt.Valid {
		order.ProcessedAt = &processedAt.Time
	}
	return order, nil
}

func (store *MySQLStore) Insert(ctx context.Context, event OrderCreatedEvent) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	const query = `
INSERT IGNORE INTO orders
    (id, customer_id, product_id, quantity, unit_price_cents, total_cents,
     status, created_at, processed_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, UTC_TIMESTAMP(3))`
	result, err := store.db.ExecContext(
		ctx,
		query,
		event.ID,
		event.CustomerID,
		event.ProductID,
		event.Quantity,
		event.UnitPriceCents,
		event.TotalCents,
		OrderStatusCompleted,
		event.CreatedAt.UTC(),
	)
	if err != nil {
		return false, fmt.Errorf("insert order: %w", err)
	}
	inserted, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("read insert result: %w", err)
	}
	return inserted == 1, nil
}
