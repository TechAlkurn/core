package message

import (
	"math"

	"github.com/TechAlkurn/core/lib"
)

// toUint reads a number from decoded JSON, where it is a float64 or a string.
// lib.ToUint32/ToUint64 return 0 for a float64 of a million or more: they parse
// its printed form, "1.79e+12".
func toUint(value any) uint64 {
	if number, ok := value.(float64); ok {
		if number < 0 || number >= math.MaxUint64 {
			return 0
		}
		return uint64(number)
	}
	return lib.ToUint64(value)
}

// toID reads an id column (int unsigned); anything out of range is 0.
func toID(value any) uint32 {
	if id := toUint(value); id <= math.MaxUint32 {
		return uint32(id)
	}
	return 0
}

// toIDs reads a list of ids, dropping zero and invalid ones.
func toIDs(value any) []uint32 {
	list, _ := value.([]any)
	ids := make([]uint32, 0, len(list))
	for _, item := range list {
		if id := toID(item); id != 0 {
			ids = append(ids, id)
		}
	}
	return ids
}

// pick copies the named fields that are present. Values become an id for
// item_id and a string for the rest, or nil, so nothing else from the request
// reaches the database.
func pick(fields map[string]any, keys ...string) map[string]any {
	values := map[string]any{}
	for _, key := range keys {
		value, ok := fields[key]
		if !ok {
			continue
		}
		values[key] = nil
		if key == "item_id" {
			if id := toID(value); id != 0 {
				values[key] = id
			}
		} else if text, ok := value.(string); ok {
			values[key] = text
		}
	}
	return values
}
