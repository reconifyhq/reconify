// Package parser normalizes configured source files into transactions.
//
//nolint:staticcheck // Domain aliases keep package-internal signatures readable.
package parser

import (
	"bufio"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/reconifyhq/reconify/config"
	. "github.com/reconifyhq/reconify/engine/domain"
)

// ParseEach streams a supported input file, calling fn for each parsed transaction.
//
// Supported parser types are csv, json, xlsx, the bank statement types ofx,
// camt053, and mt940, and auto. Empty or auto types are inferred from the
// file extension: .csv, .tsv, .txt, .json, .ndjson, .xlsx, .xlsm, .ofx, .qfx,
// .sta, .mt940, .940, or .xml holding a camt.053 Document. The csv type reads
// every delimited file; see ResolveDelimiter for how its separator is chosen.
// Statement types need no column mapping: each entry is read into
// config.StatementFields.
func ParseEach(
	ctx context.Context,
	sourceName string,
	filePath string,
	cfg config.ParserCfg,
	fn func(tx Transaction, rowNum int) error,
) error {
	parserType, err := ResolveParserType(filePath, cfg)
	if err != nil {
		return err
	}

	switch parserType {
	case "csv":
		return parseDelimitedEach(ctx, sourceName, filePath, cfg, fn)
	case "json":
		return parseJSONEach(ctx, sourceName, filePath, cfg, fn)
	case "xlsx":
		return parseXLSXEach(ctx, sourceName, filePath, cfg, fn)
	case config.ParserTypeOFX, config.ParserTypeCAMT053, config.ParserTypeMT940:
		return parseStatementEach(ctx, parserType, sourceName, filePath, cfg, fn)
	default:
		return fmt.Errorf("unsupported parser type %q", parserType)
	}
}

// Parse reads a supported input file and returns normalized transactions.
// It is a convenience wrapper around ParseEach for callers that need a complete slice.
func Parse(sourceName string, filePath string, cfg config.ParserCfg) ([]Transaction, error) {
	var txns []Transaction
	err := ParseEach(context.Background(), sourceName, filePath, cfg, func(tx Transaction, _ int) error {
		txns = append(txns, tx)
		return nil
	})
	return txns, err
}

// ResolveParserType returns the concrete parser type for a source config and file.
func ResolveParserType(filePath string, cfg config.ParserCfg) (string, error) {
	parserType := strings.ToLower(strings.TrimSpace(cfg.Type))
	if parserType != "" && parserType != "auto" {
		switch parserType {
		case "csv", "json", "xlsx", config.ParserTypeOFX, config.ParserTypeCAMT053, config.ParserTypeMT940:
			return parserType, nil
		default:
			return "", fmt.Errorf("unsupported parser type %q (valid: csv, json, xlsx, ofx, camt053, mt940, auto)", cfg.Type)
		}
	}

	if statementType := config.StatementTypeForPath(filePath); statementType != "" {
		return statementType, nil
	}
	switch strings.ToLower(filepath.Ext(filePath)) {
	case ".csv", ".tsv", ".txt":
		return "csv", nil
	case ".json", ".ndjson":
		return "json", nil
	case ".xlsx", ".xlsm":
		return "xlsx", nil
	case ".xls":
		return "", fmt.Errorf("unsupported Excel format %q: legacy .xls files are not supported; save as .xlsx or .csv", filePath)
	case ".xml":
		return sniffXMLType(filePath)
	default:
		return "", fmt.Errorf("cannot infer parser type for %q: supported extensions are .csv, .tsv, .txt, .json, .ndjson, .xlsx, .xlsm, .ofx, .qfx, .sta, .mt940, .940, and .xml (camt.053)", filePath)
	}
}

// sniffXMLType reads the root element of an .xml file and returns camt053
// when it is an ISO 20022 camt.053 Document. Only the first 64 KiB are read.
func sniffXMLType(filePath string) (string, error) {
	f, err := os.Open(filePath) // #nosec G304 -- parser input paths are explicit CLI/config/user-selected files.
	if err != nil {
		return "", fmt.Errorf("open %q: %w", filePath, err)
	}
	defer func() {
		_ = f.Close()
	}()
	text, _ := statementText(bufio.NewReader(io.LimitReader(f, 64<<10)))
	d := xml.NewDecoder(text)
	d.CharsetReader = func(_ string, input io.Reader) (io.Reader, error) { return input, nil }
	for {
		tok, err := d.RawToken()
		if err != nil {
			return "", fmt.Errorf("cannot infer parser type for %q: no XML root element in the first 64 KiB; set parser.type", filePath)
		}
		start, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		space := ""
		for _, attr := range start.Attr {
			if attr.Name.Space == "" && attr.Name.Local == "xmlns" && start.Name.Space == "" ||
				attr.Name.Space == "xmlns" && attr.Name.Local == start.Name.Space {
				space = attr.Value
			}
		}
		if start.Name.Local == "Document" && strings.Contains(space, "camt.053") {
			return config.ParserTypeCAMT053, nil
		}
		return "", fmt.Errorf("cannot infer parser type for %q: XML root <%s> in namespace %q is not an ISO 20022 camt.053 statement; set parser.type", filePath, start.Name.Local, space)
	}
}

// ReadInputHeaders returns the input field names visible to a parser.
// For JSON it returns the keys on the first object.
func ReadInputHeaders(ctx context.Context, filePath string, cfg config.ParserCfg) ([]string, error) {
	parserType, err := ResolveParserType(filePath, cfg)
	if err != nil {
		return nil, err
	}
	switch parserType {
	case "csv":
		return readCSVHeaders(ctx, filePath, cfg)
	case "json":
		return readJSONHeaders(ctx, filePath)
	case "xlsx":
		return readXLSXHeaders(ctx, filePath, cfg)
	case config.ParserTypeOFX, config.ParserTypeCAMT053, config.ParserTypeMT940:
		return append([]string(nil), config.StatementFields...), nil
	default:
		return nil, fmt.Errorf("unsupported parser type %q", parserType)
	}
}
