package inference

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/reconifyhq/reconify/config"
)

// TestInferStatementFixesItsMappings checks that a bank statement is
// proposed by type alone, with its fixed mappings ready, for every format.
func TestInferStatementFixesItsMappings(t *testing.T) {
	dir := filepath.Join("..", "parser", "testdata", "statements")
	ledger := filepath.Join(dir, "ledger.csv")
	for file, format := range map[string]string{
		"statement.ofx":    config.ParserTypeOFX,
		"statement_v2.ofx": config.ParserTypeOFX,
		"camt053_v08.xml":  config.ParserTypeCAMT053,
		"camt053_v02.xml":  config.ParserTypeCAMT053,
		"statement.sta":    config.ParserTypeMT940,
	} {
		t.Run(file, func(t *testing.T) {
			proposal, cfg, err := InferWithConfig(context.Background(), filepath.Join(dir, file), ledger)
			if err != nil {
				t.Fatal(err)
			}
			if proposal.Status != "ready" || proposal.Sources[0].Format != format {
				t.Fatalf("proposal = %+v", proposal)
			}
			for _, m := range proposal.Sources[0].Mappings {
				if !m.Ready || m.Confidence != 1 {
					t.Errorf("mapping %+v, want a ready fixed mapping", m)
				}
			}
			left := cfg.Sources["left"].Parser
			if left.Type != format || left.DateCol != "" || left.DateLayout != "" || left.AmountCol != "" || left.Multiplier != 100 {
				t.Fatalf("left parser = %+v, want the type and multiplier alone", left)
			}
			if errs := cfg.Validate(); len(errs) > 0 {
				t.Fatalf("inferred config is invalid: %v", errs)
			}
		})
	}

	source, cfg, err := InferSource(context.Background(), filepath.Join(dir, "statement.sta"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.NameCol != config.StatementFieldCounterparty || source.Mappings[len(source.Mappings)-1].Column != config.StatementFieldCounterparty {
		t.Fatalf("single-source inference: cfg = %+v, mappings = %+v", cfg, source.Mappings)
	}
}
