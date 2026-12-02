// Package formfields holds the constants of the form-field upload wire
// format, shared by the server and wgcli so they can't drift. The browser
// keeps its own copy in web/app/lib/util.js. See "Uploads" in CLAUDE.md.
package formfields

// Wire field names: MetaField carries one chunk's metadata JSON, FieldPrefix+N
// (1-based) the base64url data.
const (
	MetaField   = "m"
	FieldPrefix = "f"
)

// A client splits each chunk's base64url into fields of a random length in
// [FieldMin, FieldMax], at most MaxFields of them per request. The hard
// ceiling is MaxFields*FieldMax base64url characters; a client that packs a
// chunk right up to it would have to make every field exactly FieldMax, so it
// packs only up to PostBytesMax, leaving room for the lengths to stay random.
const (
	FieldMin  = 100
	FieldMax  = 1000
	MaxFields = 512
)

// PostBytesMax is the most transform-output bytes a client packs into one
// request, half the hard ceiling so field lengths keep their spread; the
// splitter still guarantees no more than MaxFields fields for any chunk up to
// the hard ceiling.
func PostBytesMax() int64 { return int64(MaxFields) * FieldMax / 2 * 3 / 4 }
