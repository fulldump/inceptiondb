package apicollectionv1

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/SierraSoftworks/connor"

	"github.com/fulldump/inceptiondb/collection"
	"github.com/fulldump/inceptiondb/utils"
)

func traverse(requestBody []byte, col *collection.Collection, f func(id int64, payload []byte) bool) error {
	return traverseQuery(requestBody, col, false, func(id int64, payload []byte, _ func([]byte) bool) (bool, bool) {
		return true, f(id, payload)
	})
}

// traverseForUpdate calls f with the documents of a query that f changes. The
// document may have changed since it was found: f has to check it again with
// matches and the document locked (Collection.PatchIfDeferred and
// DeleteIfDeferred), and to return whether it was taken. The ones that were
// not do not count for the limit.
func traverseForUpdate(requestBody []byte, col *collection.Collection, f func(id int64, matches func(payload []byte) bool) (taken, next bool)) error {
	// Payloads are never modified in place, every write stores a new one: the
	// same slice as when it was found needs no second check.
	var found []byte
	var check func([]byte) bool
	matches := func(payload []byte) bool {
		return sameSlice(payload, found) || check(payload)
	}
	return traverseQuery(requestBody, col, true, func(id int64, payload []byte, current func([]byte) bool) (bool, bool) {
		found, check = payload, current
		return f(id, matches)
	})
}

// sameSlice tells whether a and b are the same memory, not just equal bytes.
func sameSlice(a, b []byte) bool {
	return len(a) == len(b) && len(a) > 0 && &a[0] == &b[0]
}

func traverseQuery(requestBody []byte, col *collection.Collection, update bool, f func(id int64, payload []byte, matches func([]byte) bool) (taken, next bool)) error {

	options := &struct {
		Index  *string
		Filter map[string]interface{}
		Skip   int64
		Limit  int64
	}{
		Index:  nil,
		Filter: nil,
		Skip:   0,
		Limit:  1,
	}
	err := json.Unmarshal(requestBody, &options)
	if err != nil {
		return err
	}
	if err := validateFilter(options.Filter); err != nil {
		return err
	}

	hasFilter := len(options.Filter) > 0

	// Add simple equality filter check
	isSimple := true
	if hasFilter {
		for k, v := range options.Filter {
			if strings.HasPrefix(k, "$") || strings.Contains(k, ".") {
				isSimple = false
				break
			}
			switch v.(type) {
			case string, float64, bool, nil:
				// supported
			default:
				isSimple = false
				break
			}
		}
	}

	var simpleFilter equalityFilter
	if hasFilter && isSimple {
		simpleFilter = compileEqualityFilter(options.Filter)
	}

	skip := options.Skip
	limit := options.Limit
	var matchErr error
	matchFilter := func(payload []byte) bool {
		if !hasFilter {
			return true
		}

		// Fast path for simple equality queries
		if isSimple {
			return simpleFilter.match(payload)
		}

		// Slow path via json.Unmarshal and connor
		rowData := map[string]interface{}{}
		json.Unmarshal(payload, &rowData) // todo: handle error here?

		match, err := connor.Match(options.Filter, rowData)
		if err != nil {
			matchErr = &invalidFilterError{"filter: " + err.Error()}
			return false
		}
		return match
	}

	iterator := func(id int64, payload []byte, matches func([]byte) bool) bool {
		if limit == 0 {
			return false
		}
		if !matchFilter(payload) {
			return matchErr == nil
		}
		if skip > 0 {
			skip--
			return true
		}
		taken, next := f(id, payload, matches)
		if taken {
			limit--
		}
		return next && matchErr == nil
	}

	// Fullscan
	if options.Index == nil {
		traverseFullscan(col, func(id int64, payload []byte) bool {
			return iterator(id, payload, matchFilter)
		})
		return matchErr
	}

	indexes := col.ListIndexes()
	index, exists := indexes[*options.Index]
	if !exists {
		return &unknownIndexError{fmt.Sprintf("index '%s' not found, available indexes %v", *options.Index, utils.GetKeys(indexes))}
	}

	_ = index
	if update {
		err = col.TraverseIndexForUpdate(*options.Index, requestBody, func(id int64, payload []byte, matchesIndex func([]byte) bool) bool {
			return iterator(id, payload, func(payload []byte) bool {
				return matchesIndex(payload) && matchFilter(payload)
			})
		})
	} else {
		err = col.TraverseIndex(*options.Index, requestBody, func(id int64, payload []byte) bool {
			return iterator(id, payload, nil)
		})
	}
	if err != nil {
		return err
	}
	return matchErr
}

func traverseFullscan(col *collection.Collection, f func(id int64, payload []byte) bool) error {
	col.TraverseRecords(func(id int64, payload []byte) bool {
		return f(id, payload)
	})

	return nil
}

// ErrUnknownIndex is the error of a query that names an index that does not
// exist: a mistake of the request, so 400 and not 404.
var ErrUnknownIndex = errors.New("unknown index")

type unknownIndexError struct{ message string }

func (e *unknownIndexError) Error() string { return e.message }

func (e *unknownIndexError) Unwrap() error { return ErrUnknownIndex }
