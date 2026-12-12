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

// Infer returns a proposal for exactly two input files.
func Infer(ctx context.Context, leftPath, rightPath string) (schemas.ConfigProposal, error) {
	proposal, _, err := InferWithConfig(ctx, leftPath, rightPath)
	return proposal, err
}

// InferWithConfig returns the proposal and the in-memory config that
// produced its YAML. Callers that execute the proposal can therefore use the
// same config representation without reparsing or reconstructing defaults.
func InferWithConfig(ctx context.Context, leftPath, rightPath string) (schemas.ConfigProposal, *config.Config, error) {
	left, leftCfg, err := inferSource(ctx, "left", leftPath)
	if err != nil {
		return schemas.ConfigProposal{}, nil, err
	}
	right, rightCfg, err := inferSource(ctx, "right", rightPath)
	if err != nil {
		return schemas.ConfigProposal{}, nil, err
	}
	if err := chooseSplitSigns(ctx, left.File, &leftCfg, right.File, &rightCfg); err != nil {
		return schemas.ConfigProposal{}, nil, err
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
	proposal := schemas.ConfigProposal{Schema: schemas.ConfigProposalSchemaV1, Status: "ready", Sources: []schemas.InferredSource{left, right}, ProposedYAML: string(yamlData)}
	for _, source := range proposal.Sources {
		if source.Validation.ParseErrorCount > 0 {
			proposal.Status = "needs_input"
			proposal.Reasons = append(proposal.Reasons, fmt.Sprintf("%s has %d unparsable sampled rows", source.Name, source.Validation.ParseErrorCount))
		}
		if source.Validation.SuccessfulRows < 100 {
			proposal.Status = "needs_input"
			proposal.Reasons = append(proposal.Reasons, fmt.Sprintf("%s has only %d successfully parsed sample rows (need 100)", source.Name, source.Validation.SuccessfulRows))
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

func inferSource(ctx context.Context, name, filePath string) (schemas.InferredSource, config.ParserCfg, error) {
	absPath, err := filepath.Abs(filePath)
	if err != nil {
		return schemas.InferredSource{}, config.ParserCfg{}, fmt.Errorf("resolve %q: %w", filePath, err)
	}
	p, err := profile.Inspect(ctx, absPath, config.ParserCfg{}, profile.Options{SampleValues: 0})
	if err != nil {
		return schemas.InferredSource{}, config.ParserCfg{}, err
	}
	if len(p.Columns) == 0 {
		return schemas.InferredSource{}, config.ParserCfg{}, fmt.Errorf("%q has no columns", filePath)
	}
	refStats, err := collectReferenceStats(ctx, absPath)
	if err != nil {
		return schemas.InferredSource{}, config.ParserCfg{}, err
	}
	date := rankTyped("date", p.Columns)
	amount := rankAmount(p.Columns)
	reference := rankReference(p.Columns, refStats)
	cfg := config.ParserCfg{Type: "auto", DateCol: date.Column, DateLayout: dateLayout(p.Columns, date.Column), Multiplier: 100, RefCol: reference.Column}
	amountRoles := []schemas.InferredRole{amount}
	split, err := detectSplit(ctx, absPath, p.Columns)
	if err != nil {
		return schemas.InferredSource{}, config.ParserCfg{}, err
	}
	if split != nil && split.confidence >= bestSingleAmount(amount, split).Confidence {
		cfg.DebitCol, cfg.CreditCol = split.debit, split.credit
		cfg.Decimal, cfg.Thousands = split.format.Decimal, split.format.Thousands
		amountRoles = split.roles(amount)
	} else {
		cfg.AmountCol = amount.Column
		if format := amountFormat(p.Columns, amount.Column); format != nil {
			cfg.Decimal, cfg.Thousands = format.Decimal, format.Thousands
		}
	}
	validation, err := sample.Validate(ctx, absPath, cfg, sampleLimit)
	if err != nil {
		return schemas.InferredSource{}, config.ParserCfg{}, err
	}
	mappings := make([]schemas.InferredRole, 0, 4)
	mappings = append(mappings, date)
	mappings = append(mappings, amountRoles...)
	mappings = append(mappings, reference)
	for i := range mappings {
		mappings[i] = setReadiness(mappings[i], validation.SuccessfulRows, len(validation.Errors))
	}
	return schemas.InferredSource{Name: name, File: absPath, Format: p.Format, Validation: schemas.InferenceValidation{RowsScanned: validation.RowsScanned, SuccessfulRows: validation.SuccessfulRows, ParseErrorCount: len(validation.Errors), Truncated: validation.Truncated}, Mappings: mappings}, cfg, nil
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
func detectSplit(ctx context.Context, path string, columns []schemas.ColumnProfile) (*splitCandidate, error) {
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
	_, _, err := parser.RawRowsEach(ctx, path, config.ParserCfg{}, sampleLimit, func(row map[string]string, _ int) error {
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
	_, _, err := parser.RawRowsEach(ctx, path, config.ParserCfg{}, sampleLimit, func(row map[string]string, _ int) error {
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

type refStats struct{ nonEmpty, distinct, rows int }

func collectReferenceStats(ctx context.Context, path string) (map[string]refStats, error) {
	values := map[string]map[string]struct{}{}
	nonEmpty := map[string]int{}
	rows := 0
	_, _, err := parser.RawRowsEach(ctx, path, config.ParserCfg{}, sampleLimit, func(row map[string]string, _ int) error {
		rows++
		for column, raw := range row {
			key := strings.ToLower(strings.TrimSpace(column))
			if strings.TrimSpace(raw) == "" {
				continue
			}
			nonEmpty[key]++
			if values[key] == nil {
				values[key] = map[string]struct{}{}
			}
			values[key][raw] = struct{}{}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	result := map[string]refStats{}
	for key, count := range nonEmpty {
		result[key] = refStats{nonEmpty: count, distinct: len(values[key]), rows: rows}
	}
	return result, nil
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

func rankReference(columns []schemas.ColumnProfile, stats map[string]refStats) schemas.InferredRole {
	candidates := make([]schemas.MappingCandidate, 0, len(columns))
	for _, col := range columns {
		s := stats[strings.ToLower(strings.TrimSpace(col.Name))]
		coverage, unique := 0.0, 0.0
		if s.rows > 0 {
			coverage = float64(s.nonEmpty) / float64(s.rows)
		}
		if s.nonEmpty > 0 {
			unique = float64(s.distinct) / float64(s.nonEmpty)
		}
		confidence := 0.2*coverage + 0.1*unique
		if isAlias("reference", col.Name) {
			confidence += 0.7
		}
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

func setReadiness(role schemas.InferredRole, successful, parseErrors int) schemas.InferredRole {
	role.Ready = role.Confidence >= 0.9 && role.Lead >= 0.1 && successful >= 100 && parseErrors == 0
	if role.Confidence < 0.9 {
		role.Reasons = append(role.Reasons, "confidence is below 0.90")
	}
	if role.Lead < 0.1 {
		role.Reasons = append(role.Reasons, "confidence lead is below 0.10")
	}
	if successful < 100 {
		role.Reasons = append(role.Reasons, "fewer than 100 successfully parsed sample rows")
	}
	if parseErrors > 0 {
		role.Reasons = append(role.Reasons, "sample contains unparsable rows")
	}
	return role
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
