// Package inference builds deterministic reconify.yaml proposals from two files.
package inference

import (
	"context"
	"fmt"
	"math"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/reconifyhq/reconify/config"
	"github.com/reconifyhq/reconify/engine/parser"
	"github.com/reconifyhq/reconify/engine/profile"
	"github.com/reconifyhq/reconify/engine/sample"
	"github.com/reconifyhq/reconify/schemas"
)

const sampleLimit = profile.DefaultScanLimit

// sampleTarget is the number of successfully parsed rows confidence is
// normally judged on (Agent Protocol, config inference gates). A file read in
// full with fewer rows is judged on every row instead, with a small_sample
// warning.
const sampleTarget = 100

// aliases are compared after normalizeHeader, so accents, case, and
// punctuation do not matter ("Pièce" matches "piece", "N° pièce" matches
// "n piece").
var aliases = map[string][]string{
	"date": {
		"date", "posted", "created", "transaction date", "booking date", "value date",
		"date operation", "date ecriture", "ecriture date", "ecrituredate", "date comptable", "date valeur", "date de valeur",
	},
	"amount":    {"amount", "value", "total", "montant", "montant eur"},
	"reference": {"reference", "ref", "id", "transaction id", "piece", "n piece", "no piece", "num piece", "numero piece", "numero de piece", "piece ref", "pieceref"},
}

// debitHeaders and creditHeaders name the sides of a split-amount export when
// the header is not simply "debit"/"credit" (any header holding the token
// "debit" or "credit" also qualifies).
var (
	debitHeaders  = []string{"withdrawal", "withdrawals", "money out", "paid out"}
	creditHeaders = []string{"deposit", "deposits", "money in", "paid in"}
)

// identifierTokens mark columns that hold codes rather than money (account
// numbers, document numbers). Numeric codes parse as amounts, so these
// headers are penalized for the amount role.
var (
	identifierTokens     = []string{"id", "no", "n", "num", "numero", "number", "code", "ref", "reference", "piece", "journal"}
	identifierSubstrings = []string{"compte", "account", "acct", "iban"}
)

// Options adjusts how a proposal is written.
type Options struct {
	// PatternDir is the directory the proposed config will be saved in. When
	// set, each file_pattern is written relative to it, so the config keeps
	// working after the directory is moved. A file outside PatternDir is
	// written as an absolute path, because reconcile resolves relative
	// patterns only inside the config directory. When empty, each
	// file_pattern is the path exactly as given.
	PatternDir string
}

// Infer returns a proposal for exactly two input files.
func Infer(ctx context.Context, leftPath, rightPath string) (schemas.ConfigProposal, error) {
	proposal, _, err := InferWithOptions(ctx, leftPath, rightPath, Options{})
	return proposal, err
}

// InferWithConfig returns the proposal and the in-memory config that
// produced its YAML. Callers that execute the proposal can therefore use the
// same config representation without reparsing or reconstructing defaults.
func InferWithConfig(ctx context.Context, leftPath, rightPath string) (schemas.ConfigProposal, *config.Config, error) {
	return InferWithOptions(ctx, leftPath, rightPath, Options{})
}

// InferWithOptions is InferWithConfig with explicit Options.
func InferWithOptions(ctx context.Context, leftPath, rightPath string, opts Options) (schemas.ConfigProposal, *config.Config, error) {
	leftCandidates, err := draftCandidates(ctx, "left", leftPath, opts)
	if err != nil {
		return schemas.ConfigProposal{}, nil, err
	}
	rightCandidates, err := draftCandidates(ctx, "right", rightPath, opts)
	if err != nil {
		return schemas.ConfigProposal{}, nil, err
	}
	leftDraft, leftSheets, err := chooseSheet(ctx, leftCandidates, func(c *sourceDraft) map[string]float64 {
		overlap, _ := referenceOverlap(c, rightCandidates[0])
		return overlap
	})
	if err != nil {
		return schemas.ConfigProposal{}, nil, err
	}
	rightDraft, rightSheets, err := chooseSheet(ctx, rightCandidates, func(c *sourceDraft) map[string]float64 {
		_, overlap := referenceOverlap(leftDraft, c)
		return overlap
	})
	if err != nil {
		return schemas.ConfigProposal{}, nil, err
	}
	leftOverlap, rightOverlap := referenceOverlap(leftDraft, rightDraft)
	left, leftCfg, err := leftDraft.finish(ctx, leftOverlap)
	if err != nil {
		return schemas.ConfigProposal{}, nil, err
	}
	right, rightCfg, err := rightDraft.finish(ctx, rightOverlap)
	if err != nil {
		return schemas.ConfigProposal{}, nil, err
	}
	if err := chooseSplitSigns(ctx, leftDraft.path, &leftCfg, rightDraft.path, &rightCfg); err != nil {
		return schemas.ConfigProposal{}, nil, err
	}
	leftLayout, rightLayout, err := settleDateLayouts(ctx, leftDraft, rightDraft, leftCfg, rightCfg)
	if err != nil {
		return schemas.ConfigProposal{}, nil, err
	}
	var layoutWarnings []schemas.ProposalWarning
	var layoutReasons []string
	for _, side := range []struct {
		choice layoutChoice
		source *schemas.InferredSource
		cfg    *config.ParserCfg
	}{{leftLayout, &left, &leftCfg}, {rightLayout, &right, &rightCfg}} {
		warning, reason := side.choice.apply(side.source, side.cfg)
		if warning != nil {
			layoutWarnings = append(layoutWarnings, *warning)
		}
		if reason != "" {
			layoutReasons = append(layoutReasons, reason)
		}
	}
	cfg := &config.Config{Version: 1, Sources: map[string]config.Source{
		"left":  {FilePattern: left.File, Parser: leftCfg},
		"right": {FilePattern: right.File, Parser: rightCfg},
	}, Pairs: map[string]config.Pair{
		"left_to_right": {Left: "left", Right: "right", DateWindow: "1d", AmountToleranceMinor: 0, NameMode: "none"},
	}}
	yamlData, err := yaml.Marshal(cfg)
	if err != nil {
		return schemas.ConfigProposal{}, nil, fmt.Errorf("marshal proposal: %w", err)
	}
	proposal := schemas.ConfigProposal{Schema: schemas.ConfigProposalSchemaV1, Status: "ready", Sources: []schemas.InferredSource{left, right}, ProposedYAML: string(yamlData), Warnings: layoutWarnings}
	if len(layoutReasons) > 0 {
		proposal.Status = "needs_input"
		proposal.Reasons = append(proposal.Reasons, layoutReasons...)
	}
	for i, sheets := range [][]string{leftSheets, rightSheets} {
		if len(sheets) > 1 {
			proposal.Status = "needs_input"
			proposal.Sources[i].SheetCandidates = sheets
			proposal.Reasons = append(proposal.Reasons, sheetReason(proposal.Sources[i].Name, sheets))
		}
	}
	for _, source := range proposal.Sources {
		if source.Validation.ParseErrorCount > 0 {
			proposal.Status = "needs_input"
			proposal.Reasons = append(proposal.Reasons, fmt.Sprintf("%s has %d unparsable sampled rows", source.Name, source.Validation.ParseErrorCount))
		}
		switch v := source.Validation; {
		case v.SuccessfulRows >= sampleTarget:
			// The sample target is met; nothing to report.
		case smallFullSample(v.SuccessfulRows, v.Truncated):
			proposal.Warnings = append(proposal.Warnings, schemas.ProposalWarning{
				Code:           schemas.ProposalWarningSmallSample,
				Source:         source.Name,
				Message:        fmt.Sprintf("%s was read in full and has only %d successfully parsed rows (target %d); confidence was judged on every row", source.Name, v.SuccessfulRows, sampleTarget),
				SuccessfulRows: v.SuccessfulRows,
				TargetRows:     sampleTarget,
			})
		default:
			proposal.Status = "needs_input"
			proposal.Reasons = append(proposal.Reasons, fmt.Sprintf("%s has only %d successfully parsed sample rows (need %d)", source.Name, v.SuccessfulRows, sampleTarget))
		}
		for _, mapping := range source.Mappings {
			if !mapping.Ready {
				proposal.Status = "needs_input"
				proposal.Reasons = append(proposal.Reasons, fmt.Sprintf("%s %s mapping is not confident enough", source.Name, mapping.Role))
			}
		}
	}
	return proposal, cfg, nil
}

// sourceDraft holds one file's date and amount choice and its sampled
// column values. The reference is ranked later, once the other file's values
// are known, because a column whose values recur in the other file is
// evidence for the reference role whatever its header says.
type sourceDraft struct {
	name, path string
	pattern    string
	format     string
	// read carries the separator every raw read of the file uses. delimiter
	// is the parser.delimiter written into the proposal: empty when the file
	// extension already implies the detected separator.
	read      config.ParserCfg
	delimiter string
	// sheet is the worksheet of an xlsx source and multiSheet whether its
	// workbook has others, in which case the proposal names it. headerRow is
	// the detected header row (0 or 1 for the first row).
	sheet      string
	multiSheet bool
	headerRow  int
	// tables lists the workbook sheets whose profile looks like a
	// transaction table, in tab order.
	tables  []string
	columns []schemas.ColumnProfile
	stats   map[string]refStats
	date    schemas.InferredRole
	amount  schemas.InferredRole
	split   *splitCandidate
}

func draftSource(ctx context.Context, name, filePath string, opts Options) (*sourceDraft, error) {
	return draftSheet(ctx, name, filePath, "", opts)
}

// draftCandidates drafts a source once, or once per sheet that looks like a
// transaction table when an xlsx workbook has several sheets. The first
// candidate is the default: the first such sheet, or the first sheet when
// none qualifies.
func draftCandidates(ctx context.Context, name, filePath string, opts Options) ([]*sourceDraft, error) {
	first, err := draftSource(ctx, name, filePath, opts)
	if err != nil {
		return nil, err
	}
	if !first.multiSheet || len(first.tables) == 0 {
		return []*sourceDraft{first}, nil
	}
	drafts := make([]*sourceDraft, 0, len(first.tables))
	for _, sheet := range first.tables {
		if sheet == first.sheet {
			drafts = append(drafts, first)
			continue
		}
		d, err := draftSheet(ctx, name, filePath, sheet, opts)
		if err != nil {
			return nil, err
		}
		drafts = append(drafts, d)
	}
	return drafts, nil
}

// chooseSheet picks the candidate whose date, amount, and reference mappings
// are all ready, judged with the reference overlap overlapOf returns. When
// several are, the first is kept and every ready sheet is returned so the
// proposal can ask which one to use. When none is, the first candidate is
// kept and its mappings report what is missing.
func chooseSheet(ctx context.Context, candidates []*sourceDraft, overlapOf func(*sourceDraft) map[string]float64) (*sourceDraft, []string, error) {
	if len(candidates) == 1 {
		return candidates[0], nil, nil
	}
	var ready []*sourceDraft
	for _, c := range candidates {
		source, _, err := c.finish(ctx, overlapOf(c))
		if err != nil {
			return nil, nil, err
		}
		if allReady(source.Mappings) && source.Validation.ParseErrorCount == 0 {
			ready = append(ready, c)
		}
	}
	switch len(ready) {
	case 0:
		return candidates[0], nil, nil
	case 1:
		return ready[0], nil, nil
	}
	names := make([]string, len(ready))
	for i, d := range ready {
		names[i] = d.sheet
	}
	return ready[0], names, nil
}

func allReady(mappings []schemas.InferredRole) bool {
	for _, mapping := range mappings {
		if !mapping.Ready {
			return false
		}
	}
	return true
}

func sheetReason(source string, sheets []string) string {
	quoted := make([]string, len(sheets))
	for i, sheet := range sheets {
		quoted[i] = fmt.Sprintf("%q", sheet)
	}
	return fmt.Sprintf("%s workbook has %d sheets that each hold transactions (%s); set parser.sheet to the one to reconcile", source, len(sheets), strings.Join(quoted, ", "))
}

// draftSheet drafts filePath read from sheet ("" for the default sheet).
func draftSheet(ctx context.Context, name, filePath, sheet string, opts Options) (*sourceDraft, error) {
	absPath, err := filepath.Abs(filePath)
	if err != nil {
		return nil, fmt.Errorf("resolve %q: %w", filePath, err)
	}
	pattern, err := filePattern(filePath, absPath, opts.PatternDir)
	if err != nil {
		return nil, err
	}
	p, err := profile.Inspect(ctx, absPath, config.ParserCfg{Sheet: sheet}, profile.Options{SampleValues: 0})
	if err != nil {
		return nil, err
	}
	if len(p.Columns) == 0 {
		return nil, fmt.Errorf("%q has no columns", filePath)
	}
	read, delimiter := delimiterChoice(absPath, p)
	read.Sheet, read.HeaderRow = p.Sheet, p.HeaderRow
	stats, err := collectReferenceStats(ctx, absPath, read)
	if err != nil {
		return nil, err
	}
	d := &sourceDraft{name: name, path: absPath, pattern: pattern, format: p.Format, columns: p.Columns, stats: stats, read: read, delimiter: delimiter,
		sheet: p.Sheet, multiSheet: len(p.Sheets) > 1, headerRow: p.HeaderRow}
	for _, s := range p.Sheets {
		if s.Layout == profile.LayoutTable {
			d.tables = append(d.tables, s.Name)
		}
	}
	if config.IsStatementType(p.Format) {
		// A bank statement's fields are fixed by its format.
		d.date = fixedRole("date", config.StatementFieldDate, p.Format)
		d.amount = fixedRole("amount", config.StatementFieldAmount, p.Format)
		return d, nil
	}
	d.date = rankTyped("date", p.Columns)
	d.amount = rankAmount(p.Columns)
	split, err := detectSplit(ctx, absPath, read, p.Columns)
	if err != nil {
		return nil, err
	}
	if split != nil && split.confidence >= bestSingleAmount(d.amount, split).Confidence {
		d.split = split
	}
	return d, nil
}

// delimiterChoice returns the raw-read config for a profiled file and the
// parser.delimiter to propose. The profile reports the detected separator
// (absent for comma). The proposal names it unless the file extension already
// implies it (comma for .csv, tab for .tsv), so comma CSV proposals are
// unchanged; .txt files, whose separator is otherwise re-detected on every
// run, always get it.
func delimiterChoice(path string, p schemas.Profile) (read config.ParserCfg, delimiter string) {
	if p.Format != "csv" {
		return config.ParserCfg{}, ""
	}
	detected := ","
	if p.Delimiter != "" {
		detected = p.Delimiter
	}
	read = config.ParserCfg{Delimiter: detected}
	if def, ok := parser.DefaultDelimiter(path); ok && string(def) == detected {
		return read, ""
	}
	return read, detected
}

// valueColumns lists the columns already mapped to date or money. Their
// values legitimately recur in the other file (the same amounts and dates are
// what reconciliation matches on), so they are never reference candidates.
func (d *sourceDraft) valueColumns() []string {
	if d.split != nil {
		return []string{d.date.Column, d.split.debit, d.split.credit}
	}
	return []string{d.date.Column, d.amount.Column}
}

// finish ranks the reference with the cross-file overlap evidence, builds the
// parser config, and validates it on the sample.
func (d *sourceDraft) finish(ctx context.Context, overlap map[string]float64) (schemas.InferredSource, config.ParserCfg, error) {
	if config.IsStatementType(d.format) {
		return d.finishStatement(ctx)
	}
	reference := rankReference(d.columns, d.stats, overlap)
	cfg := config.ParserCfg{Type: "auto", Delimiter: d.delimiter, HeaderRow: d.headerRow, DateCol: d.date.Column, DateLayout: dateLayout(d.columns, d.date.Column), Multiplier: 100, RefCol: reference.Column}
	if d.multiSheet {
		cfg.Sheet = d.sheet
	}
	amountRoles := []schemas.InferredRole{d.amount}
	var currency string
	if d.split != nil {
		currency = d.split.format.Currency
		cfg.DebitCol, cfg.CreditCol = d.split.debit, d.split.credit
		cfg.Decimal, cfg.Thousands = d.split.format.Decimal, d.split.format.Thousands
		amountRoles = d.split.roles(d.amount)
	} else {
		cfg.AmountCol = d.amount.Column
		if format := amountFormat(d.columns, d.amount.Column); format != nil {
			cfg.Decimal, cfg.Thousands = format.Decimal, format.Thousands
			currency = format.Currency
		}
	}
	validation, err := sample.Validate(ctx, d.path, cfg, sampleLimit)
	if err != nil {
		return schemas.InferredSource{}, config.ParserCfg{}, err
	}
	mappings := make([]schemas.InferredRole, 0, 4)
	mappings = append(mappings, d.date)
	mappings = append(mappings, amountRoles...)
	mappings = append(mappings, reference)
	for i := range mappings {
		mappings[i] = setReadiness(mappings[i], validation.SuccessfulRows, len(validation.Errors), validation.Truncated)
	}
	return schemas.InferredSource{Name: d.name, File: d.pattern, Format: d.format, Sheet: cfg.Sheet, HeaderRow: cfg.HeaderRow, Validation: schemas.InferenceValidation{RowsScanned: validation.RowsScanned, SuccessfulRows: validation.SuccessfulRows, ParseErrorCount: len(validation.Errors), Truncated: validation.Truncated}, Mappings: mappings, Currency: currency}, cfg, nil
}

// fixedRole is a mapping a bank statement format fixes: certain, and
// unrivalled.
func fixedRole(role, column, format string) schemas.InferredRole {
	return schemas.InferredRole{
		Role: role, Column: column, Confidence: 1, Lead: 1,
		Alternatives: []schemas.MappingCandidate{{Column: column, Confidence: 1}},
		Reasons:      []string{fmt.Sprintf("fixed by the %s statement format", format)},
	}
}

// finishStatement proposes a bank statement source: its type alone, since
// the format fixes the date, amount, currency, reference, and counterparty
// fields. The fixed mappings are still checked on the sample so a statement
// whose entries do not parse is not reported ready.
func (d *sourceDraft) finishStatement(ctx context.Context) (schemas.InferredSource, config.ParserCfg, error) {
	cfg := config.ParserCfg{Type: d.format, Multiplier: 100}
	validation, err := sample.Validate(ctx, d.path, cfg.WithStatementDefaults(), sampleLimit)
	if err != nil {
		return schemas.InferredSource{}, config.ParserCfg{}, err
	}
	mappings := []schemas.InferredRole{d.date, d.amount, fixedRole("reference", config.StatementFieldReference, d.format)}
	for i := range mappings {
		mappings[i] = setReadiness(mappings[i], validation.SuccessfulRows, len(validation.Errors), validation.Truncated)
	}
	return schemas.InferredSource{Name: d.name, File: d.pattern, Format: d.format, Validation: schemas.InferenceValidation{RowsScanned: validation.RowsScanned, SuccessfulRows: validation.SuccessfulRows, ParseErrorCount: len(validation.Errors), Truncated: validation.Truncated}, Mappings: mappings}, cfg, nil
}

// rankAmount ranks single amount columns. Identifier-like headers (account
// numbers, document numbers) are halved so a numeric code never wins on type
// alone: "Compte" holding 512000 parses as an amount but is not one.
func rankAmount(columns []schemas.ColumnProfile) schemas.InferredRole {
	candidates := make([]schemas.MappingCandidate, 0, len(columns))
	for _, col := range columns {
		confidence := candidateConfidence(col, "amount") * 0.9
		if isAlias("amount", col.Name) {
			confidence += 0.1
		} else if isIdentifierHeader(col.Name) {
			confidence *= 0.5
		}
		candidates = append(candidates, schemas.MappingCandidate{Column: col.Name, Confidence: round(confidence)})
	}
	return buildRole("amount", candidates)
}

// splitCandidate is a detected debit/credit column pair.
type splitCandidate struct {
	debit, credit string
	format        schemas.AmountFormat
	confidence    float64
}

// bestSingleAmount returns the strongest single-column amount candidate that
// is not one of the split pair's own columns.
func bestSingleAmount(amount schemas.InferredRole, split *splitCandidate) schemas.MappingCandidate {
	for _, candidate := range amount.Alternatives {
		if sameHeader(candidate.Column, split.debit) || sameHeader(candidate.Column, split.credit) {
			continue
		}
		return candidate
	}
	return schemas.MappingCandidate{}
}

// roles reports the pair as "debit" and "credit" mappings. Their lead is the
// margin over the best single amount column, so a file that also has a
// confident "Amount" column stays ambiguous instead of silently choosing.
func (s *splitCandidate) roles(amount schemas.InferredRole) []schemas.InferredRole {
	runnerUp := bestSingleAmount(amount, s)
	alternatives := make([]schemas.MappingCandidate, 0, len(amount.Alternatives))
	for _, candidate := range amount.Alternatives {
		if sameHeader(candidate.Column, s.debit) || sameHeader(candidate.Column, s.credit) {
			continue
		}
		alternatives = append(alternatives, candidate)
	}
	role := func(name, column string) schemas.InferredRole {
		alts := append([]schemas.MappingCandidate{{Column: column, Confidence: s.confidence}}, alternatives...)
		return schemas.InferredRole{Role: name, Column: column, Confidence: s.confidence, Lead: round(s.confidence - runnerUp.Confidence), Alternatives: alts}
	}
	return []schemas.InferredRole{role("debit", s.debit), role("credit", s.credit)}
}

// detectSplit looks for one debit-side and one credit-side column, both
// amount-typed, and measures how often a sampled row fills exactly one side.
// Confidence mirrors rankTyped: 0.9 for the weaker of type and complementarity
// evidence, plus 0.1 because both headers name their side.
func detectSplit(ctx context.Context, path string, read config.ParserCfg, columns []schemas.ColumnProfile) (*splitCandidate, error) {
	debit := bestSide(columns, isDebitHeader)
	credit := bestSide(columns, isCreditHeader)
	if debit == nil || credit == nil || sameHeader(debit.Name, credit.Name) {
		return nil, nil
	}
	format := debit.AmountFormat
	if format == nil {
		format = credit.AmountFormat
	}
	if format == nil {
		return nil, nil
	}
	typeConf := math.Min(candidateConfidence(*debit, "amount"), candidateConfidence(*credit, "amount"))
	rows, oneSided := 0, 0
	_, _, err := parser.RawRowsEach(ctx, path, read, sampleLimit, func(row map[string]string, _ int) error {
		rows++
		if _, err := parser.ParseSplitAmount(rowValue(row, debit.Name), rowValue(row, credit.Name), config.AmountSignDebitPositive, format.Decimal, format.Thousands, 100); err == nil {
			oneSided++
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if rows == 0 {
		return nil, nil
	}
	complement := float64(oneSided) / float64(rows)
	return &splitCandidate{
		debit: debit.Name, credit: credit.Name, format: *format,
		confidence: round(0.9*math.Min(typeConf, complement) + 0.1),
	}, nil
}

// bestSide returns the most amount-like column whose header names one side.
func bestSide(columns []schemas.ColumnProfile, match func(string) bool) *schemas.ColumnProfile {
	var best *schemas.ColumnProfile
	bestConf := 0.5
	for i := range columns {
		if !match(columns[i].Name) {
			continue
		}
		if conf := candidateConfidence(columns[i], "amount"); conf >= bestConf {
			if best == nil || conf > bestConf {
				best, bestConf = &columns[i], conf
			}
		}
	}
	return best
}

func isDebitHeader(header string) bool {
	return hasToken(header, "debit") || matchesAny(header, debitHeaders)
}

func isCreditHeader(header string) bool {
	return hasToken(header, "credit") || matchesAny(header, creditHeaders)
}

func isIdentifierHeader(header string) bool {
	normalized := normalizeHeader(header)
	for _, sub := range identifierSubstrings {
		if strings.Contains(normalized, sub) {
			return true
		}
	}
	for _, token := range identifierTokens {
		if hasToken(header, token) {
			return true
		}
	}
	return false
}

// chooseSplitSigns picks the sign convention of each split-amount source so
// its signed amounts agree with the other file. A ledger's debit on the bank
// account is a bank statement's credit, so the right convention depends on
// the counterpart: the sign that yields more equal amounts in the two samples
// wins, and ties keep the debit_positive default. When both sides are split,
// the left keeps the default and only the right is oriented.
func chooseSplitSigns(ctx context.Context, leftPath string, left *config.ParserCfg, rightPath string, right *config.ParserCfg) error {
	if !left.SplitAmount() && !right.SplitAmount() {
		return nil
	}
	leftAmounts, err := sampleAmounts(ctx, leftPath, *left)
	if err != nil {
		return err
	}
	rightAmounts, err := sampleAmounts(ctx, rightPath, *right)
	if err != nil {
		return err
	}
	if left.SplitAmount() && !right.SplitAmount() && overlap(leftAmounts, rightAmounts, -1) > overlap(leftAmounts, rightAmounts, 1) {
		left.Sign = config.AmountSignCreditPositive
	}
	if right.SplitAmount() && overlap(leftAmounts, rightAmounts, -1) > overlap(leftAmounts, rightAmounts, 1) {
		right.Sign = config.AmountSignCreditPositive
	}
	return nil
}

// sampleAmounts returns the multiset of parsed sample amounts under cfg.
func sampleAmounts(ctx context.Context, path string, cfg config.ParserCfg) (map[int64]int, error) {
	decimal := cfg.Decimal
	if decimal == "" {
		decimal = "."
	}
	amounts := map[int64]int{}
	read := config.ParserCfg{Type: cfg.Type, Delimiter: cfg.Delimiter, Sheet: cfg.Sheet, HeaderRow: cfg.HeaderRow}
	_, _, err := parser.RawRowsEach(ctx, path, read, sampleLimit, func(row map[string]string, _ int) error {
		var amount int64
		var parseErr error
		if cfg.SplitAmount() {
			amount, parseErr = parser.ParseSplitAmount(rowValue(row, cfg.DebitCol), rowValue(row, cfg.CreditCol), cfg.ResolvedSign(), decimal, cfg.Thousands, cfg.Multiplier)
		} else {
			amount, parseErr = parser.ParseAmount(rowValue(row, cfg.AmountCol), decimal, cfg.Thousands, cfg.Multiplier)
		}
		if parseErr == nil && amount != 0 && amount != math.MinInt64 {
			amounts[amount]++
		}
		return nil
	})
	return amounts, err
}

// overlap counts amounts present in both multisets after multiplying the
// right side by sign.
func overlap(left, right map[int64]int, sign int64) int {
	total := 0
	for amount, n := range left {
		if m := right[amount*sign]; m > 0 {
			total += min(n, m)
		}
	}
	return total
}

func rowValue(row map[string]string, column string) string {
	for key, value := range row {
		if sameHeader(key, column) {
			return value
		}
	}
	return ""
}

// refStats describes one column's sampled values. values holds the distinct
// values under overlapKey, for comparing against the other file.
type refStats struct {
	nonEmpty, distinct, rows int
	values                   map[string]struct{}
}

func collectReferenceStats(ctx context.Context, path string, read config.ParserCfg) (map[string]refStats, error) {
	values := map[string]map[string]struct{}{}
	keys := map[string]map[string]struct{}{}
	nonEmpty := map[string]int{}
	rows := 0
	_, _, err := parser.RawRowsEach(ctx, path, read, sampleLimit, func(row map[string]string, _ int) error {
		rows++
		for column, raw := range row {
			key := statsKey(column)
			if strings.TrimSpace(raw) == "" {
				continue
			}
			nonEmpty[key]++
			if values[key] == nil {
				values[key] = map[string]struct{}{}
				keys[key] = map[string]struct{}{}
			}
			values[key][raw] = struct{}{}
			keys[key][overlapKey(raw)] = struct{}{}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	result := map[string]refStats{}
	for key, count := range nonEmpty {
		result[key] = refStats{nonEmpty: count, distinct: len(values[key]), rows: rows, values: keys[key]}
	}
	return result, nil
}

func statsKey(column string) string { return strings.ToLower(strings.TrimSpace(column)) }

// overlapKey compares reference values across files: exports disagree on
// surrounding whitespace and letter case more often than on the reference.
func overlapKey(raw string) string { return strings.ToUpper(strings.TrimSpace(raw)) }

// referenceOverlap scores every candidate column of each file by how well its
// values identify rows of the other file: the number of its distinct values
// also present in some candidate column of the other file, divided by its
// non-empty rows. A ledger "Pièce" whose every value is a bank "Reference"
// scores 1. Dividing by rows rather than distinct values keeps low-cardinality
// columns that trivially agree ("Devise" = EUR in both files) near 0. Columns
// mapped to date or money are skipped on both sides.
func referenceOverlap(left, right *sourceDraft) (map[string]float64, map[string]float64) {
	leftCandidates := referenceCandidates(left)
	rightCandidates := referenceCandidates(right)
	leftScores := map[string]float64{}
	rightScores := map[string]float64{}
	for _, l := range leftCandidates {
		for _, r := range rightCandidates {
			shared := sharedValues(l.values, r.values)
			if shared == 0 {
				continue
			}
			leftScores[l.key] = math.Max(leftScores[l.key], float64(shared)/float64(l.nonEmpty))
			rightScores[r.key] = math.Max(rightScores[r.key], float64(shared)/float64(r.nonEmpty))
		}
	}
	return leftScores, rightScores
}

type overlapCandidate struct {
	key string
	refStats
}

func referenceCandidates(d *sourceDraft) []overlapCandidate {
	skip := map[string]bool{}
	for _, column := range d.valueColumns() {
		skip[statsKey(column)] = true
	}
	candidates := make([]overlapCandidate, 0, len(d.columns))
	for _, col := range d.columns {
		key := statsKey(col.Name)
		if s, ok := d.stats[key]; ok && !skip[key] && s.nonEmpty > 0 {
			candidates = append(candidates, overlapCandidate{key: key, refStats: s})
		}
	}
	return candidates
}

func sharedValues(a, b map[string]struct{}) int {
	if len(b) < len(a) {
		a, b = b, a
	}
	shared := 0
	for value := range a {
		if _, ok := b[value]; ok {
			shared++
		}
	}
	return shared
}

func rankTyped(role string, columns []schemas.ColumnProfile) schemas.InferredRole {
	candidates := make([]schemas.MappingCandidate, 0, len(columns))
	for _, col := range columns {
		confidence := candidateConfidence(col, role) * 0.9
		if isAlias(role, col.Name) {
			confidence += 0.1
		}
		candidates = append(candidates, schemas.MappingCandidate{Column: col.Name, Confidence: round(confidence)})
	}
	return buildRole(role, candidates)
}

// rankReference scores each column from coverage (0.2), uniqueness (0.1),
// and the stronger of two kinds of identity evidence (0.7): a reference
// header alias, or its values recurring in the other file (overlap, 0 to 1).
// Either alone can make a fully populated unique column ready.
func rankReference(columns []schemas.ColumnProfile, stats map[string]refStats, overlap map[string]float64) schemas.InferredRole {
	candidates := make([]schemas.MappingCandidate, 0, len(columns))
	for _, col := range columns {
		key := statsKey(col.Name)
		s := stats[key]
		coverage, unique := 0.0, 0.0
		if s.rows > 0 {
			coverage = float64(s.nonEmpty) / float64(s.rows)
		}
		if s.nonEmpty > 0 {
			unique = float64(s.distinct) / float64(s.nonEmpty)
		}
		evidence := overlap[key]
		if isAlias("reference", col.Name) {
			evidence = 1
		}
		confidence := 0.2*coverage + 0.1*unique + 0.7*evidence
		candidates = append(candidates, schemas.MappingCandidate{Column: col.Name, Confidence: round(confidence)})
	}
	return buildRole("reference", candidates)
}

func buildRole(role string, candidates []schemas.MappingCandidate) schemas.InferredRole {
	sort.SliceStable(candidates, func(i, j int) bool { return candidates[i].Confidence > candidates[j].Confidence })
	selected := candidates[0]
	lead := selected.Confidence
	if len(candidates) > 1 {
		lead = round(selected.Confidence - candidates[1].Confidence)
	}
	return schemas.InferredRole{Role: role, Column: selected.Column, Confidence: selected.Confidence, Lead: lead, Alternatives: candidates}
}

// setReadiness applies the confidence gates. Confidence is judged on at least
// sampleTarget rows, or on every row of a file that was read in full.
func setReadiness(role schemas.InferredRole, successful, parseErrors int, truncated bool) schemas.InferredRole {
	enoughRows := successful >= sampleTarget || smallFullSample(successful, truncated)
	role.Ready = role.Confidence >= 0.9 && role.Lead >= 0.1 && enoughRows && parseErrors == 0
	if role.Confidence < 0.9 {
		role.Reasons = append(role.Reasons, "confidence is below 0.90")
	}
	if role.Lead < 0.1 {
		role.Reasons = append(role.Reasons, "confidence lead is below 0.10")
	}
	if !enoughRows {
		role.Reasons = append(role.Reasons, fmt.Sprintf("fewer than %d successfully parsed sample rows", sampleTarget))
	}
	if parseErrors > 0 {
		role.Reasons = append(role.Reasons, "sample contains unparsable rows")
	}
	return role
}

// smallFullSample reports a file read in full whose every row was judged but
// that has fewer than sampleTarget successfully parsed rows. A truncated scan
// stopped before the end of the file, so its rows are not the whole file and
// the sample target still applies.
func smallFullSample(successful int, truncated bool) bool {
	return !truncated && successful > 0 && successful < sampleTarget
}

// filePattern returns the file_pattern for one input. Without a pattern
// directory it is the path as given (cleaned, with forward slashes when
// relative), so a config saved next to the inputs runs anywhere. With one, it
// is the path relative to that directory, or absolute when the file lies
// outside it.
func filePattern(given, absPath, patternDir string) (string, error) {
	if patternDir == "" {
		if filepath.IsAbs(given) {
			return filepath.Clean(given), nil
		}
		return filepath.ToSlash(filepath.Clean(given)), nil
	}
	absDir, err := filepath.Abs(patternDir)
	if err != nil {
		return "", fmt.Errorf("resolve %q: %w", patternDir, err)
	}
	if rel, ok := relativeInside(absDir, absPath); ok {
		return rel, nil
	}
	// The same directory may be reached through a symlink (/tmp and
	// /private/tmp on macOS); compare the resolved paths too.
	if realDir, err := filepath.EvalSymlinks(absDir); err == nil {
		if realPath, err := filepath.EvalSymlinks(absPath); err == nil {
			if rel, ok := relativeInside(realDir, realPath); ok {
				return rel, nil
			}
		}
	}
	return absPath, nil
}

func relativeInside(dir, path string) (string, bool) {
	rel, err := filepath.Rel(dir, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

func candidateConfidence(column schemas.ColumnProfile, typ string) float64 {
	for _, candidate := range column.Candidates {
		if candidate.Type == typ {
			return candidate.Confidence
		}
	}
	return 0
}
func isAlias(role, column string) bool {
	return matchesAny(column, aliases[role])
}

func matchesAny(header string, candidates []string) bool {
	normalized := normalizeHeader(header)
	for _, candidate := range candidates {
		if normalized == normalizeHeader(candidate) {
			return true
		}
	}
	return false
}

func hasToken(header, token string) bool {
	for _, t := range strings.Fields(normalizeHeader(header)) {
		if t == token {
			return true
		}
	}
	return false
}

func sameHeader(a, b string) bool {
	return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b))
}

// accentFolds maps the accented letters common in French and other Latin
// headers to their base letter.
var accentFolds = strings.NewReplacer(
	"à", "a", "â", "a", "ä", "a", "á", "a",
	"ç", "c",
	"é", "e", "è", "e", "ê", "e", "ë", "e",
	"î", "i", "ï", "i", "í", "i",
	"ô", "o", "ö", "o", "ó", "o",
	"ù", "u", "û", "u", "ü", "u", "ú", "u",
)

// normalizeHeader lowercases a header, folds accents, and turns every run of
// non-alphanumeric characters (spaces, underscores, "°", ".") into a single
// space: "N° Pièce" becomes "n piece", "transaction_id" becomes
// "transaction id".
func normalizeHeader(header string) string {
	folded := accentFolds.Replace(strings.ToLower(strings.TrimSpace(header)))
	var b strings.Builder
	space := false
	for _, r := range folded {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			if space && b.Len() > 0 {
				b.WriteByte(' ')
			}
			space = false
			b.WriteRune(r)
			continue
		}
		space = true
	}
	return b.String()
}
func dateLayout(columns []schemas.ColumnProfile, name string) string {
	for _, col := range columns {
		if col.Name == name && col.DateLayout != "" {
			return col.DateLayout
		}
	}
	return "2006-01-02"
}
func amountFormat(columns []schemas.ColumnProfile, name string) *schemas.AmountFormat {
	for _, col := range columns {
		if col.Name == name {
			return col.AmountFormat
		}
	}
	return nil
}
func round(value float64) float64 { return math.Round(value*100) / 100 }
