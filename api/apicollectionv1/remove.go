package apicollectionv1

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"

	"github.com/fulldump/box"

	"github.com/fulldump/inceptiondb/collection"
)

func remove(ctx context.Context, w http.ResponseWriter, r *http.Request) error {

	requestBody, err := io.ReadAll(r.Body)
	if err != nil {
		return err
	}

	input := struct {
		Index string
	}{
		Index: "",
	}
	err = json.Unmarshal(requestBody, &input)
	if err != nil {
		return err
	}

	s := GetServicer(ctx)
	collectionName := box.GetUrlParameter(ctx, "collectionName")
	col, err := s.GetCollection(collectionName)
	if err != nil {
		return err // todo: handle/wrap this properly
	}

	// With durable writes, removed documents are only written back once the
	// removal is fsynced, see insert.
	waitParam := r.URL.Query().Get("wait") == "true"
	durable := waitParam || col.Durability() == collection.DurabilityStrong
	acks := &bytes.Buffer{}
	pending := 0
	commit := func() error {
		if pending == 0 {
			return nil
		}
		if err := col.Commit(waitParam); err != nil {
			return err
		}
		w.Write(acks.Bytes())
		acks.Reset()
		pending = 0
		return nil
	}

	var result error

	visited := 0
	traverseErr := traverseForUpdate(requestBody, col, func(id int64, matches func([]byte) bool) (taken, next bool) {
		payload, ok, err := col.DeleteIfDeferred(id, matches)
		if err != nil {
			visited++
			result = err
			return true, false
		}
		if !ok {
			return false, true // another request changed or removed it first
		}
		visited++

		if !durable {
			w.Write(payload)
			w.Write([]byte("\n"))
			return true, true
		}

		acks.Write(payload)
		acks.WriteByte('\n')
		pending++
		if pending >= maxPendingAcks {
			if result = commit(); result != nil {
				return true, false
			}
		}
		return true, true
	})

	if visited == 0 && IsClientQueryError(traverseErr) {
		// the filter is validated before reading any document: nothing
		// was removed
		writeQueryErrorStatus(w)
		return traverseErr
	}
	if commitErr := commit(); result == nil {
		result = commitErr
	}
	if result == nil {
		result = traverseErr
	}
	return result
}
