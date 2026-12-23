package apicollectionv1

import (
	"errors"
	"strings"
	"testing"
)

func TestTraverseRejectsUnknownOperators(t *testing.T) {
	col := newTestCollection(t)
	for _, doc := range []string{
		`{"id":"1","created_at":"2026-01-02","n":1}`,
		`{"id":"2","created_at":"2025-12-31","n":5}`,
	} {
		if _, err := col.Insert([]byte(doc), false); err != nil {
			t.Fatal(err)
		}
	}

	count := func(body string) (int, error) {
		n := 0
		err := traverse([]byte(body), col, func(id int64, payload []byte) bool {
			n++
			return true
		})
		return n, err
	}

	for _, body := range []string{
		`{"filter":{"created_at":{"$gte_typo":"2026-01-01"}}}`,
		`{"filter":{"$or":[{"n":1},{"n":{"$between":[1,2]}}]}}`,
		`{"filter":{"a":{"b":{"$regex":"x"}}}}`,
	} {
		n, err := count(body)
		if !errors.Is(err, ErrInvalidFilter) || !IsClientQueryError(err) || n != 0 {
			t.Fatalf("%s: n=%d err=%v, want ErrInvalidFilter", body, n, err)
		}
		if !strings.Contains(err.Error(), "valid operators: $and, $contains, $eq, $ge, $gt, $gte") {
			t.Fatalf("%s: message %q does not list the valid operators", body, err)
		}
	}

	// also on an empty collection
	if err := traverse([]byte(`{"filter":{"x":{"$nope":1}}}`), newTestCollection(t), func(int64, []byte) bool { return true }); !errors.Is(err, ErrInvalidFilter) {
		t.Fatalf("empty collection: %v", err)
	}

	// $gte and $lte are aliases of $ge and $le
	for body, want := range map[string]int{
		`{"filter":{"created_at":{"$ge":"2026-01-01"}},"limit":-1}`:  1,
		`{"filter":{"created_at":{"$gte":"2026-01-01"}},"limit":-1}`: 1,
		`{"filter":{"n":{"$lte":5}},"limit":-1}`:                     2,
		`{"filter":{"n":{"$le":1}},"limit":-1}`:                      1,
	} {
		if n, err := count(body); err != nil || n != want {
			t.Errorf("%s: n=%d err=%v, want %d", body, n, err, want)
		}
	}
}
