package apicollectionv1

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fulldump/box"

	"github.com/fulldump/inceptiondb/collection"
	"github.com/fulldump/inceptiondb/service"
)

// oneCollection is a Servicer with a single collection.
type oneCollection struct {
	service.Servicer
	col *collection.Collection
}

func (s *oneCollection) GetCollection(string) (*collection.Collection, error) { return s.col, nil }

func newAtomicAPI(t *testing.T) (*collection.Collection, func(action, body string) []string) {
	t.Helper()
	col := newTestCollection(t)
	b := box.NewBox()
	b.WithInterceptors(func(next box.H) box.H {
		return func(ctx context.Context) {
			next(SetServicer(ctx, &oneCollection{col: col}))
		}
	})
	BuildV1Collection(b.R, nil)
	return col, func(action, body string) []string {
		w := httptest.NewRecorder()
		b.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/collections/c:"+action, bytes.NewBufferString(body)))
		docs := []string{}
		for _, line := range bytes.Split(w.Body.Bytes(), []byte("\n")) {
			if len(line) > 0 {
				docs = append(docs, string(line))
			}
		}
		return docs
	}
}

// race runs f n times at once.
func race(t *testing.T, n int, f func(i int)) {
	t.Helper()
	start := make(chan struct{})
	wg := sync.WaitGroup{}
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			f(i)
		}()
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	close(start)
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("deadlock")
	}
}

// Only one of the requests that move a document out of the filter gets it,
// whatever finds the document and whatever the filter looks like.
func TestPatchFilterIsAtomic(t *testing.T) {
	for name, query := range map[string]string{
		"fullscan":        `"filter":{"id":"X","status":"open"}`,
		"operator":        `"filter":{"id":"X","status":{"$in":["open"]}}`,
		"map index":       `"index":"by-id","value":"X","filter":{"status":"open"}`,
		"unique btree":    `"index":"by-id-u","from":{"id":"X"},"to":{"id":"X"},"filter":{"status":"open"}`,
		"btree":           `"index":"by-status","from":{"status":"open"},"to":{"status":"open"},"filter":{"status":"open"}`,
		"btree no filter": `"index":"by-status","from":{"status":"open"},"to":{"status":"open"}`,
	} {
		t.Run(name, func(t *testing.T) {
			for round := 0; round < 300; round++ {
				col, call := newAtomicAPI(t)
				must(t, col.CreateIndex("by-id", &collection.IndexMapOptions{Field: "id"}))
				must(t, col.CreateIndex("by-id-u", &collection.IndexBTreeOptions{Fields: []string{"id"}, Unique: true}))
				must(t, col.CreateIndex("by-status", &collection.IndexBTreeOptions{Fields: []string{"status"}}))
				_, err := col.Insert([]byte(`{"id":"X","status":"open"}`), false)
				must(t, err)
				col.SyncIndexes()

				won := int64(0)
				race(t, 16, func(i int) {
					docs := call("patch", fmt.Sprintf(`{%s,"patch":{"status":"read","by":%d}}`, query, i))
					atomic.AddInt64(&won, int64(len(docs)))
				})
				if won != 1 {
					t.Fatalf("round %d: %d requests got the document, want 1", round, won)
				}
			}
		})
	}
}

func TestRemoveIsAtomic(t *testing.T) {
	for round := 0; round < 300; round++ {
		col, call := newAtomicAPI(t)
		_, err := col.Insert([]byte(`{"id":"X"}`), false)
		must(t, err)
		won := int64(0)
		race(t, 16, func(int) {
			atomic.AddInt64(&won, int64(len(call("remove", `{"filter":{"id":"X"}}`))))
		})
		if won != 1 {
			t.Fatalf("round %d: %d requests removed the document, want 1", round, won)
		}
	}
}

// A request that loses a document goes on to the next one: as many winners
// as documents, none of them repeated.
func TestPatchClaimsDifferentDocuments(t *testing.T) {
	for round := 0; round < 50; round++ {
		col, call := newAtomicAPI(t)
		for i := 0; i < 16; i++ {
			_, err := col.Insert([]byte(fmt.Sprintf(`{"id":"%d","status":"open"}`, i)), false)
			must(t, err)
		}
		got := make([]string, 16)
		race(t, 16, func(i int) {
			got[i] = strings.Join(call("patch", `{"filter":{"status":"open"},"patch":{"status":"taken"}}`), "")
		})
		seen := map[string]bool{"": true}
		for _, doc := range got {
			if seen[doc] {
				t.Fatalf("round %d: repeated or missing document %q in %v", round, doc, got)
			}
			seen[doc] = true
		}
	}
}

// Moving documents forward in the index that finds them visits each one once,
// also over several batches.
func TestPatchMovesForwardInIndex(t *testing.T) {
	for name, reverse := range map[string]bool{"ascending": false, "descending": true} {
		t.Run(name, func(t *testing.T) {
			col, call := newAtomicAPI(t)
			must(t, col.CreateIndex("n", &collection.IndexBTreeOptions{Fields: []string{"n"}}))
			for i := 0; i < 3000; i++ {
				_, err := col.Insert([]byte(fmt.Sprintf(`{"n":%d}`, i)), false)
				must(t, err)
			}
			col.SyncIndexes()
			race(t, 1, func(int) {
				docs := call("patch", fmt.Sprintf(`{"index":"n","reverse":%t,"limit":-1,"patch":{"n":5000}}`, reverse))
				if len(docs) != 3000 {
					t.Errorf("patched %d, want 3000", len(docs))
				}
			})
		})
	}
}

// Patching the field of the unique btree index that finds the document used
// to wait for itself: the traversal held the lock the update needs.
func TestPatchKeyOfTraversedIndex(t *testing.T) {
	col, call := newAtomicAPI(t)
	must(t, col.CreateIndex("u", &collection.IndexBTreeOptions{Fields: []string{"n"}, Unique: true}))
	for i := 0; i < 3; i++ {
		_, err := col.Insert([]byte(fmt.Sprintf(`{"n":%d}`, i)), false)
		must(t, err)
	}
	race(t, 1, func(int) {
		if docs := call("patch", `{"index":"u","from":{"n":1},"to":{"n":1},"patch":{"n":9}}`); len(docs) != 1 || docs[0] != `{"n":9}` {
			t.Errorf("patched %v", docs)
		}
		if docs := call("remove", `{"index":"u","from":{"n":2},"to":{"n":2}}`); len(docs) != 1 {
			t.Errorf("removed %v", docs)
		}
	})
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
