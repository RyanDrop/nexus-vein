package mocks

import "example.com/shop/internal/entities"

// OrderRepository is a test double; the analyzer must not count it as an
// implementation.
type OrderRepository struct{}

func (OrderRepository) List(status string) ([]entities.Order, error) { return nil, nil }
func (OrderRepository) Get(id string) (*entities.Order, error)        { return nil, nil }
func (OrderRepository) Create(order *entities.Order) error            { return nil }
func (OrderRepository) UpdateStatus(id, status string) error          { return nil }
func (OrderRepository) Paid() ([]map[string]any, error)               { return nil, nil }
func (OrderRepository) Report(min string) ([]map[string]any, error)   { return nil, nil }
