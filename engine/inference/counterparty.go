package inference

import (
	"context"
	"math"
	"strings"
	"unicode"

	"github.com/reconifyhq/reconify/config"
	"github.com/reconifyhq/reconify/engine/parser"
	"github.com/reconifyhq/reconify/schemas"
)

// RoleCounterparty is the mapping role of the column naming the other party
// of a payment: payee, beneficiary, vendor, merchant, or the bank's text.
const RoleCounterparty = "counterparty"

// counterpartyAliases are compared after normalizeHeader. A strong alias names
// the party; a weak alias names free text that usually carries the party
// (bank "Description", "Narrative", "Libellé").
var counterpartyAliases = map[string][]string{
	"strong": {
		"counterparty", "counterparty name", "payee", "payee name", "beneficiary", "beneficiary name",
		"beneficiaire", "nom beneficiaire", "vendor", "vendor name", "supplier", "supplier name",
		"merchant", "merchant name", "name", "nom", "tiers", "fournisseur", "party", "customer", "client",
	},
	"weak": {
		"description", "narrative", "memo", "details", "transaction description", "libelle", "label", "particulars", "remarks",
	},
}

// Header evidence weights. The confidence is half header evidence and half
// value shape, so a perfect shape with no header evidence tops out at 0.50 and
// is never ready: a column is proposed as the counterparty only when its
// header and its values agree.
const (
	strongHeaderEvidence = 1.0
	weakHeaderEvidence   = 0.8
	// minNameLetters is the average letter count below which a column holds
	// codes ("EUR", "DR"), not names.
	minNameLetters = 4.0
	// minTextualShare is the share of a value's non-space characters that must
	// be exceeded by letters for the value to look like a name rather than a
	// date, amount, or code. Bank text often ends in a number ("AWS PPD ID:
	// 91007"), so half is enough; "INV-001" is exactly half and is a code.
	minTextualShare = 0.5
	// fullTextualRows is the share of rows holding a textual value at which
	// the value shape is complete evidence.
	fullTextualRows = 0.8
	// minDistinctNames rejects constant and two-valued columns (DEBIT/CREDIT,
	// Paid/Pending), which hold states rather than parties.
	minDistinctNames = 3
)

// nameStats describes one column's sampled values for the counterparty role.
type nameStats struct {
	rows, nonEmpty, textual, letters int
	distinct                         map[string]struct{}
}

// collectNameStats samples every column once. Values are counted as textual
// when most of their characters are letters, which excludes dates, amounts,
// and numeric codes.
func collectNameStats(ctx context.Context, path string, read config.ParserCfg) (map[string]*nameStats, error) {
	stats := map[string]*nameStats{}
	rows := 0
	_, _, err := parser.RawRowsEach(ctx, path, read, sampleLimit, func(row map[string]string, _ int) error {
		rows++
		for column, raw := range row {
			value := strings.TrimSpace(raw)
			if value == "" {
				continue
			}
			key := statsKey(column)
			s := stats[key]
			if s == nil {
				s = &nameStats{distinct: map[string]struct{}{}}
				stats[key] = s
			}
			s.nonEmpty++
			s.distinct[strings.ToLower(value)] = struct{}{}
			if letters, textual := letterShape(value); textual {
				s.textual++
				s.letters += letters
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, s := range stats {
		s.rows = rows
	}
	return stats, nil
}

// letterShape counts the letters of value and reports whether letters make up
// more than minTextualShare of its non-space characters.
func letterShape(value string) (letters int, textual bool) {
	total := 0
	for _, r := range value {
		if unicode.IsSpace(r) {
			continue
		}
		total++
		if unicode.IsLetter(r) {
			letters++
		}
	}
	return letters, letters >= 2 && float64(letters) > minTextualShare*float64(total)
}

// rankCounterparty scores each column as the counterparty name from header
// evidence (0.5) and value shape (0.5): the share of rows holding a textual
// value, times a cardinality factor that rejects constant columns and
// code-like short values. Identifier-like headers ("Vendor ID") get no header
// evidence.
func rankCounterparty(columns []schemas.ColumnProfile, stats map[string]*nameStats) schemas.InferredRole {
	candidates := make([]schemas.MappingCandidate, 0, len(columns))
	for _, col := range columns {
		confidence := 0.0
		if s := stats[statsKey(col.Name)]; s != nil && s.rows > 0 && s.nonEmpty > 0 {
			confidence = 0.5*counterpartyHeaderEvidence(col.Name) + 0.5*nameShape(s)
		}
		candidates = append(candidates, schemas.MappingCandidate{Column: col.Name, Confidence: round(confidence)})
	}
	return buildRole(RoleCounterparty, candidates)
}

func counterpartyHeaderEvidence(header string) float64 {
	if matchesAny(header, counterpartyAliases["strong"]) {
		return strongHeaderEvidence
	}
	if matchesAny(header, counterpartyAliases["weak"]) {
		return weakHeaderEvidence
	}
	if isIdentifierHeader(header) {
		return 0
	}
	// "Beneficiary Account Holder", "Payee - Name": a strong token inside a
	// longer header is evidence, a little weaker than the exact alias.
	for _, alias := range counterpartyAliases["strong"] {
		if !strings.Contains(alias, " ") && hasToken(header, alias) {
			return 0.9
		}
	}
	return 0
}

func nameShape(s *nameStats) float64 {
	if len(s.distinct) < minDistinctNames || s.textual == 0 {
		return 0
	}
	if float64(s.letters)/float64(s.textual) < minNameLetters {
		return 0
	}
	coverage := float64(s.nonEmpty) / float64(s.rows)
	return math.Min(1, coverage*float64(s.textual)/float64(s.nonEmpty)/fullTextualRows)
}

// InferSource proposes the parser mapping of a single file for single-source
// checks such as duplicate detection. It returns the date, amount, reference,
// and counterparty mappings with the same confidence gates as InferWithConfig.
// The returned config maps the reference and counterparty columns only when
// those mappings are ready, so a caller reads which rules it can run from the
// config and which roles need input from the mappings.
func InferSource(ctx context.Context, path string, opts Options) (schemas.InferredSource, config.ParserCfg, error) {
	candidates, err := draftCandidates(ctx, "input", path, opts)
	if err != nil {
		return schemas.InferredSource{}, config.ParserCfg{}, err
	}
	draft, sheets, err := chooseSheet(ctx, candidates, func(*sourceDraft) map[string]float64 { return nil })
	if err != nil {
		return schemas.InferredSource{}, config.ParserCfg{}, err
	}
	source, cfg, err := draft.finish(ctx, nil)
	if err != nil {
		return schemas.InferredSource{}, config.ParserCfg{}, err
	}
	layout, err := settleSingleDateLayout(ctx, draft, cfg)
	if err != nil {
		return schemas.InferredSource{}, config.ParserCfg{}, err
	}
	layout.apply(&source, &cfg)
	source.SheetCandidates = sheets
	stats, err := collectNameStats(ctx, draft.path, draft.read)
	if err != nil {
		return schemas.InferredSource{}, config.ParserCfg{}, err
	}
	validation := source.Validation
	ranked := rankCounterparty(draft.columns, stats)
	if config.IsStatementType(draft.format) {
		ranked = fixedRole("counterparty", config.StatementFieldCounterparty, draft.format)
	}
	counterparty := setReadiness(ranked, validation.SuccessfulRows, validation.ParseErrorCount, validation.Truncated)
	source.Mappings = append(source.Mappings, counterparty)
	if counterparty.Ready {
		cfg.NameCol = counterparty.Column
	}
	for _, mapping := range source.Mappings {
		if mapping.Role == "reference" && !mapping.Ready {
			cfg.RefCol = ""
		}
	}
	return source, cfg, nil
}
