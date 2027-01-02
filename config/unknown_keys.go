package config

import (
	"fmt"
	"reflect"
	"strings"

	"gopkg.in/yaml.v3"
)

// UnknownKey is one key of the config file that no setting reads, usually a
// misspelling. It is ignored, so the setting it was meant to change keeps its
// default.
type UnknownKey struct {
	// Path is the dotted YAML path of the key, such as
	// "sources.books.parser.skip_blank_amounts".
	Path string
	// Line is the 1-based line of the key in the file.
	Line int
	// DidYouMean is the closest known key at the same place, or "" when none
	// is close.
	DidYouMean string
}

// Message describes the key without its path.
func (k UnknownKey) Message() string {
	if k.DidYouMean == "" {
		return "unknown key, ignored"
	}
	return fmt.Sprintf("unknown key, ignored (did you mean %q?)", k.DidYouMean)
}

// Problem describes the key for a caller that refuses unknown keys, without
// its path.
func (k UnknownKey) Problem() string {
	if k.DidYouMean == "" {
		return "unknown key"
	}
	return fmt.Sprintf("unknown key (did you mean %q?)", k.DidYouMean)
}

// String returns the path and the message.
func (k UnknownKey) String() string { return k.Path + ": " + k.Message() }

// extensionPrefix marks top-level keys that are never reported, so a file can
// hold YAML anchors under a key of its own.
const extensionPrefix = "x-"

// mergeKey is the YAML key that merges another mapping into this one.
const mergeKey = "<<"

// findUnknownKeys returns the keys of a config document that Config does not
// have, in file order. data must already have decoded into a Config, which
// rules out invalid YAML and aliases that contain themselves.
func findUnknownKeys(data []byte) ([]UnknownKey, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 {
		return nil, nil
	}
	var found []UnknownKey
	walkKeys(doc.Content[0], reflect.TypeFor[Config](), "", &found)
	return found, nil
}

// walkKeys compares node with the type it decodes into and appends the keys
// the type does not have. Values of unknown keys are not walked.
func walkKeys(node *yaml.Node, t reflect.Type, path string, found *[]UnknownKey) {
	if node.Kind == yaml.AliasNode {
		node = node.Alias
	}
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch {
	case t.Kind() == reflect.Slice && node.Kind == yaml.SequenceNode:
		for i, item := range node.Content {
			walkKeys(item, t.Elem(), fmt.Sprintf("%s[%d]", path, i), found)
		}
	case t.Kind() == reflect.Map && node.Kind == yaml.MappingNode:
		for i := 0; i+1 < len(node.Content); i += 2 {
			key, value := node.Content[i], node.Content[i+1]
			if key.Value == mergeKey {
				walkMerged(value, t, path, found)
				continue
			}
			walkKeys(value, t.Elem(), joinPath(path, key.Value), found)
		}
	case t.Kind() == reflect.Struct && node.Kind == yaml.MappingNode:
		fields := yamlFields(t)
		for i := 0; i+1 < len(node.Content); i += 2 {
			key, value := node.Content[i], node.Content[i+1]
			if key.Value == mergeKey {
				walkMerged(value, t, path, found)
				continue
			}
			if field, ok := fields[key.Value]; ok {
				walkKeys(value, field, joinPath(path, key.Value), found)
				continue
			}
			if path == "" && strings.HasPrefix(key.Value, extensionPrefix) {
				continue
			}
			*found = append(*found, UnknownKey{
				Path: joinPath(path, key.Value), Line: key.Line, DidYouMean: closestKey(key.Value, t),
			})
		}
	}
}

// walkMerged walks the value of a merge key: one mapping, or a list of them,
// whose keys belong to the mapping that holds the merge key.
func walkMerged(value *yaml.Node, t reflect.Type, path string, found *[]UnknownKey) {
	if value.Kind == yaml.SequenceNode {
		for _, item := range value.Content {
			walkKeys(item, t, path, found)
		}
		return
	}
	walkKeys(value, t, path, found)
}

func joinPath(path, key string) string {
	if path == "" {
		return key
	}
	return path + "." + key
}

// yamlFields maps the YAML keys of struct type t to their field types.
func yamlFields(t reflect.Type) map[string]reflect.Type {
	fields := make(map[string]reflect.Type, t.NumField())
	for i := range t.NumField() {
		if name := yamlName(t.Field(i)); name != "" {
			fields[name] = t.Field(i).Type
		}
	}
	return fields
}

// yamlName returns the YAML key of a config field, or "" when the field is
// not read from YAML. Every config field that is carries a yaml tag.
func yamlName(f reflect.StructField) string {
	name, _, _ := strings.Cut(f.Tag.Get("yaml"), ",")
	if name == "-" {
		return ""
	}
	return name
}

// closestKey returns the key of t nearest to key by edit distance, or "" when
// none is near enough to be a likely misspelling. Ties keep field order.
func closestKey(key string, t reflect.Type) string {
	best, bestDistance := "", max(1, len(key)/4)+1
	for i := range t.NumField() {
		name := yamlName(t.Field(i))
		if name == "" {
			continue
		}
		if d := editDistance(strings.ToLower(key), name); d < bestDistance {
			best, bestDistance = name, d
		}
	}
	return best
}

// editDistance is the Levenshtein distance between a and b, in bytes.
func editDistance(a, b string) int {
	row := make([]int, len(b)+1)
	for j := range row {
		row[j] = j
	}
	for i := 1; i <= len(a); i++ {
		diagonal := row[0]
		row[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			next := min(row[j]+1, row[j-1]+1, diagonal+cost)
			diagonal, row[j] = row[j], next
		}
	}
	return row[len(b)]
}
