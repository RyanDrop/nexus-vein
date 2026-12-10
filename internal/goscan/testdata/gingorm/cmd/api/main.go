package main

import (
	"github.com/gin-gonic/gin"

	"example.com/shop/internal/handlers"
	"example.com/shop/internal/repositories"
	"example.com/shop/internal/routes"
	"example.com/shop/internal/services"
)

type config struct{ HealthPath string }

func main() {
	cfg := config{HealthPath: "/health"}
	r := gin.Default()
	orders := handlers.NewOrderHandler(services.NewOrderService(repositories.NewOrderRepository(nil)))
	routes.Register(r, orders, &handlers.ProductHandler{})
	r.GET(cfg.HealthPath, func(c *gin.Context) { c.Status(200) })
	_ = r.Run()
}
