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

// validateFilter checks every operator of a filter (keys starting with "$",
// at any depth) before any document is read, so a typo is reported even on
// an empty collection and before :patch or :remove change anything.
func validateFilter(filter interface{}) error {
	switch f := filter.(type) {
	case map[string]interface{}:
		for k, v := range f {
			if strings.HasPrefix(k, "$") && !filterOperators[k[1:]] {
				return &invalidFilterError{fmt.Sprintf("unknown filter operator '%s'; valid operators: %s",
					k, strings.Join(ValidFilterOperators(), ", "))}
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
