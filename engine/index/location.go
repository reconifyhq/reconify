//nolint:staticcheck // Domain aliases keep package-internal signatures readable.
package index

import (
	. "github.com/reconifyhq/reconify/engine/domain"
)

// locationOrigin is the file and sheet shared by every row of one input.
type locationOrigin struct {
	id    int64
	file  string
	sheet string
}

// locationOrigins interns row origins so a bucket holds one pointer instead
// of two strings. Inputs are read sequentially, so the last origin is checked
// before the map.
type locationOrigins struct {
	last  *locationOrigin
	byKey map[[2]string]*locationOrigin
	list  []*locationOrigin
}

func (o *locationOrigins) intern(loc Location) *locationOrigin {
	if loc.File == "" && loc.Sheet == "" {
		return nil
	}
	if o.last != nil && o.last.file == loc.File && o.last.sheet == loc.Sheet {
		return o.last
	}
	key := [2]string{loc.File, loc.Sheet}
	origin, ok := o.byKey[key]
	if !ok {
		if o.byKey == nil {
			o.byKey = make(map[[2]string]*locationOrigin)
		}
		origin = &locationOrigin{id: int64(len(o.list)), file: loc.File, sheet: loc.Sheet}
		o.byKey[key] = origin
		o.list = append(o.list, origin)
	}
	o.last = origin
	return origin
}

// byID returns the origin stored under id, or nil for rows without one.
func (o *locationOrigins) byID(id int64) *locationOrigin {
	if id < 0 || id >= int64(len(o.list)) {
		return nil
	}
	return o.list[id]
}

// originID is the value stored for origin in the disk index.
func originID(origin *locationOrigin) int64 {
	if origin == nil {
		return -1
	}
	return origin.id
}

func (b *bucket) location() Location {
	loc := Location{Row: int(b.row), Line: int(b.line)}
	if b.origin != nil {
		loc.File = b.origin.file
		loc.Sheet = b.origin.sheet
	}
	return loc
}
