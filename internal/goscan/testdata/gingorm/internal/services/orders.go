package services

import (
	"example.com/shop/internal/entities"
	"example.com/shop/internal/repositories"
)

type OrderService interface {
	List(status string) ([]entities.Order, error)
	Get(id string) (*entities.Order, error)
	Create(order *entities.Order) error
	UpdateStatus(id, status string) error
	Paid() ([]map[string]any, error)
	Report(min string) ([]map[string]any, error)
	Search(customer string, minTotal int) ([]map[string]any, error)
}

type orderService struct {
	repository repositories.OrderRepository
}

func NewOrderService(repository repositories.OrderRepository) OrderService {
	return &orderService{repository: repository}
}

func (s *orderService) List(status string) ([]entities.Order, error) {
	return s.repository.List(status)
}

func (s *orderService) Get(id string) (*entities.Order, error) { return s.repository.Get(id) }

func (s *orderService) Create(order *entities.Order) error { return s.repository.Create(order) }

func (s *orderService) UpdateStatus(id, status string) error {
	return s.repository.UpdateStatus(id, status)
}

func (s *orderService) Paid() ([]map[string]any, error) { return s.repository.Paid() }

func (s *orderService) Report(min string) ([]map[string]any, error) {
	return s.repository.Report(min)
}

func (s *orderService) Search(customer string, minTotal int) ([]map[string]any, error) {
	return s.repository.Search(customer, minTotal)
}
