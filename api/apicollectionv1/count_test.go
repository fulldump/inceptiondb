package apicollectionv1

import (
	"testing"

	"github.com/fulldump/inceptiondb/collection"
)

func TestCount(t *testing.T) {
	col, call := newAtomicAPI(t)
	must(t, col.CreateIndex("n", &collection.IndexBTreeOptions{Fields: []string{"n"}, Sparse: true}))
	for _, doc := range []string{
		`{"n":1,"c":"es"}`, `{"n":2,"c":"es"}`, `{"n":3,"c":"a \"b\""}`, `{"n":4,"c":1}`, `{"n":5,"c":1.0}`, `{"c":null}`, `{}`,
		`{"n":6,"c":"1"}`,
	} {
		_, err := col.Insert([]byte(doc), false)
		must(t, err)
	}
	col.SyncIndexes()
	for body, want := range map[string]string{
		`{}`:                       `{"count":8}`,
		`{"limit":2}`:              `{"count":2}`,
		`{"filter":{"c":"es"}}`:    `{"count":2}`,
		`{"filter":{"c":"nadie"}}`: `{"count":0}`,
		`{"filter":{"c":"nadie"},"group_by":"c"}`: `{"count":0,"groups":[]}`,
		`{"index":"n","from":{"n":2}}`:            `{"count":5}`,
		`{"group_by":"c"}`: `{"count":8,"groups":[{"value":"es","count":2},{"value":1,"count":2},{"value":null,"count":2},` +
			`{"value":"1","count":1},{"value":"a \"b\"","count":1}]}`,
	} {
		got := call("count", body)
		if len(got) != 1 || got[0] != want {
			t.Errorf("%s: got %v, want %s", body, got, want)
		}
	}
}
