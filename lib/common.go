package lib

import (
	"fmt"
	"os"
	"reflect"
	"strings"
)

func PrimaryKey(model any) map[string]string {
	primaryKey := make(map[string]string) // Initialize the map
	valueOf := reflect.ValueOf(model)
	if valueOf.Kind() == reflect.Ptr {
		valueOf = valueOf.Elem()
	}
	if valueOf.Kind() == reflect.Struct {
		for i := 0; i < valueOf.NumField(); i++ {
			field := valueOf.Type().Field(i)

			if tag, ok := field.Tag.Lookup("gorm"); ok {
				if strings.Contains(tag, "primaryKey") {
					if tagKey, ok := field.Tag.Lookup("json"); ok {
						primaryKey[tagKey] = field.Name
					}
				}
			}
		}
	}
	return primaryKey
}

func Attributes(model any) map[string]any {
	fieldsKey := make(map[string]any) // Initialize the map
	valueOf := reflect.ValueOf(model)
	if valueOf.Kind() == reflect.Ptr {
		valueOf = valueOf.Elem()
	}
	if valueOf.Kind() == reflect.Struct {
		for i := 0; i < valueOf.NumField(); i++ {
			field := valueOf.Type().Field(i)
			if tagKey, ok := field.Tag.Lookup("json"); ok {
				fieldsKey[tagKey] = field.Name
			}
		}
	}
	return fieldsKey
}

func AttributeType(model any) map[string]any {
	fieldsKey := make(map[string]any) // Initialize the map
	valueOf := reflect.ValueOf(model)
	if valueOf.Kind() == reflect.Ptr {
		valueOf = valueOf.Elem()
	}
	if valueOf.Kind() == reflect.Struct {
		for i := 0; i < valueOf.NumField(); i++ {
			field := valueOf.Type().Field(i)
			if tagKey, ok := field.Tag.Lookup("json"); ok {
				fieldsKey[tagKey] = field.Type
			}
		}
	}
	return fieldsKey
}

func DirtyAttributes(model any, attributes map[string]any) map[string]any {
	modelAttributes := Attributes(model)
	keyAttributes := []string{}
	for key := range modelAttributes {
		keyAttributes = append(keyAttributes, key)
	}
	mapAttributes := make(map[string]any)
	for key := range attributes {
		if InArray(key, keyAttributes) {
			mapAttributes[key] = attributes[key]
		}
	}
	return mapAttributes
}

func ValidationAuthclient(source, sourceId string) bool {
	return true
}

func Pluck(slice interface{}, fieldName string) []interface{} {
	// Ensure the input is a slice
	sliceValue := reflect.ValueOf(slice)
	if sliceValue.Kind() != reflect.Slice {
		panic("Pluck: first argument must be a slice")
	}
	// Prepare a result slice
	result := make([]interface{}, 0, sliceValue.Len())
	// Iterate over the slice
	for i := 0; i < sliceValue.Len(); i++ {
		// Get the element of the slice
		item := sliceValue.Index(i)
		// Ensure the element is a struct or a pointer to a struct
		if item.Kind() == reflect.Ptr {
			item = item.Elem()
		}
		if item.Kind() != reflect.Struct {
			panic("Pluck: slice elements must be structs or pointers to structs")
		}
		// Extract the field value
		fieldValue := item.FieldByName(fieldName)
		if !fieldValue.IsValid() {
			panic("Pluck: field '" + fieldName + "' does not exist in struct")
		}
		// Append the field value to the result
		result = append(result, fieldValue.Interface())
	}

	return result
}

func DefaultEnv(key, val string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return val
}

func Wrap[T any](fn func() (T, error)) func() (any, error) {
	return func() (any, error) {
		return fn()
	}
}

// jsonTagsCondition builds "JSON_SEARCH(col,'one',?) IS NOT NULL OR ..." for
// each space-separated tag, with the tags as bound args.
func JsonTagsCondition(column, tags string) (string, []any) {
	conds := []string{}
	args := []any{}
	for _, tag := range strings.Fields(tags) {
		conds = append(conds, fmt.Sprintf("JSON_SEARCH(%s, 'one', ?) IS NOT NULL", column))
		args = append(args, tag)
	}
	return strings.Join(conds, " OR "), args
}

// csvValues splits a comma-separated query value, dropping empty entries.
func CsvValues(v string) []string {
	out := []string{}
	for _, s := range strings.Split(v, ",") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}
