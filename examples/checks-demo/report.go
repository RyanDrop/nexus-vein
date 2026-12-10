package main

import (
	"context"
	"net/http"
	"time"
)

type reportLine struct {
	ID          int64     `json:"id"`
	Reference   string    `json:"reference"`
	AmountCents int64     `json:"amount_cents"`
	DueOn       time.Time `json:"due_on"`
	OrderNumber string    `json:"order_number"`
	AccountName string    `json:"account_name"`
	StoreCode   string    `json:"store_code"`
	BankName    string    `json:"bank_name"`
}

type overdueLine struct {
	ID        int64     `json:"id"`
	Reference string    `json:"reference"`
	DueOn     time.Time `json:"due_on"`
	StoreCode string    `json:"store_code"`
}

func (api checksAPI) checkReport(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	store := query.Get("store")
	through, err := time.Parse(time.DateOnly, query.Get("through"))
	if store == "" || err != nil {
		http.Error(w, "informe store e through no formato AAAA-MM-DD", http.StatusBadRequest)
		return
	}

	checks, err := api.listReportChecks(r.Context(), store)
	if err != nil {
		http.Error(w, "não foi possível gerar o relatório", http.StatusInternalServerError)
		return
	}
	overdue, err := api.listOverdueChecks(r.Context(), store, through)
	if err != nil {
		http.Error(w, "não foi possível listar cheques vencidos", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Checks  []reportLine  `json:"checks"`
		Overdue []overdueLine `json:"overdue"`
	}{Checks: checks, Overdue: overdue})
}

func (api checksAPI) listReportChecks(ctx context.Context, store string) ([]reportLine, error) {
	rows, err := api.db.QueryContext(ctx, `
		SELECT c.id, c.reference, c.amount_cents, c.due_on,
		       o.order_number, a.display_name, s.store_code, b.bank_name
		FROM public.demo_checks AS c
		JOIN public.demo_orders AS o ON c.order_id = o.id
		JOIN public.demo_accounts AS a ON o.account_id = a.id
		JOIN public.demo_stores AS s ON o.store_id = s.id
		JOIN public.demo_banks AS b ON c.bank_id = b.id
		WHERE s.store_code = $1 AND c.archived_at IS NULL
		ORDER BY c.due_on, c.id`, store)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	checks := []reportLine{}
	for rows.Next() {
		var line reportLine
		if err := rows.Scan(&line.ID, &line.Reference, &line.AmountCents, &line.DueOn,
			&line.OrderNumber, &line.AccountName, &line.StoreCode, &line.BankName); err != nil {
			return nil, err
		}
		checks = append(checks, line)
	}
	return checks, rows.Err()
}

func (api checksAPI) listOverdueChecks(ctx context.Context, store string, through time.Time) ([]overdueLine, error) {
	rows, err := api.db.QueryContext(ctx, `
		SELECT c.id, c.reference, c.due_on, s.store_code
		FROM public.demo_checks AS c
		JOIN public.demo_orders AS o ON c.order_id = o.id
		JOIN public.demo_stores AS s ON o.store_id = s.id
		WHERE s.store_code = $1 AND c.due_on <= $2
		      AND c.status = 'open' AND c.archived_at IS NULL
		ORDER BY c.due_on, c.id`, store, through)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	overdue := []overdueLine{}
	for rows.Next() {
		var line overdueLine
		if err := rows.Scan(&line.ID, &line.Reference, &line.DueOn, &line.StoreCode); err != nil {
			return nil, err
		}
		overdue = append(overdue, line)
	}
	return overdue, rows.Err()
}
