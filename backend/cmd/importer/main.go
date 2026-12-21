package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/wouterdamman/home-finance/internal/importer"
)

func main() {
	xlsx := flag.String("xlsx", "", "path to a workbook exported by this app")
	year := flag.Int("year", 0, "year to import (e.g. 2026)")
	dsn := flag.String("dsn", os.Getenv("DATABASE_URL"), "postgres DSN")
	wipe := flag.Bool("wipe", false, "delete existing data for year before import")
	resetMaster := flag.Bool("reset-masterdata", false, "truncate ALL data (periods + masterdata) before import")
	closeThrough := flag.Int("close-through", 0, "close periods through this month number")
	flag.Parse()

	if *xlsx == "" || *year == 0 {
		fmt.Fprintln(os.Stderr, "usage: importer --xlsx <path> --year <year> [--dsn <dsn>] [--wipe] [--close-through <month>]")
		os.Exit(1)
	}
	if *dsn == "" {
		fmt.Fprintln(os.Stderr, "DATABASE_URL or --dsn required")
		os.Exit(1)
	}

	ctx := context.Background()
	pool, err := pgxpool.New(ctx, *dsn)
	if err != nil {
		slog.Error("connect", "err", err)
		os.Exit(1)
	}
	defer pool.Close()
	if err := pool.Ping(ctx); err != nil {
		slog.Error("ping", "err", err)
		os.Exit(1)
	}

	sheets, skipped, err := importer.DetectAndParse(*xlsx)
	if err != nil {
		slog.Error("parse", "err", err)
		os.Exit(1)
	}
	slog.Info("parsed", "sheets", len(sheets))
	if len(skipped) > 0 {
		slog.Warn("sheets skipped: name did not match any known format", "sheets", skipped)
	}

	report, err := importer.Run(ctx, pool, sheets, importer.ImportOptions{
		Year:         *year,
		Wipe:         *wipe,
		ResetMaster:  *resetMaster,
		CloseThrough: *closeThrough,
	})
	if err != nil {
		slog.Error("import", "err", err)
		os.Exit(1)
	}
	for table, n := range report.ResetCounts {
		slog.Info("reset masterdata deleted rows", "table", table, "rows", n)
	}
	for _, p := range report.Problems {
		slog.Warn("row skipped", "problem", p)
	}

	fmt.Printf("\nImport report for %d:\n", *year)
	fmt.Printf("%-8s %14s %14s %14s %8s\n", "Month", "Income", "Expense", "Surplus", "Status")
	fmt.Printf("%s\n", "────────────────────────────────────────────────────────────────")
	for _, mr := range report.Months {
		status := "open"
		if mr.Closed {
			status = "closed"
		}
		fmt.Printf("%-8d %14.2f %14.2f %14.2f %8s\n",
			mr.Month,
			float64(mr.IncomeTotalCents)/100,
			float64(mr.ExpenseTotalCents)/100,
			float64(mr.SurplusCents)/100,
			status,
		)
	}
}
