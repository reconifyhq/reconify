package cli

import (
	"errors"

	"github.com/reconifyhq/reconify/engine/parser"
)

// diagnosticCodeInputStatementInvalid marks a bank statement file (ofx,
// camt053, mt940) that cannot be read as a whole: malformed, hostile (a
// DOCTYPE or entity declaration), nested too deep, in an unsupported
// charset, or not a statement of its format. It is an input problem, so it
// shares exit code 2 with the other input diagnostics.
const diagnosticCodeInputStatementInvalid = "INPUT_STATEMENT_INVALID"

// statementErr converts a *parser.StatementError anywhere in err's chain
// into the INPUT_STATEMENT_INVALID diagnostic. It returns nil when err
// carries none.
func statementErr(err error) *Error {
	var stmtErr *parser.StatementError
	if !errors.As(err, &stmtErr) {
		return nil
	}
	source := stmtErr.Source
	if source == "" {
		source = stmtErr.File
	}
	details := map[string]any{
		"format": stmtErr.Format,
		"source": source,
		"file":   stmtErr.File,
		"reason": stmtErr.Reason,
		"detail": stmtErr.Detail,
	}
	if stmtErr.Line > 0 {
		details["line"] = stmtErr.Line
	}
	return newCLIError(ErrCodeConfig, "config_error", stmtErr.Error(),
		diagnosticCodeInputStatementInvalid, diagnosticCategoryInput,
		statementSuggestion(stmtErr), details)
}

func statementSuggestion(e *parser.StatementError) string {
	switch e.Reason {
	case parser.StatementReasonDoctypeForbidden:
		return "Bank statements never need a DOCTYPE or entity declarations; the file was refused to rule out entity expansion. Export the statement again from the bank, or remove the declaration if you trust the file."
	case parser.StatementReasonUnsupportedDocument:
		return "Check that the file is a statement of the configured parser.type: ofx for OFX/QFX, camt053 for an ISO 20022 camt.053 Document, mt940 for SWIFT MT940."
	case parser.StatementReasonCharsetUnsupported:
		return "Convert the file to UTF-8, ISO-8859-1, or Windows-1252."
	case parser.StatementReasonExtraPrecision:
		return "Raise parser.multiplier so it holds every decimal, on every source of the pair, state the balance with parser.balance.opening_minor or closing_minor, or set parser.on_extra_precision: round to round it and report it."
	default:
		return "The file is not a well-formed statement; export it again from the bank. details.line points at the problem."
	}
}
