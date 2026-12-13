package journal

import "testing"

func TestReasonString(t *testing.T) {
	tests := []struct {
		reason Reason
		want   string
	}{
		{Reason{Code: CodeEntryMissingID, Position: 2}, "entry_missing_id position=2"},
		{Reason{Code: CodeCurrencyUnbalanced, EntryID: "E1", Currency: "USD"}, `currency_unbalanced entry="E1" currency=USD`},
		{Reason{Code: CodeLineInvalidDirection, EntryID: "E1", LineID: "L2", Position: 3}, `line_invalid_direction entry="E1" line="L2" position=3`},
		{Reason{Code: CodeLineUnknownEntry, EntryID: "E\n1 line=x", LineID: "L1"}, `line_unknown_entry entry="E\n1 line=x" line="L1"`},
	}
	for _, tc := range tests {
		if got := tc.reason.String(); got != tc.want {
			t.Errorf("String() = %q, want %q", got, tc.want)
		}
	}
}
