package session

import (
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/xDarkicex/libra-skill/internal/model"
)

// ValidateJSONSchema validates value against a JSON Schema document (object,
// array, string, number, integer, boolean, null, required, properties,
// additionalProperties: false, items,
// minItems, minLength, pattern, enum, const, not, allOf, anyOf, if/then/else). Returns an empty
// slice when valid.
func ValidateJSONSchema(schema *model.JSONSchema, value any) []string {
	if schema == nil || len(*schema) == 0 {
		return nil
	}
	return validateValue("$", map[string]any(*schema), value)
}

func validateValue(path string, schema map[string]any, value any) []string {
	if wantType, ok := schema["type"].(string); ok {
		if !matchesJSONType(wantType, value) {
			return []string{fmt.Sprintf("%s: expected type %s", path, wantType)}
		}
	}
	var errs []string
	errs = append(errs, validateScalarConstraints(path, schema, value)...)
	if obj, ok := value.(map[string]any); ok {
		errs = append(errs, validateObject(path, schema, obj)...)
	}
	if arr, ok := value.([]any); ok {
		errs = append(errs, validateArray(path, schema, arr)...)
	}
	errs = append(errs, validateSchemaCombinators(path, schema, value)...)
	return errs
}

func validateScalarConstraints(path string, schema map[string]any, value any) []string {
	var errs []string
	if enumVals, ok := schema["enum"].([]any); ok {
		if !inSlice(value, enumVals) {
			errs = append(errs, fmt.Sprintf("%s: value not in enum", path))
		}
	}
	if wantConst, hasConst := schema["const"]; hasConst {
		if !valuesEqual(value, wantConst) {
			errs = append(errs, fmt.Sprintf("%s: value does not match const %v", path, wantConst))
		}
	}
	if str, ok := value.(string); ok {
		errs = append(errs, validateStringConstraints(path, schema, str)...)
	}
	return errs
}

func validateStringConstraints(path string, schema map[string]any, value string) []string {
	var errs []string
	if min, ok := toFloat64(schema["minLength"]); ok && float64(utf8.RuneCountInString(value)) < min {
		errs = append(errs, fmt.Sprintf("%s: expected at least %g characters", path, min))
	}
	if pattern, ok := schema["pattern"].(string); ok {
		matches, err := regexp.MatchString(pattern, value)
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: invalid schema pattern %q", path, pattern))
		} else if !matches {
			errs = append(errs, fmt.Sprintf("%s: value does not match pattern %q", path, pattern))
		}
	}
	return errs
}

func validateSchemaCombinators(path string, schema map[string]any, value any) []string {
	var errs []string
	if notSub, ok := schema["not"].(map[string]any); ok {
		if len(validateValue(path, notSub, value)) == 0 {
			errs = append(errs, fmt.Sprintf("%s: value must not match negated schema", path))
		}
	}
	if allRaw, ok := schema["allOf"].([]any); ok {
		for _, subRaw := range allRaw {
			if sub, ok := subRaw.(map[string]any); ok {
				errs = append(errs, validateValue(path, sub, value)...)
			}
		}
	}
	if anyRaw, ok := schema["anyOf"].([]any); ok {
		if !matchesAnySubschema(path, anyRaw, value) {
			errs = append(errs, fmt.Sprintf("%s: value matches none of anyOf schemas", path))
		}
	}
	errs = append(errs, validateConditionalSchema(path, schema, value)...)
	return errs
}

func matchesAnySubschema(path string, subs []any, value any) bool {
	for _, subRaw := range subs {
		sub, ok := subRaw.(map[string]any)
		if ok && len(validateValue(path, sub, value)) == 0 {
			return true
		}
	}
	return false
}

func validateConditionalSchema(path string, schema map[string]any, value any) []string {
	ifSub, ok := schema["if"].(map[string]any)
	if !ok {
		return nil
	}
	if len(validateValue(path, ifSub, value)) == 0 {
		if thenSub, ok := schema["then"].(map[string]any); ok {
			return validateValue(path, thenSub, value)
		}
		return nil
	}
	if elseSub, ok := schema["else"].(map[string]any); ok {
		return validateValue(path, elseSub, value)
	}
	return nil
}

func validateObject(path string, schema map[string]any, obj map[string]any) []string {
	var errs []string
	for _, req := range stringSliceField(schema, "required") {
		if _, exists := obj[req]; !exists {
			errs = append(errs, fmt.Sprintf("%s.%s: required field missing", path, req))
		}
	}
	props, _ := schema["properties"].(map[string]any)
	for key, subRaw := range props {
		val, exists := obj[key]
		if !exists {
			continue
		}
		if subSchema, ok := subRaw.(map[string]any); ok {
			errs = append(errs, validateValue(path+"."+key, subSchema, val)...)
		}
	}
	return append(errs, validateAdditionalProperties(path, schema, obj, props)...)
}

func validateAdditionalProperties(path string, schema, obj, props map[string]any) []string {
	allowed, configured := schema["additionalProperties"].(bool)
	if !configured || allowed {
		return nil
	}
	var errs []string
	for key := range obj {
		if _, declared := props[key]; !declared {
			errs = append(errs, fmt.Sprintf("%s.%s: additional property is not allowed", path, key))
		}
	}
	slices.Sort(errs)
	return errs
}

func validateArray(path string, schema map[string]any, arr []any) []string {
	var errs []string
	if minRaw, ok := schema["minItems"]; ok {
		if minItems, ok := toFloat64(minRaw); ok && float64(len(arr)) < minItems {
			errs = append(errs, fmt.Sprintf("%s: expected at least %d item(s), got %d", path, int(minItems), len(arr)))
		}
	}
	itemSchema, ok := schema["items"].(map[string]any)
	if !ok {
		return errs
	}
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
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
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
