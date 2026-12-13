package parser

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strings"

	"golang.org/x/text/encoding/charmap"
)

// xmlGuard sits between a statement file and encoding/xml. It stops reading
// when a run of bytes between markup boundaries ('<' and '>') grows past
// max_cell_bytes, before the decoder buffers the whole text node or tag.
// Bytes are counted as written in the file, so an escaped character counts
// as its escape sequence.
type xmlGuard struct {
	r   io.Reader
	in  *statementInput
	max int64
	run int64
	err error
}

func (g *xmlGuard) Read(p []byte) (int, error) {
	if g.err != nil {
		return 0, g.err
	}
	n, err := g.r.Read(p)
	for i := 0; i < n; i++ {
		if p[i] == '<' || p[i] == '>' {
			g.run = 0
			continue
		}
		g.run++
		if g.run > g.max {
			g.err = g.in.limit(LimitMaxCellBytes, g.run, g.max, 0)
			return i, g.err
		}
	}
	return n, err
}

// xmlStream is a guarded encoding/xml decoder for statement files. It refuses
// DOCTYPE and every other directive, caps nesting depth, and decodes only
// UTF-8, US-ASCII, ISO-8859-1, Windows-1252, and UTF-16 that statementText
// transcoded. encoding/xml never expands
// entities declared in a DTD, and Strict mode rejects undefined ones, so
// entity expansion is ruled out twice over.
type xmlStream struct {
	d     *xml.Decoder
	in    *statementInput
	guard *xmlGuard
	depth int
	// charset is the declared encoding the decoder could not handle.
	charset string
}

func newXMLStream(in *statementInput, r io.Reader) *xmlStream {
	s := &xmlStream{in: in}
	if in.limits.MaxCellBytes > 0 {
		s.guard = &xmlGuard{r: r, in: in, max: in.limits.MaxCellBytes}
		r = s.guard
	}
	s.d = xml.NewDecoder(r)
	s.d.Strict = true
	s.d.CharsetReader = s.charsetReader
	return s
}

func (s *xmlStream) charsetReader(label string, input io.Reader) (io.Reader, error) {
	switch strings.ToLower(strings.TrimSpace(label)) {
	case "us-ascii", "ascii":
		return input, nil
	case "iso-8859-1", "iso8859-1", "latin1", "latin-1", "l1":
		return charmap.ISO8859_1.NewDecoder().Reader(input), nil
	case "windows-1252", "cp1252", "1252":
		return charmap.Windows1252.NewDecoder().Reader(input), nil
	case "utf-16", "utf-16le", "utf-16be", "utf16", "unicode":
		// statementText already transcoded a file with a UTF-16 byte order
		// mark; without one the bytes are not UTF-16 the decoder can read.
		if s.in.utf16 {
			return input, nil
		}
		s.charset = label
		return nil, fmt.Errorf("unsupported charset %q", label)
	default:
		s.charset = label
		return nil, fmt.Errorf("unsupported charset %q", label)
	}
}

// line returns the 1-based line the decoder has read to.
func (s *xmlStream) line() int {
	line, _ := s.d.InputPos()
	return line
}

// token returns the next token, enforcing the directive and depth rules. It
// returns io.EOF at the end of the input.
func (s *xmlStream) token() (xml.Token, error) {
	startLine := s.line()
	tok, err := s.d.Token()
	if err != nil {
		return nil, s.wrap(err)
	}
	switch t := tok.(type) {
	case xml.StartElement:
		s.depth++
		if s.depth > maxStatementDepth {
			return nil, s.in.errorf(s.line(), StatementReasonDepthExceeded, "elements nest more than %d levels deep", maxStatementDepth)
		}
	case xml.EndElement:
		s.depth--
	case xml.Directive:
		directive := strings.Fields(string(t))
		name := "directive"
		if len(directive) > 0 {
			name = directive[0]
		}
		return nil, s.in.errorf(startLine, StatementReasonDoctypeForbidden, "the file declares <!%s>; statements must not carry a DOCTYPE or entity declarations", name)
	case xml.CharData:
		if max := s.in.limits.MaxCellBytes; max > 0 && int64(len(t)) > max {
			return nil, s.in.limit(LimitMaxCellBytes, int64(len(t)), max, 0)
		}
	}
	return tok, nil
}

// decode decodes the element start opened into v.
func (s *xmlStream) decode(v any, start *xml.StartElement) error {
	err := s.d.DecodeElement(v, start)
	s.depth--
	if err != nil {
		if errors.Is(err, io.EOF) {
			err = io.ErrUnexpectedEOF
		}
		return s.wrap(err)
	}
	return nil
}

// skip skips the rest of the element just opened, through token so the
// depth, directive, and size rules still apply.
func (s *xmlStream) skip() error {
	target := s.depth - 1
	for s.depth > target {
		if _, err := s.token(); err != nil {
			if err == io.EOF {
				return s.in.errorf(s.line(), StatementReasonMalformed, "unexpected end of file")
			}
			return err
		}
	}
	return nil
}

// wrap converts a decoder error into a *LimitError or *StatementError.
func (s *xmlStream) wrap(err error) error {
	if s.guard != nil && s.guard.err != nil {
		return s.guard.err
	}
	if err == io.EOF {
		return io.EOF
	}
	if s.charset != "" {
		return s.in.errorf(s.line(), StatementReasonCharsetUnsupported, "encoding %q is not supported; use UTF-8, ISO-8859-1, Windows-1252, or UTF-16 with a byte order mark", s.charset)
	}
	var syntax *xml.SyntaxError
	if errors.As(err, &syntax) {
		return s.in.errorf(syntax.Line, StatementReasonMalformed, "%s", strings.TrimPrefix(syntax.Msg, "xml: "))
	}
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return s.in.errorf(s.line(), StatementReasonMalformed, "unexpected end of file")
	}
	return s.in.errorf(s.line(), StatementReasonMalformed, "%v", err)
}

// rootElement returns the document's root element, skipping the prolog.
func (s *xmlStream) rootElement() (xml.StartElement, error) {
	for {
		tok, err := s.token()
		if err == io.EOF {
			return xml.StartElement{}, s.in.errorf(s.line(), StatementReasonMalformed, "the file has no root element")
		}
		if err != nil {
			return xml.StartElement{}, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			return t, nil
		case xml.CharData:
			if strings.TrimSpace(string(t)) != "" {
				return xml.StartElement{}, s.in.errorf(s.line(), StatementReasonMalformed, "text before the root element")
			}
		}
	}
}
