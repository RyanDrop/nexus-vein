// Package pilot contains a synthetic HTTP API for validating static analysis.
package pilot

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
)

// NewHandler registers the pilot routes for a caller-provided PostgreSQL connection.
func NewHandler(db *sql.DB) http.Handler {
	api := ordersAPI{db: db}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", health)
	mux.HandleFunc("GET /orders", api.listOrders)
	mux.HandleFunc("POST /orders", api.createOrder)
	mux.HandleFunc("GET /orders/search", api.searchOrder)
	return mux
}

type ordersAPI struct {
	db *sql.DB
}

type order struct {
	ID         int64 `json:"id"`
	TotalCents int64 `json:"total_cents"`
}

func health(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusNoContent)
}

func (api ordersAPI) listOrders(w http.ResponseWriter, r *http.Request) {
	status := r.URL.Query().Get("status")
	orders, err := api.findByStatus(r, status)
	if err != nil {
		http.Error(w, "could not list orders", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(orders)
}

func (api ordersAPI) findByStatus(r *http.Request, status string) ([]order, error) {
	rows, err := api.db.QueryContext(r.Context(),
		"SELECT id, total_cents FROM public.orders WHERE status = $1 ORDER BY id", status)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	orders := []order{}
	for rows.Next() {
		var result order
		if err := rows.Scan(&result.ID, &result.TotalCents); err != nil {
			return nil, err
		}
		orders = append(orders, result)
	}
	return orders, rows.Err()
}

func (api ordersAPI) createOrder(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Status     string `json:"status"`
		TotalCents int64  `json:"total_cents"`
	}
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&input)
	if err != nil || input.Status == "" || input.TotalCents < 0 {
		http.Error(w, "invalid order", http.StatusBadRequest)
		return
	}

	var id int64
	err = api.db.QueryRowContext(r.Context(),
		"INSERT INTO public.orders (status, total_cents) VALUES ($1, $2) RETURNING id",
		input.Status, input.TotalCents).Scan(&id)
	if err != nil {
		http.Error(w, "could not create order", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(struct {
		ID int64 `json:"id"`
	}{ID: id})
}

func (api ordersAPI) searchOrder(w http.ResponseWriter, r *http.Request) {
	var column string
	switch r.URL.Query().Get("field") {
	case "status":
		column = "status"
	case "customer_ref":
		column = "customer_ref"
	default:
		http.Error(w, "unsupported search field", http.StatusBadRequest)
		return
	}

	// The column is allowlisted, but the query text depends on the request.
	query := "SELECT id FROM public.orders WHERE " + column + " = $1 ORDER BY id LIMIT 1"
	var id int64
	err := api.db.QueryRowContext(r.Context(), query, r.URL.Query().Get("value")).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "could not search orders", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(struct {
		ID int64 `json:"id"`
	}{ID: id})
}
