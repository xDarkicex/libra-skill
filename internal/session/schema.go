package session

import (
	"fmt"
	"math"
	"reflect"
	"strings"

	"github.com/xDarkicex/libra-skill/internal/model"
)

// ValidateJSONSchema validates value against a JSON Schema document (object,
// array, string, number, integer, boolean, null, required, properties, items,
// enum). Returns an empty slice when valid.
func ValidateJSONSchema(schema *model.JSONSchema, value any) []string {
	if schema == nil || len(*schema) == 0 {
		return nil
	}
	return validateValue("$", map[string]any(*schema), value)
}

func validateValue(path string, schema map[string]any, value any) []string {
	var errs []string
	if wantType, ok := schema["type"].(string); ok {
		if !matchesJSONType(wantType, value) {
			return []string{fmt.Sprintf("%s: expected type %s", path, wantType)}
		}
	}
	if enumVals, ok := schema["enum"].([]any); ok {
		if !inSlice(value, enumVals) {
			errs = append(errs, fmt.Sprintf("%s: value not in enum", path))
		}
	}
	if obj, ok := value.(map[string]any); ok {
		errs = append(errs, validateObject(path, schema, obj)...)
	}
	if arr, ok := value.([]any); ok {
		errs = append(errs, validateArray(path, schema, arr)...)
	}
	return errs
}

func validateObject(path string, schema map[string]any, obj map[string]any) []string {
	var errs []string
	for _, req := range stringSliceField(schema, "required") {
		if _, exists := obj[req]; !exists {
			errs = append(errs, fmt.Sprintf("%s.%s: required field missing", path, req))
		}
	}
	props, ok := schema["properties"].(map[string]any)
	if !ok {
		return errs
	}
	for key, subRaw := range props {
		val, exists := obj[key]
		if !exists {
			continue
		}
		if subSchema, ok := subRaw.(map[string]any); ok {
			errs = append(errs, validateValue(path+"."+key, subSchema, val)...)
		}
	}
	return errs
}

func validateArray(path string, schema map[string]any, arr []any) []string {
	itemSchema, ok := schema["items"].(map[string]any)
	if !ok {
		return nil
	}
	var errs []string
	for i, elem := range arr {
		errs = append(errs, validateValue(fmt.Sprintf("%s[%d]", path, i), itemSchema, elem)...)
	}
	return errs
}

func matchesJSONType(want string, v any) bool {
	switch want {
	case "null":
		return v == nil
	case "boolean":
		_, ok := v.(bool)
		return ok
	case "string":
		_, ok := v.(string)
		return ok
	case "number":
		_, ok := toFloat64(v)
		return ok
	case "integer":
		f, ok := toFloat64(v)
		return ok && math.Trunc(f) == f
	case "array":
		_, ok := v.([]any)
		return ok
	case "object":
		_, ok := v.(map[string]any)
		return ok
	default:
		return true
	}
}

func stringSliceField(m map[string]any, key string) []string {
	raw, ok := m[key]
	if !ok {
		return nil
	}
	if ss, ok := raw.([]string); ok {
		return ss
	}
	arr, ok := raw.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, item := range arr {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// EvalPredicate evaluates one bounded v1 branch predicate against a node's
// structured result (§7.2).
func EvalPredicate(pred *model.Predicate, result any) bool {
	if pred == nil {
		return false
	}
	val, exists := lookupField(result, pred.Field)
	if pred.Op == model.PredicateExists {
		return evalExists(exists, pred.Value)
	}
	if !exists {
		return false
	}
	return evalOperator(pred.Op, val, pred.Value)
}

func evalExists(exists bool, want any) bool {
	if b, ok := want.(bool); ok {
		return exists == b
	}
	return exists
}

func evalOperator(op model.PredicateOp, actual any, expected any) bool {
	switch op {
	case model.PredicateEq:
		return valuesEqual(actual, expected)
	case model.PredicateNe:
		return !valuesEqual(actual, expected)
	case model.PredicateIn:
		if arr, ok := expected.([]any); ok {
			return inSlice(actual, arr)
		}
		return false
	default:
		return evalNumericOp(op, actual, expected)
	}
}

func evalNumericOp(op model.PredicateOp, actual any, expected any) bool {
	a, okA := toFloat64(actual)
	b, okB := toFloat64(expected)
	if !okA || !okB {
		return false
	}
	switch op {
	case model.PredicateGt:
		return a > b
	case model.PredicateGte:
		return a >= b
	case model.PredicateLt:
		return a < b
	case model.PredicateLte:
		return a <= b
	}
	return false
}

func lookupField(root any, path string) (any, bool) {
	cur := root
	for _, part := range strings.Split(path, ".") {
		obj, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		next, exists := obj[part]
		if !exists {
			return nil, false
		}
		cur = next
	}
	return cur, true
}

func valuesEqual(a any, b any) bool {
	if fa, okA := toFloat64(a); okA {
		if fb, okB := toFloat64(b); okB {
			return fa == fb
		}
	}
	return reflect.DeepEqual(a, b)
}

func inSlice(target any, list []any) bool {
	for _, item := range list {
		if valuesEqual(target, item) {
			return true
		}
	}
	return false
}

func toFloat64(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case int32:
		return float64(n), true
	default:
		return 0, false
	}
}
