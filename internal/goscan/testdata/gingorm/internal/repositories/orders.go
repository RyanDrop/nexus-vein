package repositories

import (
	"fmt"

	"gorm.io/gorm"

	"example.com/shop/internal/constants"
	"example.com/shop/internal/entities"
)

type OrderRepository interface {
	List(status string) ([]entities.Order, error)
	Get(id string) (*entities.Order, error)
	Create(order *entities.Order) error
	UpdateStatus(id, status string) error
	Paid() ([]map[string]any, error)
	Report(min string) ([]map[string]any, error)
	Search(customer string, minTotal int) ([]map[string]any, error)
}

type orderRepository struct {
	db *gorm.DB
}

func NewOrderRepository(db *gorm.DB) OrderRepository {
	return &orderRepository{db: db}
}

func (r *orderRepository) List(status string) ([]entities.Order, error) {
	var orders []entities.Order
	query := r.db.Model(&entities.Order{})
	if status != "" {
		query = query.Where("status = ?", status)
	}
	err := query.Order("created_at DESC").Find(&orders).Error
	return orders, err
}

func (r *orderRepository) Get(id string) (*entities.Order, error) {
	var order entities.Order
	if err := r.db.Select("id", "status", "total").First(&order, "id = ?", id).Error; err != nil {
		return nil, err
	}
	err := r.items(order.ID).Find(&order.Items).Error
	return &order, err
}

func (r *orderRepository) items(orderID int64) *gorm.DB {
	return r.db.Table("order_items i").Where("i.order_id = ?", orderID).Order("i.sku")
}

func (r *orderRepository) Create(order *entities.Order) error {
	return r.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(order).Error; err != nil {
			return err
		}
		return tx.Create(&order.Items).Error
	})
}

func (r *orderRepository) UpdateStatus(id, status string) error {
	return r.db.Model(&entities.Order{}).Where("id = ?", id).Update("status", status).Error
}

func (r *orderRepository) Paid() ([]map[string]any, error) {
	var rows []map[string]any
	err := r.db.Raw(constants.ListPaid).Scan(&rows).Error
	return rows, err
}

func (r *orderRepository) Report(min string) ([]map[string]any, error) {
	query := constants.ListPaid
	if min != "" {
		query += " AND o.total >= ?"
	}
	var rows []map[string]any
	err := r.db.Raw(query + orderBy(), min).Scan(&rows).Error
	return rows, err
}

func orderBy() string { return " ORDER BY o.created_at" }

func (r *orderRepository) Search(customer string, minTotal int) ([]map[string]any, error) {
	query, args := buildSearch(customer, minTotal)
	var rows []map[string]any
	err := r.db.Raw(query+" "+searchOrder(customer), args...).Scan(&rows).Error
	return rows, err
}

// buildSearch mirrors report builders that return the SQL with its arguments.
func buildSearch(customer string, minTotal int) (string, []any) {
	query := `SELECT * FROM (` + constants.ListPaid + `) AS report WHERE 1=1`
	if customer != "" {
		query += fmt.Sprintf(" AND report.customer = '%s'", customer)
	}
	if minTotal > 0 {
		query += fmt.Sprintf(" AND report.total > %d", minTotal)
	}
	return query, nil
}

func searchOrder(sortBy string) string {
	if sortBy == "" {
		return "ORDER BY report.id"
	}
	return "ORDER BY " + sortBy + " DESC"
}
