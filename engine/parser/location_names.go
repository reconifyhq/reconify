package parser

import "context"

type locationNamesKey struct{}

// WithLocationNames returns a context in which a transaction read from an
// opened path reports names[path] as its location file. Callers that resolve
// configured patterns to absolute paths use it to report the file as the user
// configured or passed it.
func WithLocationNames(ctx context.Context, names map[string]string) context.Context {
	if len(names) == 0 {
		return ctx
	}
	return context.WithValue(ctx, locationNamesKey{}, names)
}

// LocationFile returns the location file reported for rows read from path.
func LocationFile(ctx context.Context, path string) string {
	if names, ok := ctx.Value(locationNamesKey{}).(map[string]string); ok {
		if name, ok := names[path]; ok {
			return name
		}
	}
	return path
}
