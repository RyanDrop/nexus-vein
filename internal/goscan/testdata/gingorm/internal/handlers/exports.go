package handlers

import "github.com/gin-gonic/gin"

// Exports has no dependencies and is registered through new(Exports).
type Exports struct{}

func (e *Exports) Routes(group *gin.RouterGroup) {
	group.GET("/exports/:id", e.Get)
}

func (e *Exports) Get(c *gin.Context) { c.Status(204) }
