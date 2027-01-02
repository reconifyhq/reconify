package cli

import (
	"errors"
	"fmt"

	"github.com/reconifyhq/reconify/engine/parser"
)

// diagnosticCodeInputMixedCurrency marks a source amount column that carries
// more than one currency symbol or code. It reuses exit code 2 like every
// other input failure; the Agent Protocol freezes exit codes at 0-4.
const diagnosticCodeInputMixedCurrency = "INPUT_MIXED_CURRENCY"

// mixedCurrencyErr converts a *parser.MixedCurrencyError anywhere in err's
// chain into the INPUT_MIXED_CURRENCY diagnostic. It returns nil when err
// carries none.
func mixedCurrencyErr(err error) *Error {
	var mixed *parser.MixedCurrencyError
	if !errors.As(err, &mixed) {
		return nil
	}
	hint := "One amount column mixes currencies. Split the file by currency, or add a currency column and map it with `currency_col`. Set `parser.strict_amounts: true` to reject symbols in amounts instead."
	if symbol := mixed.SharedSymbol(); symbol != "" {
		hint = fmt.Sprintf("Several currencies are written %q. If the whole file is in one of them, state it with `parser.currency`. ", symbol) + hint
	}
	return newCLIError(ErrCodeConfig, "config_error", mixed.Error(),
		diagnosticCodeInputMixedCurrency, diagnosticCategoryInput, hint,
		map[string]any{
			"source":    mixed.Source,
			"file":      mixed.File,
			"column":    mixed.Column,
			"row":       mixed.Row,
			"first":     mixed.First,
			"first_row": mixed.FirstRow,
			"found":     mixed.Found,
		})
}

// inputDataErr returns the structured diagnostic for a parser error that is a
// known input problem (a limit breach, mixed currencies, an unreadable bank
// statement, or a row that failed to parse), or nil.
func inputDataErr(err error) *Error {
	if limitErr := inputLimitErr(err); limitErr != nil {
		return limitErr
	}
	if mixed := mixedCurrencyErr(err); mixed != nil {
		return mixed
	}
	if stmt := statementErr(err); stmt != nil {
		return stmt
	}
	return rowParseErr(err)
}
