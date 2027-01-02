package cli

import (
	"fmt"
	"io"

	"github.com/reconifyhq/reconify/config"
	"github.com/spf13/cobra"
)

// configWarningUnknownKey marks a config key Reconify does not read.
const configWarningUnknownKey = "unknown_key"

// configWarning is one problem that does not make a config invalid, as
// `config validate` reports it to agents and as a failed load lists it under
// details.warnings.
type configWarning struct {
	Code       string `json:"code"`
	Path       string `json:"path"`
	Message    string `json:"message"`
	DidYouMean string `json:"did_you_mean,omitempty"`
}

// configValidation is what `config validate` writes to stdout for a valid
// config when machine-readable output is requested.
type configValidation struct {
	Valid    bool            `json:"valid"`
	Config   string          `json:"config"`
	Warnings []configWarning `json:"warnings"`
}

// configWarnings converts the unknown keys of a config.
func configWarnings(keys []config.UnknownKey) []configWarning {
	warnings := make([]configWarning, 0, len(keys))
	for _, key := range keys {
		warnings = append(warnings, configWarning{
			Code: configWarningUnknownKey, Path: key.Path, Message: key.Message(), DidYouMean: key.DidYouMean,
		})
	}
	return warnings
}

// writeUnknownKeys warns about each key of the config that has no effect.
func writeUnknownKeys(w io.Writer, keys []config.UnknownKey) {
	for _, key := range keys {
		_, _ = fmt.Fprintln(w, "warning:", key)
	}
}

// loadConfig loads and validates the config at path for a command that runs
// it, and warns on stderr about keys that have no effect.
func loadConfig(cmd *cobra.Command, path string) (*config.Config, error) {
	cfg, err := readValidConfig(path)
	if err != nil {
		return nil, err
	}
	writeUnknownKeys(cmd.ErrOrStderr(), cfg.UnknownKeys)
	return cfg, nil
}

// readValidConfig is loadConfig without the warnings, for callers that report
// unknown keys their own way.
func readValidConfig(path string) (*config.Config, error) {
	cfg, err := config.Load(path)
	if err != nil {
		return nil, configErrf("failed to load config: %v", err)
	}
	if errs := cfg.Validate(); len(errs) > 0 {
		return nil, validationErr(fmt.Sprintf("config validation failed: %v", errs[0]), errs, cfg.UnknownKeys)
	}
	return cfg, nil
}
