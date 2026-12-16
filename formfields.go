package main

import (
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/UniformlyR4ndom/warpgate/internal/formfields"
)

// reassembleFields concatenates the values of fields f1..fN (strictly
// contiguous from 1, each present exactly once, with no other fields besides
// m) in numeric order and base64url-decodes the result into one chunk's
// transform output.
func reassembleFields(values map[string][]string) ([]byte, error) {
	n := 0
	for name, vs := range values {
		if name == formfields.MetaField {
			continue
		}
		idx, ok := parseFieldIndex(name)
		if !ok {
			return nil, fmt.Errorf("unexpected field %q", name)
		}
		if len(vs) != 1 {
			return nil, fmt.Errorf("field %q repeated", name)
		}
		if idx > n {
			n = idx
		}
	}
	if n == 0 {
		return nil, errors.New("no data fields")
	}
	if n > formfields.MaxFields {
		return nil, fmt.Errorf("too many fields (%d > %d)", n, formfields.MaxFields)
	}
	var b strings.Builder
	for i := 1; i <= n; i++ {
		vs, ok := values[formfields.FieldPrefix+strconv.Itoa(i)]
		if !ok {
			return nil, fmt.Errorf("missing field %s%d", formfields.FieldPrefix, i)
		}
		b.WriteString(vs[0])
	}
	data, err := base64.RawURLEncoding.DecodeString(b.String())
	if err != nil {
		return nil, fmt.Errorf("decoding fields: %w", err)
	}
	return data, nil
}

// parseFieldIndex returns the 1-based index of a data field named f<idx>.
// A missing prefix, empty, leading-zero or non-positive number is not a data
// field, so each index has exactly one spelling.
func parseFieldIndex(name string) (int, bool) {
	num, ok := strings.CutPrefix(name, formfields.FieldPrefix)
	if !ok || num == "" {
		return 0, false
	}
	if len(num) > 1 && num[0] == '0' {
		return 0, false
	}
	idx, err := strconv.Atoi(num)
	if err != nil || idx < 1 {
		return 0, false
	}
	return idx, true
}
