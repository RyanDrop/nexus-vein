package entities

import "time"

type Order struct {
	ID           int64  `gorm:"primaryKey"`
	Status       string `gorm:"column:status"`
	Total        float64
	CustomerName string `gorm:"column:customer"`
	CreatedAt    time.Time
	Summary      string      `gorm:"->"`
	Items        []OrderItem `gorm:"foreignKey:OrderID"`
}

func (Order) TableName() string { return "public.orders" }

type OrderItem struct {
	ID      int64
	OrderID int64
	SKU     string `gorm:"column:sku"`
	Qty     int
}

type Product struct {
	ID   int64
	Name string
}
