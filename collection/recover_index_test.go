package collection

import (
	"fmt"
	"path/filepath"
	"testing"
)

// A document that one index can not hold is still in the others once the
// collection is opened again: found by its id, and its id still taken.
func TestRecoverKeepsDocumentsInTheOtherIndexes(t *testing.T) {
	filename := filepath.Join(t.TempDir(), "c")
	c, err := OpenCollection(filename)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.CreateIndex("by id", &IndexMapOptions{Field: "id"}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4; i++ { // the order of a map changes in every run
		if err := c.CreateIndex(fmt.Sprintf("by date %d", i), &IndexBTreeOptions{Fields: []string{"date"}}); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 40; i++ {
		if _, err := c.Insert([]byte(fmt.Sprintf(`{"id":"d%d"}`, i)), false); err != nil {
			t.Fatal(err)
		}
	}
	find := func(when string) {
		t.Helper()
		for i := 0; i < 40; i++ {
			n := 0
			(*c.indexes.Load())["by id"].Traverse([]byte(fmt.Sprintf(`{"value":"d%d"}`, i)), func(int64, []byte) bool { n++; return true })
			if n != 1 {
				t.Fatalf("%s: d%d is %d times in its index", when, i, n)
			}
		}
	}
	find("written")
	for i := 0; i < 2; i++ {
		c.Close()
		if c, err = OpenCollection(filename); err != nil {
			t.Fatal(err)
		}
		find("opened again")
	}
	if _, err := c.Insert([]byte(`{"id":"d7"}`), false); err == nil {
		t.Error("the id is not unique any more")
	}
	c.Close()
}
