package main

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"strconv"
	"testing"

	"github.com/UniformlyR4ndom/warpgate/internal/formfields"
)

// splitB64 mirrors the client: encode data as raw base64url, then cut the
// string into runs of the given lengths (the last field takes the remainder).
func splitB64(data []byte, lens []int) map[string][]string {
	s := base64.RawURLEncoding.EncodeToString(data)
	values := map[string][]string{}
	i, field := 0, 1
	for _, n := range lens {
		if i >= len(s) {
			break
		}
		end := min(i+n, len(s))
		values[formfields.FieldPrefix+strconv.Itoa(field)] = []string{s[i:end]}
		i, field = end, field+1
	}
	if i < len(s) {
		values[formfields.FieldPrefix+strconv.Itoa(field)] = []string{s[i:]}
	}
	if len(values) == 0 {
		values["f1"] = []string{""}
	}
	return values
}

func TestReassembleFieldsRoundTrip(t *testing.T) {
	for _, size := range []int{0, 1, 2, 3, 4, 5, 100, 1000, 4096} {
		data := make([]byte, size)
		if _, err := rand.Read(data); err != nil {
			t.Fatal(err)
		}
		// Uneven, non-4-aligned field boundaries.
		values := splitB64(data, []int{1, 2, 3, 7, 100, 333})
		values[formfields.MetaField] = []string{"ignored"}
		got, err := reassembleFields(values)
		if err != nil {
			t.Fatalf("size %d: %v", size, err)
		}
		if !bytes.Equal(got, data) {
			t.Fatalf("size %d: round trip mismatch", size)
		}
	}
}

func TestReassembleFieldsErrors(t *testing.T) {
	cases := map[string]map[string][]string{
		"no data fields": {formfields.MetaField: {"x"}},
		"gap":            {"f1": {"QQ"}, "f3": {"QQ"}},
		"unexpected":     {"f1": {"QQ"}, "x": {"QQ"}},
		"leading zero":   {"f1": {"QQ"}, "f01": {"QQ"}},
		"zero index":     {"f0": {"QQ"}},
		"repeated":       {"f1": {"QQ", "QQ"}},
		"bad base64":     {"f1": {"!!!!"}},
	}
	for name, values := range cases {
		if _, err := reassembleFields(values); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestReassembleFieldsTooMany(t *testing.T) {
	values := map[string][]string{}
	for i := 1; i <= formfields.MaxFields+1; i++ {
		values[formfields.FieldPrefix+strconv.Itoa(i)] = []string{"QQ"}
	}
	if _, err := reassembleFields(values); err == nil {
		t.Error("expected too-many-fields error")
	}
}
