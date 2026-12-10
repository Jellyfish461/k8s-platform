package demo

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

type fakeCache struct {
	values map[string]string
}

func (cache *fakeCache) Get(_ context.Context, key string) (string, error) {
	value, ok := cache.values[key]
	if !ok {
		return "", ErrCacheMiss
	}
	return value, nil
}

func (cache *fakeCache) Set(_ context.Context, key, value string, _ time.Duration) error {
	cache.values[key] = value
	return nil
}

func (cache *fakeCache) Ping(context.Context) error {
	return nil
}

type fakeProductStore struct {
	products map[string]Product
	fail     bool
}

func (store *fakeProductStore) Product(_ context.Context, productID string) (Product, error) {
	if store.fail {
		return Product{}, errors.New("db unavailable")
	}
	product, ok := store.products[productID]
	if !ok {
		return Product{}, ErrOrderNotFound
	}
	return product, nil
}

func (store *fakeProductStore) Ping(context.Context) error {
	if store.fail {
		return errors.New("db unavailable")
	}
	return nil
}

type fakeOrderStore struct{}

func (store *fakeOrderStore) Order(_ context.Context, orderID string) (Order, error) {
	if orderID == "missing" {
		return Order{}, ErrOrderNotFound
	}
	return Order{ID: orderID, Status: OrderStatusCompleted}, nil
}

func (store *fakeOrderStore) Ping(context.Context) error {
	return nil
}

type fakeProducer struct {
	events []OrderCreatedEvent
	fail   bool
}

func (producer *fakeProducer) Produce(_ context.Context, event OrderCreatedEvent) error {
	if producer.fail {
		return errors.New("kafka unavailable")
	}
	producer.events = append(producer.events, event)
	return nil
}

func (producer *fakeProducer) Ping(context.Context) error {
	if producer.fail {
		return errors.New("kafka unavailable")
	}
	return nil
}

func newTestAPI(cache *fakeCache, products *fakeProductStore, producer *fakeProducer) http.Handler {
	return NewAPIService(
		cache,
		products,
		&fakeOrderStore{},
		producer,
		NewAPIMetrics(prometheus.NewRegistry()),
		time.Minute,
	).Router()
}

func TestProductUsesCacheThenDatabase(t *testing.T) {
	cache := &fakeCache{values: map[string]string{}}
	products := &fakeProductStore{products: map[string]Product{
		"sku-book": {ID: "sku-book", Name: "Book", PriceCents: 1990},
	}}
	handler := newTestAPI(cache, products, &fakeProducer{})

	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("ready status = %d, body = %s", response.Code, response.Body.String())
	}

	encoded, _ := json.Marshal(products.products["sku-book"])
	cache.Set(context.Background(), ProductCacheKey("sku-book"), string(encoded), time.Minute)
	service := NewAPIService(
		cache,
		products,
		&fakeOrderStore{},
		&fakeProducer{},
		NewAPIMetrics(prometheus.NewRegistry()),
		time.Minute,
	)
	product, err := service.Product(context.Background(), "sku-book")
	if err != nil {
		t.Fatalf("Product() error = %v", err)
	}
	if product.PriceCents != 1990 {
		t.Fatalf("PriceCents = %d, want 1990", product.PriceCents)
	}
}

func TestCreateOrderPublishesEvent(t *testing.T) {
	cache := &fakeCache{values: map[string]string{
		ProductCacheKey("sku-book"): `{"id":"sku-book","name":"Book","price_cents":1990}`,
	}}
	producer := &fakeProducer{}
	handler := newTestAPI(cache, &fakeProductStore{}, producer)
	body := []byte(`{"customer_id":"customer-1","product_id":"sku-book","quantity":2}`)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/orders", bytes.NewReader(body)))

	if response.Code != http.StatusAccepted {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	if len(producer.events) != 1 || producer.events[0].TotalCents != 3980 {
		t.Fatalf("unexpected events: %#v", producer.events)
	}
}

func TestCreateOrderRejectsUnavailableProductCatalog(t *testing.T) {
	handler := newTestAPI(
		&fakeCache{values: map[string]string{}},
		&fakeProductStore{fail: true},
		&fakeProducer{},
	)
	response := httptest.NewRecorder()
	handler.ServeHTTP(
		response,
		httptest.NewRequest(http.MethodPost, "/api/orders", bytes.NewBufferString(`{"customer_id":"c","product_id":"sku","quantity":1}`)),
	)
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
}
