// Package sample validates bounded raw input samples against a parser mapping.
package sample

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/reconifyhq/reconify/config"
	"github.com/reconifyhq/reconify/engine/parser"
)

// RowError identifies a row that could not be parsed using a source mapping.
type RowError struct {
	Row     int    `json:"row"`
	Message string `json:"message"`
	// BlankAmount marks a row whose amount (or both debit and credit) is
	// blank, which parser.skip_blank_amount skips.
	BlankAmount bool `json:"-"`
}

// Result describes a bounded validation scan.
type Result struct {
	RowsScanned    int `json:"rows_scanned"`
	SuccessfulRows int `json:"successful_rows"`
	// RowsFiltered counts scanned rows excluded by parser.filter; they are
	// neither successes nor errors.
	RowsFiltered int        `json:"rows_filtered,omitempty"`
	Truncated    bool       `json:"truncated"`
	Errors       []RowError `json:"errors,omitempty"`
	// MixedCurrency is the first row whose amount carried a different currency
	// symbol or code than an earlier row. The row is also listed in Errors.
	MixedCurrency *parser.MixedCurrencyError `json:"-"`
}

// Validate checks up to limit raw rows against cfg. A non-positive limit scans
// every row. Invalid rows are collected so callers can report all sample errors.
// A bank statement (ofx, camt053, mt940) is checked with its fixed layout.
func Validate(ctx context.Context, filePath string, cfg config.ParserCfg, limit int) (Result, error) {
	if parserType, err := parser.ResolveParserType(filePath, cfg); err == nil && config.IsStatementType(parserType) {
		// A bank statement's layout is fixed; check its rows the way the
		// parser reads them.
		cfg = cfg.WithStatementDefaults()
	}
	loc := time.UTC
	if cfg.TZ != "" {
		var err error
		loc, err = time.LoadLocation(cfg.TZ)
		if err != nil {
			return Result{}, fmt.Errorf("load timezone %q: %w", cfg.TZ, err)
		}
	}
	decimal := cfg.Decimal
	if decimal == "" {
		decimal = "."
	}
	result := Result{}
	headerRow := cfg.ResolvedHeaderRow()
	filter := parser.NewRowFilter(cfg.Filter)
	var firstCurrency string
	var firstCurrencyRow int
	// note records the first currency seen and reports a later, different one
	// as a row error (once is enough: the first conflict names the row).
	note := func(column, currency string, rowNum int) bool {
		if currency == "" {
			return true
		}
		if firstCurrency == "" {
			firstCurrency, firstCurrencyRow = currency, rowNum
			return true
		}
		if currency == firstCurrency {
			return true
		}
		// rowNum counts data rows; the diagnostic uses physical rows (the header is row headerRow).
		mixed := &parser.MixedCurrencyError{File: filePath, Column: column, Row: rowNum + headerRow, First: firstCurrency, FirstRow: firstCurrencyRow + headerRow, Found: currency}
		if result.MixedCurrency == nil {
			result.MixedCurrency = mixed
		}
		result.Errors = append(result.Errors, RowError{Row: rowNum, Message: fmt.Sprintf("amount column %q mixes currencies: %s here, but %s earlier", column, currency, firstCurrency)})
		return false
	}
	_, truncated, err := parser.RawRowsEach(ctx, filePath, cfg, limit, func(row map[string]string, rowNum int) error {
		result.RowsScanned++
		if !filter.KeepMap(row) {
			result.RowsFiltered++
			return nil
		}
		// Mirror the parser: with skip_blank_amount a blank amount is found
		// before the date is checked.
		if cfg.SkipBlankAmount && blankAmount(row, cfg) {
			result.Errors = append(result.Errors, RowError{Row: rowNum, Message: blankAmountMessage(cfg), BlankAmount: true})
			return nil
		}
		date := strings.TrimSpace(value(row, cfg.DateCol))
		if date == "" {
			result.Errors = append(result.Errors, RowError{Row: rowNum, Message: fmt.Sprintf("date column %q is empty", cfg.DateCol)})
			return nil
		}
		if _, err := time.ParseInLocation(cfg.DateLayout, date, loc); err != nil {
			result.Errors = append(result.Errors, RowError{Row: rowNum, Message: fmt.Sprintf("invalid date %q with layout %q", date, cfg.DateLayout)})
			return nil
		}
		if cfg.SplitAmount() {
			_, debitCur, creditCur, err := parser.ParseSplitAmountCurrency(value(row, cfg.DebitCol), value(row, cfg.CreditCol), cfg.ResolvedSign(), decimal, cfg.Thousands, cfg.Multiplier, cfg.StrictAmounts)
			if err != nil {
				result.Errors = append(result.Errors, RowError{Row: rowNum, Message: fmt.Sprintf("invalid split amount: %v", err)})
				return nil
			}
			if !note(cfg.DebitCol, debitCur, rowNum) || !note(cfg.CreditCol, creditCur, rowNum) {
				return nil
			}
			result.SuccessfulRows++
			return nil
		}
		amount := strings.TrimSpace(value(row, cfg.AmountCol))
		if amount == "" {
			result.Errors = append(result.Errors, RowError{Row: rowNum, Message: fmt.Sprintf("amount column %q is empty", cfg.AmountCol), BlankAmount: true})
			return nil
		}
		_, currency, err := parser.ParseAmountCurrency(amount, decimal, cfg.Thousands, cfg.Multiplier, cfg.StrictAmounts)
		if err != nil {
			result.Errors = append(result.Errors, RowError{Row: rowNum, Message: fmt.Sprintf("invalid amount %q", amount)})
			return nil
		}
		if !note(cfg.AmountCol, currency, rowNum) {
			return nil
		}
		result.SuccessfulRows++
		return nil
	})
	if err != nil {
		return Result{}, err
	}
	result.Truncated = truncated
	return result, nil
}

func value(row map[string]string, column string) string {
	want := strings.ToLower(strings.TrimSpace(column))
	for key, value := range row {
		if strings.ToLower(strings.TrimSpace(key)) == want {
			return value
		}
	}
	return ""
}

func blankAmountMessage(cfg config.ParserCfg) string {
	if cfg.SplitAmount() {
		return fmt.Sprintf("split amount (debit_col %q, credit_col %q) is empty", cfg.DebitCol, cfg.CreditCol)
	}
	return fmt.Sprintf("amount column %q is empty", cfg.AmountCol)
}

// blankAmount reports whether row's amount column, or both its debit and
// credit columns, are empty after trimming.
func blankAmount(row map[string]string, cfg config.ParserCfg) bool {
	if cfg.SplitAmount() {
		return strings.TrimSpace(value(row, cfg.DebitCol)) == "" && strings.TrimSpace(value(row, cfg.CreditCol)) == ""
	}
	return strings.TrimSpace(value(row, cfg.AmountCol)) == ""
}
