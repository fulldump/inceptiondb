package apicollectionv1

import (
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/SierraSoftworks/connor"
)

// ErrInvalidFilter is the error of a query whose filter cannot be evaluated,
// for example because it uses an operator that does not exist: a mistake of
// the request (400). An unknown operator used to match no document, which
// looked like "no data".
var ErrInvalidFilter = errors.New("invalid filter")

type invalidFilterError struct{ message string }

func (e *invalidFilterError) Error() string { return e.message }

func (e *invalidFilterError) Unwrap() error { return ErrInvalidFilter }

// filterAliases are accepted as other names of connor operators: the names
// most databases use for "greater/less than or equal".
var filterAliases = map[string]string{
	"gte": "ge",
	"lte": "le",
}

// filterOperators are the operators a filter may use (without "$"): the
// ones connor registers plus the aliases.
var filterOperators = map[string]bool{
	"and": true, "or": true,
	"eq": true, "ne": true,
	"gt": true, "ge": true, "lt": true, "le": true,
	"in": true, "nin": true,
	"contains": true,
}

func init() {
	for alias, target := range filterAliases {
		connor.Register(&aliasOperator{name: alias, target: target})
		filterOperators[alias] = true
	}
	connor.Register(&containsOperator{})
}

// containsOperator replaces the one of connor, which fails on a field that is
// not a string: like the comparison operators, a document whose field has
// another type does not match (instead of ending the query there).
type containsOperator struct{}

func (o *containsOperator) Name() string { return "contains" }

func (o *containsOperator) Evaluate(condition, data interface{}) (bool, error) {
	c, ok := condition.(string)
	if !ok {
		return false, fmt.Errorf("$contains needs a string")
	}
	d, ok := data.(string)
	return ok && strings.Contains(d, c), nil
}

type aliasOperator struct{ name, target string }

func (o *aliasOperator) Name() string { return o.name }

func (o *aliasOperator) Evaluate(condition, data interface{}) (bool, error) {
	return connor.MatchWith("$"+o.target, condition, data)
}

// ValidFilterOperators returns the operators a filter may use, sorted, with
// their "$" prefix.
func ValidFilterOperators() []string {
	ops := make([]string, 0, len(filterOperators))
	for op := range filterOperators {
		ops = append(ops, "$"+op)
	}
	sort.Strings(ops)
	return ops
}

// validateOperand checks the value given to an operator, so that evaluating a
// valid filter never fails, whatever the documents contain.
func validateOperand(op string, v interface{}) error {
	ok, want := true, ""
	switch op {
	case "and", "or", "in", "nin":
		_, ok = v.([]interface{})
		want = "an array"
	case "gt", "ge", "gte", "lt", "le", "lte":
		switch v.(type) {
		case string, float64:
		default:
			ok = false
		}
		want = "a string or a number"
	case "contains":
		_, ok = v.(string)
		want = "a string"
	}
	if !ok {
		return &invalidFilterError{fmt.Sprintf("filter operator '$%s' needs %s", op, want)}
	}
	return nil
}

// validateFilter checks every operator of a filter (keys starting with "$",
// at any depth) and its operand before any document is read, so a mistake is
// reported even on an empty collection and before :patch or :remove change
// anything.
func validateFilter(filter interface{}) error {
	switch f := filter.(type) {
	case map[string]interface{}:
		for k, v := range f {
			if strings.HasPrefix(k, "$") {
				if !filterOperators[k[1:]] {
					return &invalidFilterError{fmt.Sprintf("unknown filter operator '%s'; valid operators: %s",
						k, strings.Join(ValidFilterOperators(), ", "))}
				}
				if err := validateOperand(k[1:], v); err != nil {
					return err
				}
			}
			if err := validateFilter(v); err != nil {
				return err
			}
		}
	case []interface{}:
		for _, v := range f {
			if err := validateFilter(v); err != nil {
				return err
			}
		}
	}
	return nil
}

// IsClientQueryError reports whether err is a mistake of the query (unknown
// index or invalid filter), to be answered with 400.
func IsClientQueryError(err error) bool {
	return errors.Is(err, ErrInvalidFilter) || errors.Is(err, ErrUnknownIndex)
}

// writeQueryErrorStatus starts a 400 response for a query error; the error
// interceptor writes the body.
func writeQueryErrorStatus(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusBadRequest)
}
