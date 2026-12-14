package config

import (
	"fmt"
	"regexp"
	"strings"
)

// CompileRefPattern compiles the optional reference extraction pattern.
// A nil result means the whole reference cell is used.
func (p ParserCfg) CompileRefPattern() (*regexp.Regexp, error) {
	if p.RefPattern == "" {
		return nil, nil
	}
	if strings.TrimSpace(p.RefCol) == "" {
		return nil, fmt.Errorf("requires ref_col")
	}
	pattern, err := regexp.Compile(p.RefPattern)
	if err != nil {
		return nil, err
	}
	if pattern.NumSubexp() == 0 {
		return nil, fmt.Errorf("must contain a capture group for the reference")
	}
	return pattern, nil
}
