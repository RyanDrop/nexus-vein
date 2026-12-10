package repositories

import (
	"gorm.io/gorm"

	"example.com/shop/internal/entities"
)

type ProductRepository interface {
	List() ([]entities.Product, error)
}

type sqlProducts struct{ db *gorm.DB }

func (r *sqlProducts) List() ([]entities.Product, error) {
	var out []entities.Product
	return out, r.db.Find(&out).Error
}

type cachedProducts struct{ next ProductRepository }

func (r *cachedProducts) List() ([]entities.Product, error) { return r.next.List() }
