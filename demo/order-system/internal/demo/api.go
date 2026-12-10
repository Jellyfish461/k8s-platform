package demo

import (
	contextPackage "context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
)

type APIMetrics struct {
	CacheLookupsTotal prometheus.Counter
	CacheHitsTotal    prometheus.Counter
	DBErrorsTotal     prometheus.Counter
	RequestDuration   *prometheus.HistogramVec
}

func NewAPIMetrics(registerer prometheus.Registerer) *APIMetrics {
	metrics := &APIMetrics{
		CacheLookupsTotal: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "order_api_cache_lookups_total",
			Help: "Product cache lookups.",
		}),
		CacheHitsTotal: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "order_api_cache_hits_total",
			Help: "Product cache hits.",
		}),
		DBErrorsTotal: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "order_db_errors_total",
			Help: "MySQL errors in the order API.",
		}),
		RequestDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "order_api_request_duration_seconds",
			Help:    "Order API request duration.",
			Buckets: prometheus.DefBuckets,
		}, []string{"method", "path", "status"}),
	}
	if registerer != nil {
		registerer.MustRegister(
			metrics.CacheLookupsTotal,
			metrics.CacheHitsTotal,
			metrics.DBErrorsTotal,
			metrics.RequestDuration,
		)
	}
	return metrics
}

type APIService struct {
	cache    CacheClient
	products ProductStore
	orders   OrderStore
	producer EventProducer
	metrics  *APIMetrics
	cacheTTL time.Duration
}

func NewAPIService(
	cache CacheClient,
	products ProductStore,
	orders OrderStore,
	producer EventProducer,
	metrics *APIMetrics,
	cacheTTL time.Duration,
) *APIService {
	if cacheTTL <= 0 {
		cacheTTL = 5 * time.Minute
	}
	return &APIService{
		cache:    cache,
		products: products,
		orders:   orders,
		producer: producer,
		metrics:  metrics,
		cacheTTL: cacheTTL,
	}
}

func (service *APIService) Product(ctx contextPackage.Context, productID string) (Product, error) {
	service.metrics.CacheLookupsTotal.Inc()
	cached, err := service.cache.Get(ctx, ProductCacheKey(productID))
	if err == nil {
		product, decodeErr := DecodeProduct(cached)
		if decodeErr == nil {
			service.metrics.CacheHitsTotal.Inc()
			return product, nil
		}
	}
	if !errors.Is(err, ErrCacheMiss) && err != nil {
		service.metrics.DBErrorsTotal.Inc()
		return Product{}, err
	}

	product, err := service.products.Product(ctx, productID)
	if err != nil {
		if errors.Is(err, ErrOrderNotFound) {
			return Product{}, err
		}
		service.metrics.DBErrorsTotal.Inc()
		return Product{}, err
	}

	encoded, err := json.Marshal(product)
	if err != nil {
		return product, nil
	}
	if err := service.cache.Set(ctx, ProductCacheKey(productID), string(encoded), service.cacheTTL); err != nil {
		return product, nil
	}
	return product, nil
}

func (service *APIService) Router() http.Handler {
	gin.SetMode(gin.ReleaseMode)
	router := gin.New()
	router.Use(gin.Recovery(), service.observe)
	router.GET("/healthz", service.health)
	router.GET("/readyz", service.ready)
	router.POST("/api/orders", service.createOrder)
	router.GET("/api/orders/:id", service.getOrder)
	return router
}

func (service *APIService) observe(context *gin.Context) {
	started := time.Now()
	context.Next()
	service.metrics.RequestDuration.
		WithLabelValues(context.Request.Method, context.FullPath(), http.StatusText(context.Writer.Status())).
		Observe(time.Since(started).Seconds())
}

func (service *APIService) health(context *gin.Context) {
	context.JSON(http.StatusOK, gin.H{"status": "ok"})
}

func (service *APIService) ready(context *gin.Context) {
	ctx, cancel := contextPackage.WithTimeout(context.Request.Context(), 5*time.Second)
	defer cancel()

	for name, check := range map[string]func() error{
		"redis":   func() error { return service.cache.Ping(ctx) },
		"mysql":   func() error { return service.orders.Ping(ctx) },
		"kafka":   func() error { return service.producer.Ping(ctx) },
		"product": func() error { _, err := service.products.Product(ctx, "sku-book"); return err },
	} {
		if err := check(); err != nil {
			context.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{
				"status":        "unavailable",
				"component":     name,
				"error_message": err.Error(),
			})
			return
		}
	}
	context.JSON(http.StatusOK, gin.H{"status": "ready"})
}

func (service *APIService) createOrder(context *gin.Context) {
	var request CreateOrderRequest
	if err := context.ShouldBindJSON(&request); err != nil {
		context.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	ctx, cancel := contextPackage.WithTimeout(context.Request.Context(), 5*time.Second)
	defer cancel()
	product, err := service.Product(ctx, request.ProductID)
	if errors.Is(err, ErrOrderNotFound) {
		context.JSON(http.StatusNotFound, gin.H{"error": "product not found"})
		return
	}
	if err != nil {
		context.JSON(http.StatusServiceUnavailable, gin.H{"error": "product catalog unavailable"})
		return
	}

	now := time.Now().UTC()
	event := OrderCreatedEvent{
		ID:             uuid.NewString(),
		CustomerID:     request.CustomerID,
		ProductID:      product.ID,
		Quantity:       request.Quantity,
		UnitPriceCents: product.PriceCents,
		TotalCents:     product.PriceCents * int64(request.Quantity),
		CreatedAt:      now,
	}
	if err := service.producer.Produce(ctx, event); err != nil {
		context.JSON(http.StatusServiceUnavailable, gin.H{"error": "order event publish failed"})
		return
	}
	context.JSON(http.StatusAccepted, CreateOrderResponse{ID: event.ID, Status: OrderStatusPending})
}

func (service *APIService) getOrder(context *gin.Context) {
	ctx, cancel := contextPackage.WithTimeout(context.Request.Context(), 3*time.Second)
	defer cancel()
	order, err := service.orders.Order(ctx, context.Param("id"))
	if errors.Is(err, ErrOrderNotFound) {
		context.JSON(http.StatusNotFound, gin.H{"error": "order not found"})
		return
	}
	if err != nil {
		context.JSON(http.StatusInternalServerError, gin.H{"error": "order lookup failed"})
		return
	}
	context.JSON(http.StatusOK, order)
}
