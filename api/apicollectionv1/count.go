package apicollectionv1

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"

	"github.com/fulldump/box"

	"github.com/fulldump/inceptiondb/simdscan"
)

// maxCountGroups is how many different values :count can group by.
const maxCountGroups = 10000

type countGroup struct {
	Value json.RawMessage `json:"value"`
	Count int64           `json:"count"`
}

type countResult struct {
	Count  int64         `json:"count"`
	Groups *[]countGroup `json:"groups,omitempty"`
}

// count answers how many documents a query matches, without sending them. It
// takes the query of find, but with no limit by default. With group_by (a top
// level field) it also counts the documents of each value, most frequent
// first; the ones without the field count as null.
func count(ctx context.Context, w http.ResponseWriter, r *http.Request) (*countResult, error) {

	requestBody, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, err
	}

	query := map[string]json.RawMessage{}
	if err := json.Unmarshal(requestBody, &query); err != nil {
		return nil, err
	}
	if _, ok := query["limit"]; !ok {
		query["limit"] = json.RawMessage("-1")
	}
	groupBy := ""
	if raw, ok := query["group_by"]; ok {
		if err := json.Unmarshal(raw, &groupBy); err != nil || groupBy == "" {
			writeQueryErrorStatus(w)
			return nil, &invalidFilterError{"group_by must be the name of a field"}
		}
	}
	requestBody, err = json.Marshal(query)
	if err != nil {
		return nil, err
	}

	s := GetServicer(ctx)
	collectionName := box.GetUrlParameter(ctx, "collectionName")
	col, err := s.GetCollection(collectionName)
	if err != nil {
		return nil, err // todo: handle/wrap this properly
	}

	result := &countResult{}
	groups := map[string]int64{}
	err = traverse(requestBody, col, func(id int64, payload []byte) bool {
		result.Count++
		if groupBy != "" {
			groups[groupKey(payload, groupBy)]++
		}
		return len(groups) <= maxCountGroups
	})
	if err == nil && len(groups) > maxCountGroups {
		err = &invalidFilterError{fmt.Sprintf("group_by: '%s' has more than %d different values", groupBy, maxCountGroups)}
	}
	if err != nil {
		if IsClientQueryError(err) {
			writeQueryErrorStatus(w)
		}
		return nil, err
	}

	if groupBy != "" {
		list := make([]countGroup, 0, len(groups))
		for value, n := range groups {
			list = append(list, countGroup{Value: json.RawMessage(value), Count: n})
		}
		sort.Slice(list, func(i, j int) bool {
			if list[i].Count != list[j].Count {
				return list[i].Count > list[j].Count
			}
			return string(list[i].Value) < string(list[j].Value)
		})
		result.Groups = &list
	}
	return result, nil
}

// groupKey is the canonical JSON of a field, so that values written in
// different ways (1 and 1.0, or escaped text) are the same group.
func groupKey(payload []byte, field string) string {
	raw, kind, err := simdscan.GetField(payload, field)
	if err != nil {
		return "null"
	}
	if kind == simdscan.TypeString {
		raw = append(append([]byte{'"'}, raw...), '"')
	}
	var value any
	if json.Unmarshal(raw, &value) != nil {
		return "null"
	}
	key, err := json.Marshal(value)
	if err != nil {
		return "null"
	}
	return string(key)
}
