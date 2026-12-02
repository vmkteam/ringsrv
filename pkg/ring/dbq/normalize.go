package dbq

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"reflect"
	"strings"
	"time"
)

// Normalize turns a driver value into what travels in JSON: numbers as
// numbers, decimals as strings so no digit is lost, time as RFC 3339 in the
// zone the driver gave it, bytes as base64, nil as null, and arrays and maps
// recursively. A pointer — a Nullable column in ClickHouse — is
// followed; anything with a String method and no better shape (a decimal,
// a UUID, an IP) is its string.
//
// Time keeps its zone: the ClickHouse driver places a DateTime in the
// column's zone and a Date at midnight in the server's, PostgreSQL a
// timestamptz in the session's. Turned to UTC, a Date of a server east of
// Greenwich reads as the day before and an hour of the day is not the one
// the data was written in.
func Normalize(v any) any {
	return normalize(v, time.RFC3339Nano)
}

// NormalizeAs is Normalize for a value of a column of the DBMS type dbType:
// a calendar date — ClickHouse Date or Date32, also inside Nullable,
// LowCardinality or Array — is its day, 2006-01-02, with no midnight and no
// zone to misread.
func NormalizeAs(v any, dbType string) any {
	if isDateType(dbType) {
		return normalize(v, time.DateOnly)
	}
	return normalize(v, time.RFC3339Nano)
}

// isDateType reports whether dbType is a calendar date. PostgreSQL's date
// is not here: go-pg hands it over as the server's text, 2006-01-02 already.
func isDateType(dbType string) bool {
	t := dbType
	for {
		inner, ok := unwrapType(t)
		if !ok {
			break
		}
		t = inner
	}
	return t == "Date" || t == "Date32"
}

// unwrapType is the type inside Nullable(…), LowCardinality(…) or Array(…).
func unwrapType(t string) (string, bool) {
	for _, w := range [...]string{"Nullable(", "LowCardinality(", "Array("} {
		if rest, ok := strings.CutPrefix(t, w); ok {
			if inner, ok := strings.CutSuffix(rest, ")"); ok {
				return inner, true
			}
		}
	}
	return t, false
}

// normalize is Normalize with the layout time is written in.
func normalize(v any, layout string) any {
	// A typed nil — a Nullable column the driver hands over as a nil
	// pointer of its type — is null before it is anything else.
	if rv := reflect.ValueOf(v); rv.Kind() == reflect.Pointer && rv.IsNil() {
		return nil
	}
	switch t := v.(type) {
	case nil:
		return nil
	case float64:
		return finite(t)
	case float32:
		return finite(float64(t))
	case bool, string, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, json.Number:
		return t
	case []byte:
		return base64.StdEncoding.EncodeToString(t)
	case time.Time:
		return formatTime(t, layout)
	case *time.Time:
		// Before the String method below: *time.Time has one, and its
		// "2006-01-02 15:04:05 -0700 MST" is not the shape of time here.
		return formatTime(*t, layout)
	case *big.Int, *big.Float, *big.Rat:
		return fmt.Sprint(t)
	case json.RawMessage:
		var out any
		if err := json.Unmarshal(t, &out); err == nil {
			return out
		}
		return string(t)
	case []any:
		out := make([]any, len(t))
		for i, item := range t {
			out[i] = normalize(item, layout)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, item := range t {
			out[k] = normalize(item, layout)
		}
		return out
	}

	return normalizeReflect(v, layout)
}

// formatTime writes t in its zone. An offset with seconds in it — local mean
// time, which tzdata gives most zones before the 1920s, +02:30:17 for Moscow —
// has no RFC 3339 form: the seconds would be dropped and the instant moved
// with them, so such a time is written in UTC. A date keeps its day whatever
// the offset.
func formatTime(t time.Time, layout string) string {
	if _, offset := t.Zone(); offset%60 != 0 && layout != time.DateOnly {
		t = t.UTC()
	}
	return t.Format(layout)
}

// mapKey is a map key as a JSON object names it: a time — a Map(Date, …) in
// ClickHouse — in the shape of every other time here, anything else as fmt
// prints it.
func mapKey(k any, layout string) string {
	if t, ok := k.(time.Time); ok {
		return formatTime(t, layout)
	}
	return fmt.Sprint(k)
}

// finite keeps a float as a number when JSON can carry it and names it
// otherwise: NaN and the infinities have no JSON form, and one of them in
// a cell must not cost the whole answer.
func finite(f float64) any {
	switch {
	case math.IsNaN(f):
		return "NaN"
	case math.IsInf(f, 1):
		return "Infinity"
	case math.IsInf(f, -1):
		return "-Infinity"
	default:
		return f
	}
}

// normalizeReflect handles what the type switch could not name: a pointer
// or interface is followed, a named type with a String method — a decimal,
// a UUID, an IP — is its string whatever it is made of underneath, and a
// typed slice or map is walked.
func normalizeReflect(v any, layout string) any {
	rv := reflect.ValueOf(v)
	if rv.Kind() == reflect.Pointer || rv.Kind() == reflect.Interface {
		if rv.IsNil() {
			return nil
		}
		if s, ok := v.(fmt.Stringer); ok {
			return s.String()
		}
		return normalize(rv.Elem().Interface(), layout)
	}
	if s, ok := v.(fmt.Stringer); ok {
		return s.String()
	}
	if rv.Kind() == reflect.Slice || rv.Kind() == reflect.Array {
		if rv.Kind() == reflect.Slice && rv.IsNil() {
			return nil
		}
		out := make([]any, rv.Len())
		for i := range rv.Len() {
			out[i] = normalize(rv.Index(i).Interface(), layout)
		}
		return out
	}
	if rv.Kind() == reflect.Map {
		out := make(map[string]any, rv.Len())
		for _, k := range rv.MapKeys() {
			out[mapKey(k.Interface(), layout)] = normalize(rv.MapIndex(k).Interface(), layout)
		}
		return out
	}
	return v
}
