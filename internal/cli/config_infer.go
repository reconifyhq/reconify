package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/reconifyhq/reconify/engine/inference"
	"github.com/spf13/cobra"
)

func newConfigInferCmd() *cobra.Command {
	var left, right, out string
	cmd := &cobra.Command{
		Use:   "infer [LEFT RIGHT | --left FILE --right FILE] [--out FILE]",
		Short: "Infer a deterministic reconify.yaml proposal from two input files",
		Long: `Infer date, amount, and reference mappings from two input files without prompts.
The command prints reconify.engine.config-proposal.v1 JSON. It returns needs_input
instead of guessing whenever confidence or sample-row gates are not satisfied.

The input files may be given positionally (infer LEFT RIGHT) or with --left and
--right. Mixing the two forms is a usage error.`,
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				return nil
			}
			if len(args) != 2 {
				return usageErr(cmd, fmt.Sprintf("config infer takes exactly two positional files, LEFT and RIGHT (got %d)", len(args)), "")
			}
			if cmd.Flags().Changed("left") || cmd.Flags().Changed("right") {
				return usageErr(cmd, "config infer: pass the input files either positionally (LEFT RIGHT) or with --left/--right, not both", "")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 2 {
				left, right = args[0], args[1]
			}
			if left == "" {
				return configErr("--left is required")
			}
			if right == "" {
				return configErr("--right is required")
			}
			for _, filePath := range []string{left, right} {
				if _, err := os.Stat(filePath); err != nil {
					return inputErr(ErrCodeConfig, "config_error", fmt.Sprintf("file %q not found", filePath), diagnosticCodeInputUnreadable)
				}
			}
			ctx, err := withInputLimits(cmd, nil)
			if err != nil {
				return err
			}
			// The config is saved next to --out, or in the working directory
			// when the proposal is only printed.
			configDir := "."
			if out != "" {
				configDir = filepath.Dir(out)
			}
			leftPattern, rightPattern, err := inferredFilePatterns(configDir, left, right)
			if err != nil {
				return configErrf("resolve input paths: %v", err)
			}
			proposal, err := inference.Infer(ctx, left, right, inference.WithFilePatterns(leftPattern, rightPattern))
			if err != nil {
				return inputErrFrom(err, fmt.Sprintf("infer config: %v", err), diagnosticCodeInputMismatch)
			}
			if err := json.NewEncoder(cmd.OutOrStdout()).Encode(proposal); err != nil {
				return fmt.Errorf("write proposal: %w", err)
			}
			if out == "" {
				return nil
			}
			if proposal.Status != "ready" {
				return inferenceAmbiguousErr(proposal.Reasons)
			}
			if err := writeInferredConfig(out, []byte(proposal.ProposedYAML)); err != nil {
				return configErrf("write inferred config: %v", err)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&left, "left", "", "Left input file")
	cmd.Flags().StringVar(&right, "right", "", "Right input file")
	cmd.Flags().StringVar(&out, "out", "", "Write the ready proposed YAML config to this path")
	addInputLimitFlags(cmd)
	return cmd
}

func inferredFilePatterns(configDir string, files ...string) (string, string, error) {
	patterns := make([]string, len(files))
	for i, file := range files {
		pattern, err := portableFilePattern(configDir, file)
		if err != nil {
			return "", "", err
		}
		patterns[i] = pattern
	}
	return patterns[0], patterns[1], nil
}

// portableFilePattern returns the file_pattern to record for file in a config
// saved in configDir. reconcile resolves a relative pattern against the config
// directory and refuses one that leaves it, so a file inside configDir is
// written relative to it (keeping the config valid when the directory moves).
// A file outside it is written as an absolute path: any relative spelling
// would be rejected, and a path typed relative to the working directory would
// be re-read relative to the config directory, naming a different file.
func portableFilePattern(configDir, file string) (string, error) {
	fileAbs, err := filepath.Abs(file)
	if err != nil {
		return "", err
	}
	dirAbs, err := filepath.Abs(configDir)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(dirAbs, fileAbs)
	if err != nil || rel == "." || startsWithParent(rel) {
		return filepath.ToSlash(fileAbs), nil
	}
	return filepath.ToSlash(rel), nil
}

func inferenceAmbiguousErr(reasons []string) *Error {
	return newCLIError(ErrCodeConfig, "config_error", "inference needs input", diagnosticCodeInferenceAmbiguous, diagnosticCategoryInference,
		"Review the proposed alternatives, select mappings explicitly, and rerun `reconify config validate`.", map[string]any{"reasons": reasons})
}

func writeInferredConfig(path string, data []byte) error {
	if info, err := os.Stat(path); err == nil {
		if info.IsDir() {
			return fmt.Errorf("output path %q is a directory", path)
		}
		return fmt.Errorf("output path %q already exists", path)
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("check output path %q: %w", path, err)
	}
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".reconify-infer-*")
	if err != nil {
		return fmt.Errorf("create temporary output: %w", err)
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temporary output: %w", err)
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("set output permissions: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temporary output: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("publish output: %w", err)
	}
	return nil
}
