package typesense

import (
	"fmt"
	"strconv"
	"strings"
)

// The functions below build filter_by expressions. String values are quoted, so
// user input cannot add conditions of its own. Field names are written as given
// and must come from code, never from a request.

// Number is any type usable in a numeric filter.
type Number interface {
	~int | ~int8 | ~int16 | ~int32 | ~int64 | ~uint | ~uint8 | ~uint16 | ~uint32 | ~uint64 | ~float32 | ~float64
}

// quote wraps s in backticks. Typesense has no escape for a backtick inside a
// quoted value, so those become spaces.
func quote(s string) string {
	return "`" + strings.TrimSpace(strings.ReplaceAll(s, "`", " ")) + "`"
}

// Eq matches documents whose field is exactly value (ignoring case).
func Eq(field, value string) string { return field + ":=" + quote(value) }

// In matches documents whose field is exactly one of values. For an array field
// one common element is enough.
func In(field string, values ...string) string {
	quoted := make([]string, 0, len(values))
	for _, v := range values {
		if q := quote(v); q != "``" { // the server rejects an empty value
			quoted = append(quoted, q)
		}
	}
	return field + ":=[" + strings.Join(quoted, ",") + "]"
}

// Contains matches documents whose field contains the words of value.
func Contains(field, value string) string { return field + ":" + quote(value) }

// InNum is In for numbers.
func InNum[N Number](field string, values ...N) string {
	parts := make([]string, len(values))
	for i, v := range values {
		parts[i] = fmt.Sprint(v)
	}
	return field + ":=[" + strings.Join(parts, ",") + "]"
}

// Gte and Lte compare a number, bounds included.
func Gte[N Number](field string, v N) string { return field + ":>=" + fmt.Sprint(v) }
func Lte[N Number](field string, v N) string { return field + ":<=" + fmt.Sprint(v) }

// True matches a bool field that is true.
func True(field string) string { return field + ":=true" }

// NearMiles matches a geopoint within miles of lat, lng.
func NearMiles(field string, lat, lng, miles float64) string {
	f := func(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }
	return field + ":(" + f(lat) + ", " + f(lng) + ", " + f(miles) + " mi)"
}

// Nested applies conditions to the same element of an object[] field:
//
//	Nested("prices", Eq("type", "monthly"), Gte("amount", 100))
func Nested(field string, conditions ...string) string {
	return field + ".{" + And(conditions...) + "}"
}

// And joins conditions, skipping empty ones.
func And(conditions ...string) string { return join(" && ", conditions) }

// Or joins conditions in parentheses, skipping empty ones.
func Or(conditions ...string) string {
	if s := join(" || ", conditions); s != "" {
		return "(" + s + ")"
	}
	return ""
}

func join(sep string, conditions []string) string {
	kept := make([]string, 0, len(conditions))
	for _, c := range conditions {
		if c != "" {
			kept = append(kept, c)
		}
	}
	return strings.Join(kept, sep)
}
