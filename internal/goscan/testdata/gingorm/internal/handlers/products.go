package handlers

import (
	"github.com/gin-gonic/gin"

	"example.com/shop/internal/repositories"
)

type ProductHandler struct {
	repository repositories.ProductRepository
}

func (h *ProductHandler) List(c *gin.Context) {
	products, _ := h.repository.List()
	c.JSON(200, products)
}
