package mcpapi

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"strconv"
)

// DecodeReceiptShape strictly decodes the formal receipt's JSON object.
// Every numeric field in both formal contracts is a Go integer. Preserve
// signed 64-bit values for schema enum and uniqueItems comparisons, rather
// than round-tripping through float64 or letting arbitrary exponents reach
// the schema validator's big-number operations.
func DecodeReceiptShape(raw []byte) (map[string]any, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '{' || !jsontext.Value(raw).IsValid() {
		return nil, errors.New("expected one strict JSON object without duplicate members")
	}
	var shape map[string]any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&shape); err != nil {
		return nil, err
	}
	if err := normalizeReceiptIntegers(shape, "$", 0); err != nil {
		return nil, err
	}
	return shape, nil
}

// Real receipt schema has fewer than ten object/array nesting levels.
// Bound normalization work and diagnostics before constructing longer paths;
// malformed untrusted members cannot multiply allocations by nesting.
func normalizeReceiptIntegers(shape any, path string, depth int) error {
	const maxDepth = 32
	const maxPath = 512
	if depth > maxDepth {
		return errors.New("receipt nesting exceeds 32 levels")
	}

	convert := func(v any, name string) (any, error) {
		if n, ok := v.(json.Number); ok {
			// This contract stores integer fields exactly; decimals,
			// exponent notation and overflow are not typed receipt values.
			i, err := strconv.ParseInt(n.String(), 10, 64)
			if err != nil {
				return nil, fmt.Errorf("%s: expected a signed 64-bit JSON integer", name)
			}
			return i, nil
		}
		return v, normalizeReceiptIntegers(v, name, depth+1)
	}
	switch values := shape.(type) {
	case map[string]any:
		for key, value := range values {
			if len(path)+1+len(key) > maxPath {
				return errors.New("receipt field path exceeds 512 bytes")
			}
			v, err := convert(value, path+"."+key)
			if err != nil {
				return err
			}
			values[key] = v
		}
	case []any:
		for i, value := range values {
			index := "[" + strconv.Itoa(i) + "]"
			if len(path)+len(index) > maxPath {
				return errors.New("receipt field path exceeds 512 bytes")
			}
			v, err := convert(value, path+index)
			if err != nil {
				return err
			}
			values[i] = v
		}
	}
	return nil
}
