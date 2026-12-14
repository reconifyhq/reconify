package config

import (
	"strings"
	"testing"
)

func TestValidateSourceReferencePattern(t *testing.T) {
	for _, tc := range []struct {
		name, column, pattern, want string
	}{
		{"missing column", "", "(.*)", "requires ref_col"},
		{"invalid expression", "Description", "(", "error parsing regexp"},
		{"missing capture", "Description", "[0-9]+$", "must contain a capture group"},
		{"valid expression", "Description", "([0-9]+)$", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := Source{FilePattern: "bank.csv", Parser: ParserCfg{
				DateCol: "Date", DateLayout: "2006-01-02", AmountCol: "Amount", Multiplier: 100,
				RefCol: tc.column, RefPattern: tc.pattern,
			}}
			errs := validateSource("bank", source)
			if tc.want == "" {
				if len(errs) != 0 {
					t.Fatalf("unexpected validation errors: %v", errs)
				}
			} else if len(errs) != 1 || !strings.Contains(errs[0].Error(), "sources.bank.parser.ref_pattern: "+tc.want) {
				t.Fatalf("validation errors = %v, want %q", errs, tc.want)
			}
		})
	}
}
