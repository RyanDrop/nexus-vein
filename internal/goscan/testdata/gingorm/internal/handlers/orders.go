package handlers

import (
	"github.com/gin-gonic/gin"

	"example.com/shop/internal/entities"
	"example.com/shop/internal/services"
)

type OrderHandler struct {
	service services.OrderService
}

func NewOrderHandler(service services.OrderService) *OrderHandler {
	return &OrderHandler{service: service}
}

func (h *OrderHandler) List(c *gin.Context) {
	orders, err := h.service.List(c.Query("status"))
	if err != nil {
		c.JSON(500, err)
		return
	}
	c.JSON(200, orders)
}

func (h *OrderHandler) Get(c *gin.Context) {
	order, _ := h.service.Get(c.Param("id"))
	c.JSON(200, order)
}

func (h *OrderHandler) Create(c *gin.Context) {
	var order entities.Order
	_ = c.ShouldBindJSON(&order)
	c.JSON(201, h.service.Create(&order))
}

func (h *OrderHandler) UpdateStatus(c *gin.Context) {
	c.JSON(200, h.service.UpdateStatus(c.Param("id"), c.Query("status")))
}

func (h *OrderHandler) Paid(c *gin.Context) {
	rows, _ := h.service.Paid()
	c.JSON(200, rows)
}

func (h *OrderHandler) Report(c *gin.Context) {
	rows, _ := h.service.Report(c.Query("min"))
	c.JSON(200, rows)
}

func (h *OrderHandler) Search(c *gin.Context) {
	rows, _ := h.service.Search(c.Query("customer"), 0)
	c.JSON(200, rows)
}
