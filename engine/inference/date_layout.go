package inference

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/reconifyhq/reconify/config"
	"github.com/reconifyhq/reconify/engine/domain"
	"github.com/reconifyhq/reconify/engine/parser"
	"github.com/reconifyhq/reconify/schemas"
)

// layoutEvidenceWindow is how far apart two partner rows' dates may be and
// still agree. Reading a day-first date month first moves it by at least 28
// days unless the day equals the month, so a week separates the two readings
// cleanly while tolerating the lag between a ledger date and a bank value
// date.
const layoutEvidenceWindow = 7 * 24 * time.Hour

// minLayoutLead is the agreement-rate lead one reading needs over every other
// to be chosen. It mirrors the 0.10 confidence lead of the mapping gates.
const minLayoutLead = 0.10

// errSampleFull stops a sample read once sampleLimit rows are collected.
var errSampleFull = errors.New("sample full")

// layoutChoice is the outcome for one source whose date column reads equally
// under several layouts (profile date_layout_candidates). layout is empty when
// no evidence settles it.
type layoutChoice struct {
	candidates []string
	layout     string
	evidence   string
}

func (c layoutChoice) tied() bool { return len(c.candidates) > 1 }

// tiedDateLayouts returns the layouts the profile could not tell apart for the
// draft's date column, or nil when its reading is unambiguous.
func (d *sourceDraft) tiedDateLayouts() []string {
	if config.IsStatementType(d.format) {
		return nil
	}
	for _, col := range d.columns {
		if col.Name != d.date.Column || len(col.DateLayoutCandidates) < 2 {
			continue
		}
		layouts := make([]string, 0, len(col.DateLayoutCandidates))
		for _, candidate := range col.DateLayoutCandidates {
			layouts = append(layouts, candidate.Layout)
		}
		return layouts
	}
	return nil
}

// datedRow is one sampled row reduced to what pairs it with the other file.
type datedRow struct {
	date      time.Time
	amount    int64
	reference string
}

// sampleDatedRows parses up to sampleLimit rows of path under cfg read with
// layout (cfg's own layout when empty). Rows that do not parse are skipped:
// they are already reported by the validation scan and carry no evidence.
func sampleDatedRows(ctx context.Context, path string, cfg config.ParserCfg, layout string) ([]datedRow, error) {
	if config.IsStatementType(cfg.Type) {
		cfg = cfg.WithStatementDefaults()
	} else if layout != "" {
		cfg.DateLayout = layout
	}
	cfg.OnRowError = config.RowErrorSkip
	rows := make([]datedRow, 0, sampleTarget)
	err := parser.ParseEach(ctx, "inference", path, cfg, func(tx domain.Transaction, _ int) error {
		amount := tx.Amount
		if amount < 0 {
			amount = -amount
		}
		rows = append(rows, datedRow{date: tx.Date, amount: amount, reference: overlapKey(tx.Reference)})
		if len(rows) >= sampleLimit {
			return errSampleFull
		}
		return nil
	})
	if err != nil && !errors.Is(err, errSampleFull) {
		return nil, err
	}
	return rows, nil
}

// readings returns the sampled rows of one source under each layout it may
// be read with: its tied candidates, or its one proposed layout.
func readings(ctx context.Context, d *sourceDraft, cfg config.ParserCfg, tied []string) (map[string][]datedRow, []string, error) {
	layouts := tied
	if len(layouts) == 0 {
		layouts = []string{cfg.DateLayout}
	}
	result := make(map[string][]datedRow, len(layouts))
	for _, layout := range layouts {
		rows, err := sampleDatedRows(ctx, d.path, cfg, layout)
		if err != nil {
			return nil, nil, err
		}
		result[layout] = rows
	}
	return result, layouts, nil
}

// agreement counts the rows that have a partner in others (the same absolute
// amount or the same reference) and, of those, the rows with a partner dated
// within layoutEvidenceWindow.
func agreement(rows, others []datedRow) (agree, partnered int) {
	byAmount := map[int64][]time.Time{}
	byReference := map[string][]time.Time{}
	for _, o := range others {
		byAmount[o.amount] = append(byAmount[o.amount], o.date)
		if o.reference != "" {
			byReference[o.reference] = append(byReference[o.reference], o.date)
		}
	}
	for _, row := range rows {
		partners := byAmount[row.amount]
		if row.reference != "" {
			partners = append(partners[:len(partners):len(partners)], byReference[row.reference]...)
		}
		if len(partners) == 0 {
			continue
		}
		partnered++
		for _, date := range partners {
			if d := row.date.Sub(date); d <= layoutEvidenceWindow && d >= -layoutEvidenceWindow {
				agree++
				break
			}
		}
	}
	return agree, partnered
}

// inOrder reports whether the dates never go backwards, or never go forwards:
// an export sorted oldest first or newest first.
func inOrder(rows []datedRow) bool {
	ascending, descending := true, true
	for i := 1; i < len(rows); i++ {
		if rows[i].date.Before(rows[i-1].date) {
			ascending = false
		}
		if rows[i].date.After(rows[i-1].date) {
			descending = false
		}
	}
	return ascending || descending
}

// settleBySequence picks the one candidate under which the sampled dates are
// in order. A file within a single month stays in order under both readings,
// so this decides only files that cross a month boundary.
func settleBySequence(choice *layoutChoice, rows map[string][]datedRow) {
	ordered := ""
	for _, layout := range choice.candidates {
		if !inOrder(rows[layout]) {
			continue
		}
		if ordered != "" {
			return
		}
		ordered = layout
	}
	if ordered != "" {
		choice.layout = ordered
		choice.evidence = fmt.Sprintf("the sampled dates are in order under %s only", ordered)
	}
}

// settleDateLayouts resolves tied date layouts on either side of a pair.
// First the other file: rows that pair by amount or reference have dates
// that agree under one reading of each file and not the other. Every
// combination of the two sides' layouts is scored, and the best must lead
// every other by minLayoutLead. When both files are ambiguous in the same way
// the swapped combination agrees just as well, so nothing is decided there.
// Each side still undecided then falls back to the order of its own rows.
func settleDateLayouts(ctx context.Context, left, right *sourceDraft, leftCfg, rightCfg config.ParserCfg) (layoutChoice, layoutChoice, error) {
	leftChoice := layoutChoice{candidates: left.tiedDateLayouts()}
	rightChoice := layoutChoice{candidates: right.tiedDateLayouts()}
	if !leftChoice.tied() && !rightChoice.tied() {
		return leftChoice, rightChoice, nil
	}
	leftRows, leftLayouts, err := readings(ctx, left, leftCfg, leftChoice.candidates)
	if err != nil {
		return layoutChoice{}, layoutChoice{}, err
	}
	rightRows, rightLayouts, err := readings(ctx, right, rightCfg, rightChoice.candidates)
	if err != nil {
		return layoutChoice{}, layoutChoice{}, err
	}

	type combo struct {
		left, right      string
		agree, partnered int
		rate             float64
	}
	var best, runnerUp combo
	for _, l := range leftLayouts {
		for _, r := range rightLayouts {
			c := combo{left: l, right: r}
			c.agree, c.partnered = agreement(leftRows[l], rightRows[r])
			if c.partnered > 0 {
				c.rate = float64(c.agree) / float64(c.partnered)
			}
			switch {
			case best.left == "" || c.rate > best.rate:
				best, runnerUp = c, best
			case runnerUp.left == "" || c.rate > runnerUp.rate:
				runnerUp = c
			}
		}
	}
	if best.agree > 0 && best.rate-runnerUp.rate >= minLayoutLead {
		evidence := fmt.Sprintf("%d of %d sampled left rows with a partner in the right file (same amount or reference) agree on the date under left %s and right %s, against at most %d under another reading",
			best.agree, best.partnered, best.left, best.right, runnerUp.agree)
		if leftChoice.tied() {
			leftChoice.layout, leftChoice.evidence = best.left, evidence
		}
		if rightChoice.tied() {
			rightChoice.layout, rightChoice.evidence = best.right, evidence
		}
		return leftChoice, rightChoice, nil
	}
	if leftChoice.tied() {
		settleBySequence(&leftChoice, leftRows)
	}
	if rightChoice.tied() {
		settleBySequence(&rightChoice, rightRows)
	}
	return leftChoice, rightChoice, nil
}

// settleSingleDateLayout resolves tied date layouts of a file read on its
// own, where row order is the only evidence.
func settleSingleDateLayout(ctx context.Context, d *sourceDraft, cfg config.ParserCfg) (layoutChoice, error) {
	choice := layoutChoice{candidates: d.tiedDateLayouts()}
	if !choice.tied() {
		return choice, nil
	}
	rows, _, err := readings(ctx, d, cfg, choice.candidates)
	if err != nil {
		return layoutChoice{}, err
	}
	settleBySequence(&choice, rows)
	return choice, nil
}

// apply writes the choice into the source's parser config and proposal. A
// settled tie returns a warning naming the evidence; an unsettled one leaves
// the first candidate in the config, marks the date mapping not ready, and
// returns the reason the proposal needs input.
func (c layoutChoice) apply(source *schemas.InferredSource, cfg *config.ParserCfg) (*schemas.ProposalWarning, string) {
	if !c.tied() {
		return nil, ""
	}
	column := cfg.DateCol
	layouts := strings.Join(c.candidates, " and ")
	if c.layout != "" {
		cfg.DateLayout = c.layout
		return &schemas.ProposalWarning{
			Code:        schemas.ProposalWarningDateLayoutTie,
			Source:      source.Name,
			Column:      column,
			DateLayouts: c.candidates,
			Message:     fmt.Sprintf("%s date column %q reads every sampled value equally as %s; %s was chosen because %s", source.Name, column, layouts, c.layout, c.evidence),
		}, ""
	}
	reason := fmt.Sprintf("date layout is ambiguous: every sampled value reads equally as %s, and neither the other file's dates nor the row order settles it", layouts)
	for i := range source.Mappings {
		if source.Mappings[i].Role == "date" {
			source.Mappings[i].Ready = false
			source.Mappings[i].Reasons = append(source.Mappings[i].Reasons, reason)
		}
	}
	return nil, fmt.Sprintf("%s date column %q reads equally as %s; set parser.date_layout to the file's convention", source.Name, column, layouts)
}
