package main

import (
	"database/sql"
	"errors"
	"log"
	"net/http"
	"os"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		return errors.New("informe DATABASE_URL para um banco local de demonstração")
	}

	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return err
	}
	defer db.Close()

	api := checksAPI{db: db}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/reports/checks", api.checkReport)
	mux.HandleFunc("POST /v1/checks", api.createCheck)
	mux.HandleFunc("GET /v1/checks/{id}", api.getCheck)
	mux.HandleFunc("PATCH /v1/checks/{id}", api.updateCheck)
	mux.HandleFunc("DELETE /v1/checks/{id}", api.archiveCheck)

	server := &http.Server{
		Addr:              "127.0.0.1:8091",
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	log.Print("API de demonstração em http://127.0.0.1:8091")
	return server.ListenAndServe()
}
