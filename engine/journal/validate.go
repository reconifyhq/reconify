package journal

import (
	"maps"
	"slices"

	"github.com/reconifyhq/reconify/engine/domain"
)

// entryState accumulates the findings for one distinct entry ID.
type entryState struct {
	reasons  []Reason
	lines    int
	totals   map[string]*CurrencyTotal
	overflow map[string]bool
}

// Validate checks entries and lines and reports, per entry ID, whether every
// currency balances. It never modifies its arguments. See the package
// documentation for the rules and the ordering of the report.
func Validate(entries []Entry, lines []Line) Report {
	report := Report{Results: []Result{}, Reasons: []Reason{}}
	states := make(map[string]*entryState, len(entries))
	for _, entry := range entries {
		if entry.ID != "" && states[entry.ID] == nil {
			states[entry.ID] = &entryState{
				totals:   map[string]*CurrencyTotal{},
				overflow: map[string]bool{},
			}
		}
	}

	addEntryReason := func(entryID string, reason Reason) {
		if state := states[entryID]; state != nil {
			state.reasons = append(state.reasons, reason)
			return
		}
		report.Reasons = append(report.Reasons, reason)
	}

	seenEntries := make(map[string]bool, len(entries))
	for i, entry := range entries {
		position := i + 1
		for _, reason := range entryReasons(entry, states) {
			reason.Position = position
			addEntryReason(entry.ID, reason)
		}
		if entry.ID != "" {
			if seenEntries[entry.ID] {
				addEntryReason(entry.ID, Reason{Code: CodeEntryDuplicateID, EntryID: entry.ID, Position: position})
			}
			seenEntries[entry.ID] = true
		}
	}

	seenLines := make(map[string]bool, len(lines))
	for i, line := range lines {
		position := i + 1
		state := states[line.EntryID]
		reasons := lineReasons(line, state != nil)
		if line.ID != "" {
			if seenLines[line.ID] {
				reasons = append(reasons, Reason{Code: CodeLineDuplicateID})
			}
			seenLines[line.ID] = true
		}
		for _, reason := range reasons {
			reason.EntryID = line.EntryID
			reason.LineID = line.ID
			reason.Position = position
			addEntryReason(line.EntryID, reason)
		}
		if state != nil {
			state.lines++
			if lineCounts(line) {
				state.add(line)
			}
		}
	}

	for _, id := range sortedKeys(states) {
		report.Results = append(report.Results, states[id].result(id))
	}
	slices.SortFunc(report.Reasons, compareReasons)
	return report
}

// entryReasons returns the record-level findings for one entry, without
// position or duplicate detection.
func entryReasons(entry Entry, states map[string]*entryState) []Reason {
	var reasons []Reason
	add := func(code Code) {
		reasons = append(reasons, Reason{Code: code, EntryID: entry.ID})
	}
	if entry.ID == "" {
		add(CodeEntryMissingID)
	}
	if entry.OccurredAt.IsZero() {
		add(CodeEntryMissingOccurredAt)
	}
	if entry.Source == "" {
		add(CodeEntryMissingSource)
	}
	checkLink := func(target string, self, unknown Code) {
		switch {
		case target == "":
		case target == entry.ID:
			add(self)
		case states[target] == nil:
			add(unknown)
		}
	}
	checkLink(entry.Reverses, CodeEntryReversesSelf, CodeEntryReversesUnknown)
	checkLink(entry.Replaces, CodeEntryReplacesSelf, CodeEntryReplacesUnknown)
	return reasons
}

// lineReasons returns the record-level findings for one line, without
// context or duplicate detection.
func lineReasons(line Line, entryKnown bool) []Reason {
	var reasons []Reason
	add := func(code Code) {
		reasons = append(reasons, Reason{Code: code})
	}
	if line.ID == "" {
		add(CodeLineMissingID)
	}
	switch {
	case line.EntryID == "":
		add(CodeLineMissingEntryID)
	case !entryKnown:
		add(CodeLineUnknownEntry)
	}
	if line.AccountID == "" {
		add(CodeLineMissingAccountID)
	}
	switch {
	case line.Currency == "":
		add(CodeLineMissingCurrency)
	case !validCurrency(line.Currency):
		add(CodeLineInvalidCurrency)
	}
	if line.Direction != Debit && line.Direction != Credit {
		add(CodeLineInvalidDirection)
	}
	if line.Amount <= 0 {
		add(CodeLineNonPositiveAmt)
	}
	return reasons
}

// lineCounts reports whether a line contributes to its entry's totals.
func lineCounts(line Line) bool {
	return validCurrency(line.Currency) &&
		(line.Direction == Debit || line.Direction == Credit) &&
		line.Amount > 0
}

// validCurrency accepts the ISO 4217 alphabetic shape: three uppercase ASCII
// letters.
func validCurrency(code string) bool {
	if len(code) != 3 {
		return false
	}
	for i := range len(code) {
		if code[i] < 'A' || code[i] > 'Z' {
			return false
		}
	}
	return true
}

func (s *entryState) add(line Line) {
	if s.overflow[line.Currency] {
		return
	}
	total := s.totals[line.Currency]
	if total == nil {
		total = &CurrencyTotal{Currency: line.Currency}
		s.totals[line.Currency] = total
	}
	side := &total.CreditMinor
	if line.Direction == Debit {
		side = &total.DebitMinor
	}
	sum, err := domain.CheckedAddInt64("journal currency total", *side, line.Amount)
	if err != nil {
		s.overflow[line.Currency] = true
		delete(s.totals, line.Currency)
		return
	}
	*side = sum
}

func (s *entryState) result(id string) Result {
	result := Result{EntryID: id, Totals: []CurrencyTotal{}, Reasons: s.reasons}
	if s.lines == 0 {
		result.Reasons = append(result.Reasons, Reason{Code: CodeEntryNoLines, EntryID: id})
	}
	for _, currency := range sortedKeys(s.overflow) {
		result.Reasons = append(result.Reasons, Reason{Code: CodeCurrencyTotalOverflow, EntryID: id, Currency: currency})
	}
	for _, currency := range sortedKeys(s.totals) {
		total := *s.totals[currency]
		result.Totals = append(result.Totals, total)
		if total.DebitMinor != total.CreditMinor {
			result.Reasons = append(result.Reasons, Reason{Code: CodeCurrencyUnbalanced, EntryID: id, Currency: currency})
		}
	}
	if result.Reasons == nil {
		result.Reasons = []Reason{}
	}
	slices.SortFunc(result.Reasons, compareReasons)

	result.Status = StatusBalanced
	for _, reason := range result.Reasons {
		if reason.Code != CodeCurrencyUnbalanced {
			result.Status = StatusInvalid
			break
		}
		result.Status = StatusUnbalanced
	}
	return result
}

func sortedKeys[V any](m map[string]V) []string {
	return slices.Sorted(maps.Keys(m))
}
