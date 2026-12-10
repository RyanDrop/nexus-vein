package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"
)

type checksAPI struct {
	db *sql.DB
}

type check struct {
	ID          int64     `json:"id"`
	Reference   string    `json:"reference"`
	AmountCents int64     `json:"amount_cents"`
	DueOn       time.Time `json:"due_on"`
	Status      string    `json:"status"`
}

func (api checksAPI) createCheck(w http.ResponseWriter, r *http.Request) {
	var input struct {
		OrderID     int64  `json:"order_id"`
		BankID      int64  `json:"bank_id"`
		Reference   string `json:"reference"`
		AmountCents int64  `json:"amount_cents"`
		IssuedOn    string `json:"issued_on"`
		DueOn       string `json:"due_on"`
	}
	if !readJSON(w, r, &input) {
		return
	}
	issuedOn, issuedErr := time.Parse(time.DateOnly, input.IssuedOn)
	dueOn, dueErr := time.Parse(time.DateOnly, input.DueOn)
	if input.OrderID <= 0 || input.BankID <= 0 || input.Reference == "" ||
		input.AmountCents <= 0 || issuedErr != nil || dueErr != nil || dueOn.Before(issuedOn) {
		http.Error(w, "cheque inválido", http.StatusBadRequest)
		return
	}

	var id int64
	err := api.db.QueryRowContext(r.Context(), `
		INSERT INTO public.demo_checks
		    (order_id, bank_id, reference, amount_cents, issued_on, due_on, status)
		VALUES ($1, $2, $3, $4, $5, $6, 'open')
		RETURNING id`,
		input.OrderID, input.BankID, input.Reference, input.AmountCents, issuedOn, dueOn).Scan(&id)
	if err != nil {
		http.Error(w, "não foi possível cadastrar o cheque", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Location", "/v1/checks/"+strconv.FormatInt(id, 10))
	writeJSON(w, http.StatusCreated, map[string]int64{"id": id})
}

func (api checksAPI) getCheck(w http.ResponseWriter, r *http.Request) {
	id, ok := checkID(w, r)
	if !ok {
		return
	}

	var found check
	err := api.db.QueryRowContext(r.Context(), `
		SELECT id, reference, amount_cents, due_on, status
		FROM public.demo_checks
		WHERE id = $1 AND archived_at IS NULL`, id).
		Scan(&found.ID, &found.Reference, &found.AmountCents, &found.DueOn, &found.Status)
	if errors.Is(err, sql.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "não foi possível consultar o cheque", http.StatusInternalServerError)
		return
	}

	writeJSON(w, http.StatusOK, found)
}

func (api checksAPI) updateCheck(w http.ResponseWriter, r *http.Request) {
	id, ok := checkID(w, r)
	if !ok {
		return
	}
	var input struct {
		Status string `json:"status"`
	}
	if !readJSON(w, r, &input) {
		return
	}
	if input.Status != "open" && input.Status != "cleared" {
		http.Error(w, "status deve ser open ou cleared", http.StatusBadRequest)
		return
	}

	result, err := api.db.ExecContext(r.Context(), `
		UPDATE public.demo_checks SET status = $2
		WHERE id = $1 AND archived_at IS NULL`, id, input.Status)
	finishWrite(w, r, result, err)
}

func (api checksAPI) archiveCheck(w http.ResponseWriter, r *http.Request) {
	id, ok := checkID(w, r)
	if !ok {
		return
	}
	result, err := api.db.ExecContext(r.Context(), `
		UPDATE public.demo_checks SET archived_at = $2
		WHERE id = $1 AND archived_at IS NULL`, id, time.Now().UTC())
	finishWrite(w, r, result, err)
}

func checkID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "id inválido", http.StatusBadRequest)
		return 0, false
	}
	return id, true
}

func readJSON(w http.ResponseWriter, r *http.Request, dest any) bool {
	body := http.MaxBytesReader(w, r.Body, 4096)
	if err := json.NewDecoder(body).Decode(dest); err != nil {
		http.Error(w, "JSON inválido", http.StatusBadRequest)
		return false
	}
	return true
}

func finishWrite(w http.ResponseWriter, r *http.Request, result sql.Result, err error) {
	if err != nil {
		http.Error(w, "não foi possível salvar a alteração", http.StatusInternalServerError)
		return
	}
	count, err := result.RowsAffected()
	if err != nil {
		http.Error(w, "não foi possível confirmar a alteração", http.StatusInternalServerError)
		return
	}
	if count == 0 {
		http.NotFound(w, r)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
