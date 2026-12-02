package dbq

import (
	"encoding/json"
	"math"
	"math/big"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stringer struct{ s string }

func (s stringer) String() string { return s.s }

// Every value form Normalize shapes: what a driver hands over and what the
// model reads.
func TestNormalize(t *testing.T) {
	t.Parallel()
	msk := time.FixedZone("MSK", 3*3600)
	at := time.Date(2026, 9, 2, 15, 4, 5, 0, msk)
	i32 := int32(7)
	var nilPtr *int32

	cases := map[string]struct{ in, want any }{
		"nil":             {nil, nil},
		"int":             {int64(42), int64(42)},
		"float":           {3.5, 3.5},
		"bool":            {true, true},
		"string":          {"x", "x"},
		"json number":     {json.Number("1.50"), json.Number("1.50")},
		"bytes":           {[]byte("hi"), "aGk="},
		"time keeps zone": {at, "2026-09-02T15:04:05+03:00"},
		"time with nano":  {at.Add(1500 * time.Microsecond), "2026-09-02T15:04:05.0015+03:00"},
		"time pointer":    {&at, "2026-09-02T15:04:05+03:00"},
		"nil time":        {(*time.Time)(nil), nil},
		"big int":         {big.NewInt(1234567890123456789), "1234567890123456789"},
		"decimal-like":    {stringer{"12.340"}, "12.340"},
		"ip":              {net.ParseIP("10.0.0.1"), "10.0.0.1"},
		"pointer":         {&i32, int32(7)},
		"nil pointer":     {nilPtr, nil},
		"typed slice":     {[]int32{1, 2}, []any{int32(1), int32(2)}},
		"nil slice":       {[]string(nil), nil},
		"nested":          {[]any{[]byte("a"), at}, []any{"YQ==", "2026-09-02T15:04:05+03:00"}},
		"map":             {map[string]int{"a": 1}, map[string]any{"a": 1}},
		"raw json":        {json.RawMessage(`{"k":[1]}`), map[string]any{"k": []any{float64(1)}}},
		"nan":             {math.NaN(), "NaN"},
		"inf":             {math.Inf(1), "Infinity"},
		"neg inf":         {float32(math.Inf(-1)), "-Infinity"},
		"typed nil big":   {(*big.Int)(nil), nil},
		"max uint64":      {uint64(math.MaxUint64), uint64(math.MaxUint64)},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := Normalize(tc.in)
			assert.Equal(t, tc.want, got)
			_, err := json.Marshal(got)
			require.NoError(t, err, "whatever comes out has to encode")
		})
	}
}

// The column type decides how a time is written. The values are what
// clickhouse-go hands over for a server in Moscow: a Date at midnight in the
// server's zone, a DateTime in the column's; and go-pg for a timestamptz — in
// the session's zone, a timestamp — in UTC.
func TestNormalizeAs(t *testing.T) {
	t.Parallel()
	msk := time.FixedZone("MSK", 3*3600)
	day := time.Date(2026, 11, 30, 0, 0, 0, 0, msk)
	at := time.Date(2026, 12, 1, 12, 0, 0, 0, msk)
	// Moscow's local mean time, what tzdata gives the zone before 1919.
	lmt := time.FixedZone("LMT", 2*3600+30*60+17)
	old := time.Date(1900, 1, 1, 0, 0, 0, 0, lmt)

	cases := map[string]struct {
		dbType string
		in     any
		want   any
	}{
		"date is its day, not the evening before": {"Date", day, "2026-11-30"},
		"date32":                        {"Date32", day, "2026-11-30"},
		"nullable date":                 {"Nullable(Date)", &day, "2026-11-30"},
		"null date":                     {"Nullable(Date)", (*time.Time)(nil), nil},
		"low cardinality nullable date": {"LowCardinality(Nullable(Date))", &day, "2026-11-30"},
		"array of dates":                {"Array(Date)", []time.Time{day}, []any{"2026-11-30"}},
		"array of nullable dates":       {"Array(Nullable(Date))", []*time.Time{&day, nil}, []any{"2026-11-30", nil}},
		"date in a tuple keeps its day": {"Tuple(Date, String)", []any{day, "x"}, []any{"2026-11-30T00:00:00+03:00", "x"}},
		"datetime in the column's zone": {"DateTime('Europe/Moscow')", at, "2026-12-01T12:00:00+03:00"},
		"datetime in utc":               {"DateTime('UTC')", at.UTC(), "2026-12-01T09:00:00Z"},
		"datetime64":                    {"DateTime64(3, 'Europe/Moscow')", at.Add(123 * time.Millisecond), "2026-12-01T12:00:00.123+03:00"},
		"nullable datetime":             {"Nullable(DateTime('Europe/Moscow'))", &at, "2026-12-01T12:00:00+03:00"},
		"timestamptz in the session's":  {"timestamp with time zone", at, "2026-12-01T12:00:00+03:00"},
		"timestamp as go-pg reads it":   {"timestamp without time zone", time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC), "2026-12-01T12:00:00Z"},
		"offset with seconds is in utc": {"DateTime64(3, 'Europe/Moscow')", old, "1899-12-31T21:29:43Z"},
		"old date32 keeps its day":      {"Date32", old, "1900-01-01"},
		"map keyed by date":             {"Map(Date, UInt64)", map[time.Time]uint64{day: 2}, map[string]any{"2026-11-30T00:00:00+03:00": uint64(2)}},
		"not a date":                    {"Int64", int64(5), int64(5)},
		"no type":                       {"", at, "2026-12-01T12:00:00+03:00"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := NormalizeAs(tc.in, tc.dbType)
			assert.Equal(t, tc.want, got)
			_, err := json.Marshal(got)
			require.NoError(t, err, "whatever comes out has to encode")
		})
	}
}
