package convert

import (
	"strconv"
	"strings"
)

// ToBool parses client-supplied values without failing: bools as-is,
// numbers as non-zero, and strings via strconv.ParseBool ("1", "t", "true",
// ...) or as a non-zero number. Anything else is false.
// Use this instead of lib.ToBool, which log.Fatal()s (killing the process)
// on input it cannot parse.
func ToBool(v any) bool {
	switch b := v.(type) {
	case nil:
		return false
	case bool:
		return b
	case string:
		s := strings.TrimSpace(b)
		if parsed, err := strconv.ParseBool(s); err == nil {
			return parsed
		}
		f, err := strconv.ParseFloat(s, 64)
		return err == nil && f != 0
	case float64:
		return b != 0
	case float32:
		return b != 0
	case int:
		return b != 0
	case int8:
		return b != 0
	case int16:
		return b != 0
	case int32:
		return b != 0
	case int64:
		return b != 0
	case uint:
		return b != 0
	case uint8:
		return b != 0
	case uint16:
		return b != 0
	case uint32:
		return b != 0
	case uint64:
		return b != 0
	}
	return false
}
