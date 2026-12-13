package parser

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/reconifyhq/reconify/config"
	"github.com/reconifyhq/reconify/engine/domain"
)

// fuzzStatement parses data as a statement of the given type with tight
// limits and fails on a panic or on an error that does not reach the user
// as a structured diagnostic: every failure must be a *StatementError,
// *RowError, *LimitError, or *MixedCurrencyError.
func fuzzStatement(t *testing.T, parserType, ext string, data []byte) {
	path := filepath.Join(t.TempDir(), "in"+ext)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	limits := InputLimits{MaxInputBytes: 1 << 20, MaxRows: 1000, MaxCellBytes: 4096, MaxRowBytes: 1 << 16, MaxColumns: 64}
	ctx := WithLimits(context.Background(), limits)
	for _, split := range []bool{false, true} {
		cfg := config.ParserCfg{Type: parserType}
		if split && parserType == config.ParserTypeCAMT053 {
			cfg.Statement = &config.StatementCfg{SplitBatches: true}
		} else if split {
			cfg.OnRowError = config.RowErrorSkip
		}
		err := ParseEach(ctx, "bank", path, cfg.WithStatementColumns(), func(domain.Transaction, int) error { return nil })
		requireStructuredStatementError(t, err)
		_, _, err = RawRowsEach(ctx, path, cfg, 0, func(map[string]string, int) error { return nil })
		requireStructuredStatementError(t, err)
	}
}

func requireStructuredStatementError(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		return
	}
	var stmtErr *StatementError
	var rowErr *RowError
	var limitErr *LimitError
	var currencyErr *MixedCurrencyError
	if errors.As(err, &stmtErr) || errors.As(err, &rowErr) || errors.As(err, &limitErr) || errors.As(err, &currencyErr) {
		return
	}
	t.Fatalf("unstructured error %T: %v", err, err)
}

func addStatementSeeds(f *testing.F, names ...string) {
	for _, name := range names {
		data, err := os.ReadFile(filepath.Join(statementDir, name)) // #nosec G304 -- fixed test fixture names.
		if err != nil {
			f.Fatal(err)
		}
		f.Add(data)
	}
}

func FuzzCAMT053(f *testing.F) {
	addStatementSeeds(f, "camt053_v08.xml", "camt053_v02.xml")
	f.Add([]byte(camtDoc(2)))
	f.Add([]byte(camtHead + camtStmt("DE01", camtBatch) + `</BkToCstmrStmt></Document>`))
	f.Fuzz(func(t *testing.T, data []byte) { fuzzStatement(t, config.ParserTypeCAMT053, ".xml", data) })
}

func FuzzOFX(f *testing.F) {
	addStatementSeeds(f, "statement.ofx", "statement_v2.ofx")
	f.Fuzz(func(t *testing.T, data []byte) { fuzzStatement(t, config.ParserTypeOFX, ".ofx", data) })
}

func FuzzMT940(f *testing.F) {
	addStatementSeeds(f, "statement.sta")
	f.Fuzz(func(t *testing.T, data []byte) { fuzzStatement(t, config.ParserTypeMT940, ".sta", data) })
}
