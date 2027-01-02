//nolint:staticcheck // Domain aliases keep package-internal signatures readable.
package parser

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/reconifyhq/reconify/config"
	. "github.com/reconifyhq/reconify/engine/domain"
	"github.com/reconifyhq/reconify/engine/financial"
)

type rowNormalizer struct {
	sourceName   string
	filePath     string
	locationFile string // reported in Location; defaults to filePath
	cfg          config.ParserCfg
	refPattern   *regexp.Regexp
	loc          *time.Location
	decimal      string
	multiplier   int64
	dateCache    map[string]time.Time
	cacheEnabled bool

	// currency is the first currency symbol or code seen in an amount column
	// of this file ("" until one appears). A later row with a different one is
	// a *MixedCurrencyError. Rows without a symbol neither set nor break it.
	// A normalizer serves one file on one goroutine, so no locking is needed.
	currency    string
	currencyRow int

	// balance is the running balance of the row last normalized, when
	// hasBalance is set (parser.balance.running_col).
	balance    int64
	hasBalance bool

	// sheet is the XLSX worksheet being read, reported on rounded rows.
	sheet string
	// rounded holds the cells of the current row that had more decimals than
	// the multiplier can hold.
	rounded []roundedCell
	// quality tallies the rows handed on, for RecordInputStats.
	quality DataQuality
}

// roundedCell is one cell whose value was rounded to minor units.
type roundedCell struct{ column, value string }

func newRowNormalizer(sourceName, filePath string, cfg config.ParserCfg) (*rowNormalizer, error) {
	refPattern, err := cfg.CompileRefPattern()
	if err != nil {
		return nil, fmt.Errorf("%s: source %q: ref_pattern: %w", filePath, sourceName, err)
	}
	loc := time.UTC
	if cfg.TZ != "" {
		if l, err := time.LoadLocation(cfg.TZ); err == nil {
			loc = l
		}
	}

	decimal := "."
	if cfg.Decimal != "" {
		decimal = cfg.Decimal
	}

	multiplier := cfg.Multiplier
	if multiplier <= 0 {
		multiplier = 1
	}

	return &rowNormalizer{
		sourceName:   sourceName,
		filePath:     filePath,
		locationFile: filePath,
		cfg:          cfg,
		refPattern:   refPattern,
		loc:          loc,
		decimal:      decimal,
		multiplier:   multiplier,
		dateCache:    make(map[string]time.Time),
		cacheEnabled: true,
	}, nil
}

func (n *rowNormalizer) fromRecord(headers, record []string, idRowNum, fileRowNum int) (Transaction, error) {
	values := make(map[string]string, len(headers))
	for i, h := range headers {
		if i < len(record) {
			values[h] = record[i]
		} else {
			values[h] = ""
		}
	}
	return n.fromMap(values, idRowNum, fileRowNum)
}

func (n *rowNormalizer) fromMap(values map[string]string, idRowNum, fileRowNum int) (Transaction, error) {
	n.rounded = n.rounded[:0]
	// With skip_blank_amount, a blank amount is checked first, so a memo or
	// draft line whose date is blank too is skipped rather than failing on
	// its date. Without it, the historical check order is kept.
	if n.cfg.SkipBlankAmount {
		if err := n.blankAmount(values, fileRowNum); err != nil {
			return Transaction{}, err
		}
	}
	dateStr := strings.TrimSpace(getMapCol(values, n.cfg.DateCol))
	if dateStr == "" {
		return Transaction{}, n.rowError(fileRowNum, n.cfg.DateCol, "", nil,
			fmt.Sprintf("date column %q is empty", n.cfg.DateCol))
	}

	var date time.Time
	if n.cacheEnabled {
		if t, ok := n.dateCache[dateStr]; ok {
			date = t
		} else {
			t, parseErr := time.ParseInLocation(n.cfg.DateLayout, dateStr, n.loc)
			if parseErr != nil {
				return Transaction{}, n.invalidDate(fileRowNum, dateStr, parseErr)
			}
			date = t
			if len(n.dateCache) >= 1000 {
				n.cacheEnabled = false
				n.dateCache = nil
			} else {
				n.dateCache[dateStr] = t
			}
		}
	} else {
		t, parseErr := time.ParseInLocation(n.cfg.DateLayout, dateStr, n.loc)
		if parseErr != nil {
			return Transaction{}, n.invalidDate(fileRowNum, dateStr, parseErr)
		}
		date = t
	}

	amount, amountToken, err := n.amount(values, fileRowNum)
	if err != nil {
		return Transaction{}, err
	}
	if err := n.runningBalance(values, fileRowNum); err != nil {
		return Transaction{}, err
	}
	var financials map[string]int64
	if n.cfg.Financials != nil {
		financials = make(map[string]int64, len(n.cfg.Financials.Fields)+2)
		fields := make(map[string]string, len(n.cfg.Financials.Fields)+2)
		for name, col := range n.cfg.Financials.Fields {
			fields[name] = col
		}
		if n.cfg.Financials.GrossCol != "" {
			fields["gross"] = n.cfg.Financials.GrossCol
		}
		if n.cfg.Financials.NetCol != "" {
			fields["net"] = n.cfg.Financials.NetCol
		}
		names := make([]string, 0, len(fields))
		for name := range fields {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			col := fields[name]
			value := strings.TrimSpace(getMapCol(values, col))
			if value == "" {
				return Transaction{}, n.rowError(fileRowNum, col, "", nil,
					fmt.Sprintf("financial column %q (%s) is empty", col, name))
			}
			parsed, parseErr := parseAmountCell(value, n.decimal, n.cfg.Thousands, n.multiplier, n.cfg.StrictAmounts)
			if parseErr != nil {
				return Transaction{}, n.rowError(fileRowNum, col, value, parseErr,
					fmt.Sprintf("parse financial %q (%s): %v", value, name, parseErr))
			}
			if err := n.noteCell(col, value, parsed, fileRowNum); err != nil {
				return Transaction{}, err
			}
			financials[name] = parsed.minor
		}
	}
	var financialChecks []FinancialCheck
	if n.cfg.Financials != nil {
		fields := make([]string, 0, len(financials))
		for field := range financials {
			fields = append(fields, field)
		}
		sort.Strings(fields)
		for _, field := range fields {
			actual := financials[field]
			rule, configured := n.cfg.Financials.Expectations[field]
			if !configured {
				financialChecks = append(financialChecks, FinancialCheck{Field: field, Actual: actual, Status: "unchecked"})
				continue
			}
			candidate := Transaction{Financials: financials}
			expected, evalErr := financial.Evaluate(rule, candidate)
			if evalErr != nil {
				return Transaction{}, fmt.Errorf("%s: row %d: source %q: financial expectation %q: %w", n.filePath, fileRowNum, n.sourceName, field, evalErr)
			}
			diff, diffErr := CheckedAddInt64("financial difference", actual, -expected)
			if diffErr != nil {
				return Transaction{}, fmt.Errorf("%s: row %d: financial expectation %q: %w", n.filePath, fileRowNum, field, diffErr)
			}
			status := "diff"
			if diff <= rule.ToleranceMinor && diff >= -rule.ToleranceMinor {
				status = "match"
			}
			financialChecks = append(financialChecks, FinancialCheck{Field: field, Actual: actual, Expected: expected, DiffMinor: diff, ToleranceMinor: rule.ToleranceMinor, Status: status})
		}
		if _, hasGross := financials["gross"]; hasGross {
			if net, hasNet := financials["net"]; hasNet {
				expectedNet := financials["gross"]
				settlementTolerance := int64(0)
				for field, rule := range n.cfg.Financials.Expectations {
					if field == "gross" || field == "net" {
						continue
					}
					fee, exists := financials[field]
					if !exists {
						continue
					}
					if rule.Operation == "add" {
						expectedNet, err = CheckedAddInt64("settlement expected net", expectedNet, fee)
					} else {
						expectedNet, err = CheckedAddInt64("settlement expected net", expectedNet, -fee)
					}
					if err != nil {
						return Transaction{}, fmt.Errorf("%s: row %d: source %q: settlement: %w", n.filePath, fileRowNum, n.sourceName, err)
					}
					if rule.ToleranceMinor > settlementTolerance {
						settlementTolerance = rule.ToleranceMinor
					}
				}
				diff, diffErr := CheckedAddInt64("settlement difference", net, -expectedNet)
				if diffErr != nil {
					return Transaction{}, fmt.Errorf("%s: row %d: source %q: settlement: %w", n.filePath, fileRowNum, n.sourceName, diffErr)
				}
				status := "diff"
				if diff <= settlementTolerance && diff >= -settlementTolerance {
					status = "match"
				}
				financialChecks = append(financialChecks, FinancialCheck{Field: "settlement", Actual: net, Expected: expectedNet, DiffMinor: diff, ToleranceMinor: settlementTolerance, Status: status})
			}
		}
	}

	var raw map[string]string
	if !n.cfg.SkipRaw {
		raw = make(map[string]string, len(values))
		for k, v := range values {
			raw[k] = v
		}
	}

	reference := strings.TrimSpace(getMapCol(values, n.cfg.RefCol))
	if n.refPattern != nil {
		match := n.refPattern.FindStringSubmatch(reference)
		reference = ""
		if len(match) > 1 {
			reference = strings.TrimSpace(match[1])
		}
	}
	groupKey := reference
	if n.cfg.GroupCol != "" {
		groupKey = strings.TrimSpace(getMapCol(values, n.cfg.GroupCol))
	}
	var settlementKey string
	if n.cfg.SettlementCol != "" {
		settlementKey = strings.TrimSpace(getMapCol(values, n.cfg.SettlementCol))
	}

	currency := strings.TrimSpace(getMapCol(values, n.cfg.CurrencyCol))
	if currency == "" && n.cfg.Currency != "" {
		if currency, err = ResolveCurrency(n.cfg.Currency, amountToken); err != nil {
			column, value := n.amountCells(values)
			return Transaction{}, n.rowError(fileRowNum, column, value, nil, fmt.Sprintf("parser.currency is %s, but %v", n.cfg.Currency, err))
		}
	}
	n.tallyQuality(currency, fileRowNum)

	return Transaction{
		ID:              fmt.Sprintf("%s-%d", n.sourceName, idRowNum),
		Date:            date,
		Amount:          amount,
		Source:          n.sourceName,
		Raw:             raw,
		Currency:        currency,
		Reference:       reference,
		Name:            strings.TrimSpace(getMapCol(values, n.cfg.NameCol)),
		GroupKey:        groupKey,
		SettlementKey:   settlementKey,
		Financials:      financials,
		FinancialChecks: financialChecks,
		Location:        Location{File: n.locationFile, Row: fileRowNum},
	}, nil
}

// amount reads the row's signed amount from either the single amount column
// or the configured debit/credit pair, and the currency token it carried, as
// written. A cell that does not parse is a *RowError; a second currency is a
// *MixedCurrencyError.
func (n *rowNormalizer) amount(values map[string]string, fileRowNum int) (minor int64, token string, err error) {
	if n.cfg.SplitAmount() {
		debit, credit := getMapCol(values, n.cfg.DebitCol), getMapCol(values, n.cfg.CreditCol)
		split, err := parseSplitAmount(debit, credit,
			n.cfg.ResolvedSign(), n.decimal, n.cfg.Thousands, n.multiplier, n.cfg.StrictAmounts)
		if err != nil {
			rowErr := n.rowError(fileRowNum, n.cfg.DebitCol+","+n.cfg.CreditCol, debit+","+credit, err,
				fmt.Sprintf("split amount (debit_col %q, credit_col %q): %v", n.cfg.DebitCol, n.cfg.CreditCol, err))
			rowErr.BlankAmount = strings.TrimSpace(debit) == "" && strings.TrimSpace(credit) == ""
			return 0, "", rowErr
		}
		if err := n.noteCell(n.cfg.DebitCol, debit, split.debit, fileRowNum); err != nil {
			return 0, "", err
		}
		if err := n.noteCell(n.cfg.CreditCol, credit, split.credit, fileRowNum); err != nil {
			return 0, "", err
		}
		token = split.debit.token
		if token == "" {
			token = split.credit.token
		}
		return split.minor, token, nil
	}
	amtStr := getMapCol(values, n.cfg.AmountCol)
	if amtStr == "" {
		rowErr := n.rowError(fileRowNum, n.cfg.AmountCol, "", nil,
			fmt.Sprintf("amount column %q is empty", n.cfg.AmountCol))
		rowErr.BlankAmount = true
		return 0, "", rowErr
	}
	cell, err := parseAmountCell(amtStr, n.decimal, n.cfg.Thousands, n.multiplier, n.cfg.StrictAmounts)
	if err != nil {
		rowErr := n.rowError(fileRowNum, n.cfg.AmountCol, amtStr, err,
			fmt.Sprintf("parse amount %q: %v", amtStr, err))
		rowErr.BlankAmount = strings.TrimSpace(amtStr) == ""
		return 0, "", rowErr
	}
	if err := n.noteCell(n.cfg.AmountCol, amtStr, cell, fileRowNum); err != nil {
		return 0, "", err
	}
	return cell.minor, cell.token, nil
}

// amountCells names the amount column or columns of a row and their value,
// for a row error about the amount as a whole.
func (n *rowNormalizer) amountCells(values map[string]string) (column, value string) {
	if n.cfg.SplitAmount() {
		return n.cfg.DebitCol + "," + n.cfg.CreditCol, getMapCol(values, n.cfg.DebitCol) + "," + getMapCol(values, n.cfg.CreditCol)
	}
	return n.cfg.AmountCol, getMapCol(values, n.cfg.AmountCol)
}

// noteCell records what a parsed amount cell says beyond its value: the
// currency it names, and whether it was rounded. A second currency in the
// file is a *MixedCurrencyError, and a rounded cell is a *RowError under
// on_extra_precision: fail.
func (n *rowNormalizer) noteCell(column, value string, cell amountCell, fileRowNum int) error {
	if cell.token != "" {
		currency, err := ResolveCurrency(n.cfg.Currency, cell.token)
		if err != nil {
			// The symbol contradicts parser.currency. fromMap refuses the row
			// unless currency_col settles it; compare it as written here.
			currency = cell.currency()
		}
		if err := n.noteCurrency(column, currency, fileRowNum); err != nil {
			return err
		}
	}
	if !cell.rounded {
		return nil
	}
	value = strings.TrimSpace(value)
	if n.cfg.OnExtraPrecision == config.ExtraPrecisionFail {
		rowErr := n.rowError(fileRowNum, column, value, nil, ExtraPrecisionReason(value, n.multiplier))
		rowErr.ExtraPrecision = true
		return rowErr
	}
	// One column can be mapped twice, for example as the amount and as
	// financials.gross_col; it is still one rounded cell.
	for _, seen := range n.rounded {
		if seen.column == column {
			return nil
		}
	}
	n.rounded = append(n.rounded, roundedCell{column, value})
	return nil
}

// ExtraPrecisionReason is the row-error reason of an amount that
// on_extra_precision: fail refuses.
func ExtraPrecisionReason(value string, multiplier int64) string {
	return fmt.Sprintf("amount %q has more decimals than multiplier %d can hold", value, multiplier)
}

// tallyQuality counts a row that is about to be handed on.
func (n *rowNormalizer) tallyQuality(currency string, fileRowNum int) {
	if currency == "" {
		n.quality.RowsWithoutCurrency++
	}
	if len(n.rounded) == 0 {
		return
	}
	n.quality.RowsRounded++
	for _, cell := range n.rounded {
		if len(n.quality.Rounded) == MaxRoundedRowsListed {
			return
		}
		n.quality.Rounded = append(n.quality.Rounded, RoundedRow{
			File: n.locationFile, Row: fileRowNum, Sheet: n.sheet, Column: cell.column, Value: cell.value,
		})
	}
}

// blankAmount returns a *RowError with BlankAmount set when the row's amount
// is blank: the amount column, or both debit and credit columns, are empty
// after trimming. It returns nil otherwise.
func (n *rowNormalizer) blankAmount(values map[string]string, fileRowNum int) *RowError {
	if n.cfg.SplitAmount() {
		debit, credit := getMapCol(values, n.cfg.DebitCol), getMapCol(values, n.cfg.CreditCol)
		if strings.TrimSpace(debit) != "" || strings.TrimSpace(credit) != "" {
			return nil
		}
		rowErr := n.rowError(fileRowNum, n.cfg.DebitCol+","+n.cfg.CreditCol, debit+","+credit, nil,
			fmt.Sprintf("split amount (debit_col %q, credit_col %q) is empty", n.cfg.DebitCol, n.cfg.CreditCol))
		rowErr.BlankAmount = true
		return rowErr
	}
	value := getMapCol(values, n.cfg.AmountCol)
	if strings.TrimSpace(value) != "" {
		return nil
	}
	rowErr := n.rowError(fileRowNum, n.cfg.AmountCol, value, nil,
		fmt.Sprintf("amount column %q is empty", n.cfg.AmountCol))
	rowErr.BlankAmount = true
	return rowErr
}

// rowError describes a configured column of row fileRowNum that failed to
// parse.
func (n *rowNormalizer) rowError(fileRowNum int, column, value string, err error, reason string) *RowError {
	return &RowError{
		Source: n.sourceName, File: n.filePath, Row: fileRowNum,
		Column: column, Value: value, Reason: reason, Err: err,
	}
}

func (n *rowNormalizer) invalidDate(fileRowNum int, value string, err error) *RowError {
	return n.rowError(fileRowNum, n.cfg.DateCol, value, err,
		fmt.Sprintf("invalid date %q with layout %q: %v", value, n.cfg.DateLayout, err))
}

// noteCurrency records the first currency token of the file and rejects a
// different one on a later row. It is only called for cells that carried a
// token, so plain numeric cells never reach it.
func (n *rowNormalizer) noteCurrency(column, currency string, fileRowNum int) error {
	if n.currency == "" {
		n.currency, n.currencyRow = currency, fileRowNum
		return nil
	}
	if currency == n.currency {
		return nil
	}
	return &MixedCurrencyError{
		Source: n.sourceName, File: n.filePath, Column: column, Row: fileRowNum,
		First: n.currency, FirstRow: n.currencyRow, Found: currency,
	}
}

func getMapCol(values map[string]string, colName string) string {
	if colName == "" {
		return ""
	}
	want := strings.ToLower(strings.TrimSpace(colName))
	for k, v := range values {
		if strings.ToLower(strings.TrimSpace(k)) == want {
			return v
		}
	}
	return ""
}
