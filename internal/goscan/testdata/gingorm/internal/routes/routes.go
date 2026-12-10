package routes

import (
	"github.com/gin-gonic/gin"

	. "example.com/shop/internal/constants"
	"example.com/shop/internal/handlers"
)

func Register(r *gin.Engine, orders *handlers.OrderHandler, products *handlers.ProductHandler) {
	api := r.Group(APIPrefix)
	group := api.Group(OrdersPath)
	{
		group.GET("", orders.List)
		group.GET("/:id", orders.Get)
		group.POST("", orders.Create)
		group.PUT("/:id/status", orders.UpdateStatus)
		group.GET("/paid", orders.Paid)
		group.GET("/report", orders.Report)
		group.GET("/search", orders.Search)
	}
	registerProducts(api.Group("/products"), products)
	new(handlers.Exports).Routes(api)
}

func registerProducts(group *gin.RouterGroup, products *handlers.ProductHandler) {
	group.GET("", products.List)
}
