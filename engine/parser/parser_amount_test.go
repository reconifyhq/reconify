package parser

import (
	"strings"
	"testing"

	"github.com/reconifyhq/reconify/config"
)

func TestParseSplitAmount(t *testing.T) {
	tests := []struct {
		name          string
		debit, credit string
		sign          string
		decimal       string
		thousands     string
		want          int64
		wantErr       string
	}{
		{name: "debit only", debit: "12.50", want: 1250},
		{name: "credit only", credit: "12.50", want: -1250},
		{name: "credit with zero debit", debit: "0.00", credit: "7", want: -700},
		{name: "debit with zero credit", debit: "7", credit: "0", want: 700},
		{name: "credit positive", credit: "12.50", sign: config.AmountSignCreditPositive, want: 1250},
		{name: "credit positive debit", debit: "12.50", sign: config.AmountSignCreditPositive, want: -1250},
		{name: "french format", debit: "1.234,56", decimal: ",", thousands: ".", want: 123456},
		{name: "negative debit reversal", debit: "-5.00", want: -500},
		{name: "whitespace only is empty", debit: "  ", credit: "3", want: -300},
		{name: "both zero", debit: "0", credit: "0", want: 0},
		{name: "both empty", wantErr: "both empty"},
		{name: "both filled", debit: "1", credit: "2", wantErr: "both non-zero"},
		{name: "bad debit", debit: "abc", wantErr: "debit \"abc\""},
		{name: "bad credit", credit: "x", wantErr: "credit \"x\""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			decimal := tt.decimal
			if decimal == "" {
				decimal = "."
			}
			got, err := ParseSplitAmount(tt.debit, tt.credit, tt.sign, decimal, tt.thousands, 100)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want containing %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Fatalf("got %d, want %d", got, tt.want)
			}
		})
	}
}
