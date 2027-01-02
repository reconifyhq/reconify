//nolint:staticcheck // Domain aliases keep package-internal signatures readable.
package parser

import (
	"fmt"
	"strings"
	"time"

	"github.com/reconifyhq/reconify/config"
	. "github.com/reconifyhq/reconify/engine/domain"
)

// Running-balance row orders reported in BalanceSummary.RunningOrder.
const (
	OrderOldestFirst = "oldest_first"
	OrderNewestFirst = "newest_first"
)

// BalanceCount is the statement balance tallied over one full read of an
// input, for a source that configures parser.balance.
type BalanceCount struct {
	// Rows and Movement count the rows handed on to matching and the sum of
	// their signed amounts, in minor units.
	Rows     int
	Movement int64
	// Currency is the rows' currency; MixedCurrencies is set when rows named
	// more than one, which makes a single balance meaningless.
	Currency        string
	MixedCurrencies bool
	// HasRunning is set when at least one row had a running balance. Opening
	// and closing are then derived from it in RunningOrder.
	HasRunning     bool
	RunningOpening int64
	RunningClosing int64
	RunningOrder   string
	// Statement is set for a bank statement source (ofx, camt053, mt940),
	// whose balances are reported without parser.balance. StatementOpening
	// and StatementClosing are the balances the file states, nil when it
	// states none, and Accounts counts the distinct accounts it covers.
	Statement        bool
	StatementOpening *int64
	StatementClosing *int64
	Accounts         int
	// StatementOpeningValue and StatementClosingValue are the balances as the
	// file writes them, set only when they have more decimals than the
	// multiplier can hold, so StatementOpening or StatementClosing is rounded.
	StatementOpeningValue string
	StatementClosingValue string
}

// balancePoint is one row that carried a running balance.
type balancePoint struct {
	balance int64
	// before is the movement of the rows read before this one, in file order.
	before int64
	amount int64
}

// balanceTally accumulates a BalanceCount during one read, in constant
// memory. A nil tally ignores every row.
type balanceTally struct {
	count       BalanceCount
	first, prev balancePoint
	// firstDate and lastDate are the dates of the first and last rows in
	// file order, which tell the order apart when the balances cannot.
	firstDate    time.Time
	lastDate     time.Time
	oldestLinks  int
	newestLinks  int
	runningCount int
}

// newBalanceTally returns a tally for cfg, or nil when the source does not
// configure parser.balance.
func newBalanceTally(cfg config.ParserCfg) *balanceTally {
	if cfg.Balance == nil {
		return nil
	}
	return &balanceTally{}
}

// add counts tx, a row handed on to matching, and the running balance the
// normalizer read from it, if any.
func (t *balanceTally) add(tx Transaction, n *rowNormalizer) error {
	if t == nil {
		return nil
	}
	before := t.count.Movement
	movement, err := CheckedAddInt64("balance movement", before, tx.Amount)
	if err != nil {
		return fmt.Errorf("%s: row %d: source %q: %w", n.filePath, tx.Location.Row, n.sourceName, err)
	}
	t.count.Movement = movement
	t.count.Rows++
	if t.count.Rows == 1 {
		t.firstDate = tx.Date
	}
	t.lastDate = tx.Date

	currency := strings.TrimSpace(tx.Currency)
	if currency == "" {
		currency = n.currency
	}
	switch {
	case currency == "":
	case t.count.Currency == "":
		t.count.Currency = currency
	case !strings.EqualFold(currency, t.count.Currency):
		t.count.MixedCurrencies = true
	}

	if !n.hasBalance {
		return nil
	}
	p := balancePoint{balance: n.balance, before: before, amount: tx.Amount}
	if t.runningCount == 0 {
		t.first = p
	} else {
		// Between two rows with a balance, the later balance in file order
		// is the earlier one plus the amounts in between (oldest first), or
		// the earlier one is the later plus them (newest first). Counting
		// which link holds more often tells the order apart.
		if want, ok := sumInt64(t.prev.balance, p.before, p.amount, -t.prev.before, -t.prev.amount); ok && want == p.balance {
			t.oldestLinks++
		}
		if want, ok := sumInt64(p.balance, p.before, -t.prev.before); ok && want == t.prev.balance {
			t.newestLinks++
		}
	}
	t.prev = p
	t.runningCount++
	return nil
}

// result derives the running opening and closing balances and returns the
// count. A nil tally returns nil.
func (t *balanceTally) result() *BalanceCount {
	if t == nil {
		return nil
	}
	count := t.count
	if t.runningCount == 0 {
		return &count
	}
	first, last, total := t.first, t.prev, count.Movement
	newestFirst := t.newestLinks > t.oldestLinks ||
		t.newestLinks == t.oldestLinks && t.lastDate.Before(t.firstDate)
	var opening, closing int64
	var okOpen, okClose bool
	if newestFirst {
		// first is the newest balance: newer rows (before it in the file)
		// move it to the closing balance. last is the oldest: it and the
		// older rows after it move the opening balance to it.
		count.RunningOrder = OrderNewestFirst
		closing, okClose = sumInt64(first.balance, first.before)
		opening, okOpen = sumInt64(last.balance, -total, last.before)
	} else {
		count.RunningOrder = OrderOldestFirst
		opening, okOpen = sumInt64(first.balance, -first.before, -first.amount)
		closing, okClose = sumInt64(last.balance, total, -last.before, -last.amount)
	}
	if okOpen && okClose {
		count.HasRunning = true
		count.RunningOpening, count.RunningClosing = opening, closing
	} else {
		count.RunningOrder = ""
	}
	return &count
}

// sumInt64 adds values, reporting false on overflow.
func sumInt64(values ...int64) (int64, bool) {
	total, err := CheckedAddInt64("balance", values...)
	return total, err == nil
}

// runningBalance parses the row's running-balance cell into n.balance. A
// blank cell leaves the row without a balance; an unparseable one is a
// *RowError.
func (n *rowNormalizer) runningBalance(values map[string]string, fileRowNum int) error {
	n.hasBalance = false
	if n.cfg.Balance == nil || n.cfg.Balance.RunningCol == "" {
		return nil
	}
	col := n.cfg.Balance.RunningCol
	value := strings.TrimSpace(getMapCol(values, col))
	if value == "" {
		return nil
	}
	balance, err := parseAmountCell(value, n.decimal, n.cfg.Thousands, n.multiplier, n.cfg.StrictAmounts)
	if err != nil {
		return n.rowError(fileRowNum, col, value, err, fmt.Sprintf("parse running balance %q: %v", value, err))
	}
	if err := n.noteCell(col, value, balance, fileRowNum); err != nil {
		return err
	}
	n.balance, n.hasBalance = balance.minor, true
	return nil
}

// setStatement records the balances a bank statement file states. Of the
// opening balances the earliest dated one is used, and of the closing
// balances the latest, so a file of several statements or pages for one
// account spans them all; equal dates keep file order. A file covering more
// than one account keeps no balance, as its balances cannot be added up. A
// balance that parser.balance overrides is not read. One with more decimals
// than the multiplier can hold is a *StatementError under
// on_extra_precision: fail, and is otherwise rounded and noted.
func (t *balanceTally) setStatement(balances []statementBalance, accounts accountSet, cfg config.ParserCfg, format, source, file string) error {
	t.count.Statement = true
	for _, b := range balances {
		accounts.add(b.account)
	}
	t.count.Accounts = len(accounts)
	if len(accounts) > 1 {
		return nil
	}
	var opening, closing *statementBalance
	for i := range balances {
		b := &balances[i]
		if b.opening {
			if opening == nil || b.date != "" && opening.date != "" && b.date < opening.date {
				opening = b
			}
			continue
		}
		if closing == nil || b.date == "" || closing.date == "" || b.date >= closing.date {
			closing = b
		}
	}
	if cfg.Balance != nil && cfg.Balance.OpeningMinor != nil {
		opening = nil
	}
	if cfg.Balance != nil && cfg.Balance.ClosingMinor != nil {
		closing = nil
	}
	parse := func(b *statementBalance) (minor *int64, rounded string, err error) {
		if b == nil {
			return nil, "", nil
		}
		fail := func(reason, detail string) error {
			return &StatementError{Format: format, Source: source, File: file, Line: b.line, Reason: reason, Detail: detail}
		}
		cell, err := parseAmountCell(b.amount, ".", "", cfg.Multiplier, false)
		if err != nil {
			return nil, "", fail(StatementReasonMalformed, fmt.Sprintf("balance amount %q: %v", b.amount, err))
		}
		if cell.rounded {
			rounded = strings.TrimSpace(b.amount)
			if cfg.OnExtraPrecision == config.ExtraPrecisionFail {
				return nil, "", fail(StatementReasonExtraPrecision, "balance "+ExtraPrecisionReason(rounded, cfg.Multiplier))
			}
		}
		return &cell.minor, rounded, nil
	}
	var err error
	if t.count.StatementOpening, t.count.StatementOpeningValue, err = parse(opening); err != nil {
		return err
	}
	t.count.StatementClosing, t.count.StatementClosingValue, err = parse(closing)
	return err
}

// BalanceSummary combines the tallied count with the source's configured
// balances into the reported summary. Explicit balances win over those a
// bank statement file states, which win over running ones.
func (c BalanceCount) BalanceSummary(source string, cfg *config.BalanceCfg) BalanceSummary {
	s := BalanceSummary{
		Source:        source,
		Currency:      c.Currency,
		Rows:          c.Rows,
		MovementMinor: c.Movement,
	}
	if c.MixedCurrencies {
		s.Currency = ""
	}
	usedRunning := false
	switch {
	case cfg != nil && cfg.OpeningMinor != nil:
		s.OpeningMinor, s.OpeningFrom = new(*cfg.OpeningMinor), BalanceFromConfig
	case c.StatementOpening != nil:
		s.OpeningMinor, s.OpeningFrom = new(*c.StatementOpening), BalanceFromStatement
		s.OpeningRoundedFrom = c.StatementOpeningValue
	case c.HasRunning:
		s.OpeningMinor, s.OpeningFrom = new(c.RunningOpening), BalanceFromRunning
		usedRunning = true
	}
	switch {
	case cfg != nil && cfg.ClosingMinor != nil:
		s.ClosingMinor, s.ClosingFrom = new(*cfg.ClosingMinor), BalanceFromConfig
	case c.StatementClosing != nil:
		s.ClosingMinor, s.ClosingFrom = new(*c.StatementClosing), BalanceFromStatement
		s.ClosingRoundedFrom = c.StatementClosingValue
	case c.HasRunning:
		s.ClosingMinor, s.ClosingFrom = new(c.RunningClosing), BalanceFromRunning
		usedRunning = true
	}
	if usedRunning {
		s.RunningOrder = c.RunningOrder
	}
	if s.OpeningMinor != nil {
		if computed, ok := sumInt64(*s.OpeningMinor, s.MovementMinor); ok {
			s.ComputedClosingMinor = &computed
		}
	}
	switch {
	case c.Accounts > 1:
		s.Status, s.Reason = BalanceUnchecked, BalanceReasonMultipleAccounts
	case c.MixedCurrencies:
		s.Status, s.Reason = BalanceUnchecked, BalanceReasonMixedCurrencies
	case s.ComputedClosingMinor == nil:
		s.Status, s.Reason = BalanceUnchecked, BalanceReasonOpeningUnknown
	case s.ClosingMinor == nil:
		s.Status, s.Reason = BalanceUnchecked, BalanceReasonClosingUnknown
	default:
		diff, ok := sumInt64(*s.ClosingMinor, -*s.ComputedClosingMinor)
		if !ok {
			s.Status, s.Reason = BalanceUnchecked, BalanceReasonOpeningUnknown
			break
		}
		s.DifferenceMinor = &diff
		s.Status = BalanceMatch
		if diff != 0 {
			s.Status = BalanceDiff
		}
	}
	return s
}
