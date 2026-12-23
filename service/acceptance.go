package service

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/fulldump/apitest"
	"github.com/fulldump/biff"
)

type JSON = map[string]interface{}

func Acceptance(a *biff.A, apiRequest func(method, path string) *apitest.Request) {

	a.Alternative("Create collection", func(a *biff.A) {
		resp := apiRequest("POST", "/collections").
			WithBodyJson(JSON{
				"name": "my-collection",
			}).Do()
		Save(resp, "Create collection", ``)

		biff.AssertEqual(resp.StatusCode, http.StatusCreated)
		expectedBody := JSON{
			"name":       "my-collection",
			"total":      0,
			"indexes":    0,
			"defaults":   map[string]any{"id": "uuid()"},
			"durability": "relaxed",
		}
		zzz := biff.AssertEqualJson(resp.BodyJson(), expectedBody)
		if !zzz {
			fmt.Println("JODERRRRRRR")
		}

		a.Alternative("Retrieve collection", func(a *biff.A) {
			resp := apiRequest("GET", "/collections/my-collection").Do()
			Save(resp, "Retrieve collection", ``)

			biff.AssertEqual(resp.StatusCode, http.StatusOK)
			expectedBody := JSON{
				"name":       "my-collection",
				"total":      0,
				"indexes":    0,
				"defaults":   map[string]any{"id": "uuid()"},
				"durability": "relaxed",
			}
			biff.AssertEqualJson(resp.BodyJson(), expectedBody)
		})

		a.Alternative("List collections", func(a *biff.A) {
			resp := apiRequest("GET", "/collections").Do()
			Save(resp, "List collections", ``)

			biff.AssertEqual(resp.StatusCode, http.StatusOK)
			expectedBody := []JSON{
				{
					"name":       "my-collection",
					"total":      0,
					"indexes":    0,
					"defaults":   map[string]any{"id": "uuid()"},
					"durability": "relaxed",
				},
			}
			biff.AssertEqualJson(resp.BodyJson(), expectedBody)
		})

		a.Alternative("Drop collection", func(a *biff.A) {
			resp := apiRequest("POST", "/collections/my-collection:dropCollection").
				Do()
			Save(resp, "Drop collection", ``)

			biff.AssertEqual(resp.StatusCode, http.StatusNoContent)

			a.Alternative("Get dropped collection", func(a *biff.A) {
				resp := apiRequest("GET", "/collections/my-collection").
					Do()
				Save(resp, "Get collection - not found", ``)

				biff.AssertEqual(resp.StatusCode, http.StatusNotFound)
			})
		})

		a.Alternative("Insert one operation", func(a *biff.A) {
			myDocument := JSON{
				"id":      "my-id",
				"name":    "Fulanez",
				"address": "Elm Street 11",
			}
			resp := apiRequest("POST", "/collections/my-collection:insert").
				WithBodyJson(myDocument).Do()
			Save(resp, "Insert one", ``)

			biff.AssertEqual(resp.StatusCode, http.StatusCreated)

			expectedBody := map[string]any{
				"address": "Elm Street 11",
				"id":      "my-id",
				"name":    "Fulanez",
			}
			biff.AssertEqual(resp.BodyJson(), expectedBody)

			a.Alternative("Find with fullscan", func(a *biff.A) {
				resp := apiRequest("POST", "/collections/my-collection:find").
					WithBodyJson(JSON{
						"mode":  "fullscan",
						"skip":  0,
						"limit": 1,
						"filter": JSON{
							"name": "Fulanez",
						},
					}).Do()
				Save(resp, "Find - fullscan", ``)

				biff.AssertEqual(resp.StatusCode, http.StatusOK)
				biff.AssertEqual(resp.BodyJson(), myDocument)
			})

		})

		a.Alternative("Insert - not an object", func(a *biff.A) {
			for _, doc := range []string{`[1,2]`, `"str"`, `5`, `null`} {
				resp := apiRequest("POST", "/collections/my-collection:insert").
					WithBodyString(doc).Do()
				biff.AssertEqual(resp.StatusCode, http.StatusBadRequest)
			}

			resp := apiRequest("GET", "/collections/my-collection").Do()
			biff.AssertEqual(fmt.Sprint(resp.BodyJson().(JSON)["total"]), "0")
		})

		a.Alternative("Unknown filter operator", func(a *biff.A) {
			apiRequest("POST", "/collections/my-collection:insert").
				WithBodyJson(JSON{"id": "1", "n": 1}).Do()

			for _, action := range []string{"find", "patch", "remove"} {
				resp := apiRequest("POST", "/collections/my-collection:"+action).
					WithBodyJson(JSON{
						"filter": JSON{"n": JSON{"$gteq": 0}},
						"patch":  JSON{"n": 2},
					}).Do()
				biff.AssertEqual(resp.StatusCode, http.StatusBadRequest)
				biff.AssertEqual(strings.Contains(resp.BodyString(), "unknown filter operator '$gteq'"), true)
			}

			// nothing was patched or removed
			resp := apiRequest("POST", "/collections/my-collection:find").
				WithBodyJson(JSON{"filter": JSON{"n": JSON{"$gte": 1}}}).Do()
			biff.AssertEqual(resp.StatusCode, http.StatusOK)
			biff.AssertEqualJson(resp.BodyJson(), JSON{"id": "1", "n": 1})
		})

		a.Alternative("Insert - duplicate names", func(a *biff.A) {
			for _, doc := range []string{`{"k":1,"k":2}`, `{"a":{"k":1,"k":2}}`} {
				resp := apiRequest("POST", "/collections/my-collection:insert").
					WithBodyString(doc).Do()
				biff.AssertEqual(resp.StatusCode, http.StatusBadRequest)
			}

			resp := apiRequest("GET", "/collections/my-collection").Do()
			biff.AssertEqual(fmt.Sprint(resp.BodyJson().(JSON)["total"]), "0")
		})

		a.Alternative("Insert many", func(a *biff.A) {

			myDocuments := []JSON{
				{"id": "1", "name": "Alfonso"},
				{"id": "2", "name": "Gerardo"},
				{"id": "3", "name": "Alfonso"},
			}

			body := ""
			for _, myDocument := range myDocuments {
				myDocument, _ := json.Marshal(myDocument)
				body += string(myDocument) + "\n"
			}
			resp := apiRequest("POST", "/collections/my-collection:insert").
				WithBodyString(body).Do()
			Save(resp, "Insert many", ``)

			a.Alternative("Create index", func(a *biff.A) {
				resp := apiRequest("POST", "/collections/my-collection:createIndex").
					WithBodyJson(JSON{"name": "my-index", "type": "map", "field": "id"}).Do()
				Save(resp, "Create index", ``)

				a.Alternative("Delete by index", func(a *biff.A) {
					resp := apiRequest("POST", "/collections/my-collection:remove").
						WithBodyJson(JSON{
							"index": "my-index",
							"value": "2",
						}).Do()
					Save(resp, "Delete - by index", ``)

					biff.AssertEqualJson(resp.BodyJson(), myDocuments[1])
					biff.AssertEqual(resp.StatusCode, http.StatusOK)
				})
				a.Alternative("Patch by index", func(a *biff.A) {
					resp := apiRequest("POST", "/collections/my-collection:patch").
						WithBodyJson(JSON{
							"index": "my-index",
							"value": "3",
							"patch": JSON{
								"name": "Pedro",
							},
						}).Do()
					Save(resp, "Patch - by index", ``)

					expectedBody := JSON{
						"id":   "3",
						"name": "Pedro",
					}

					biff.AssertEqualJson(resp.BodyJson(), expectedBody)
					biff.AssertEqual(resp.StatusCode, http.StatusOK)

					{
						resp = apiRequest("POST", "/collections/my-collection:find").
							WithBodyJson(JSON{"limit": 10}).Do()
						Save(resp, "Find - fullscan with limit 10", ``)

						dec := json.NewDecoder(strings.NewReader(resp.BodyString()))
						expectedDocuments := []JSON{
							myDocuments[0],
							myDocuments[1],
							{"id": "3", "name": "Pedro"},
						}
						actualDocuments := map[string]JSON{}
						for {
							var bodyRow JSON
							if err := dec.Decode(&bodyRow); err == io.EOF {
								break
							}
							actualDocuments[bodyRow["id"].(string)] = bodyRow
						}

						for _, expectedDocument := range expectedDocuments {
							id := expectedDocument["id"].(string)
							biff.AssertEqualJson(actualDocuments[id], expectedDocument)
						}
						biff.AssertEqual(resp.StatusCode, http.StatusOK)
					}

				})
				a.Alternative("Size", func(a *biff.A) {
					resp := apiRequest("POST", "/collections/my-collection:size").Do()
					Save(resp, "Size - experimental", `
						EXPERIMENTAL!!!

						Estimated sizes in bytes: ´memory´ for the documents, ´disk´ for the
						file and ´index.<name>´ for every index. It costs O(1): it reads
						counters that every write keeps up to date.
					`)

					biff.AssertEqual(resp.StatusCode, http.StatusOK)
					body := resp.BodyJson().(JSON)
					memory, _ := body["memory"].(json.Number).Int64()
					biff.AssertTrue(memory > 0)
					index, _ := body["index.my-index"].(json.Number).Int64()
					biff.AssertTrue(index > 0)
				})

			})

			a.Alternative("Delete by fullscan", func(a *biff.A) {

				{
					resp := apiRequest("POST", "/collections/my-collection:remove").
						WithBodyJson(JSON{
							"limit": 10,
							"filter": JSON{
								"name": "Alfonso",
							},
						}).Do()
					Save(resp, "Delete - fullscan", ``)

					dec := json.NewDecoder(strings.NewReader(resp.BodyString()))
					expectedDocuments := []JSON{
						myDocuments[0],
						myDocuments[2],
					}
					actualDocuments := map[string]JSON{}
					for {
						var bodyRow JSON
						if err := dec.Decode(&bodyRow); err == io.EOF {
							break
						}
						actualDocuments[bodyRow["id"].(string)] = bodyRow
					}

					for _, expectedDocument := range expectedDocuments {
						id := expectedDocument["id"].(string)
						biff.AssertEqualJson(actualDocuments[id], expectedDocument)
					}
					biff.AssertEqual(resp.StatusCode, http.StatusOK)
				}

				{
					resp = apiRequest("POST", "/collections/my-collection:find").
						WithBodyJson(JSON{}).Do()

					dec := json.NewDecoder(strings.NewReader(resp.BodyString()))
					expectedDocuments := []JSON{
						myDocuments[1],
					}
					for _, expectedDocument := range expectedDocuments {
						var bodyRow interface{}
						dec.Decode(&bodyRow)
						biff.AssertEqualJson(bodyRow, expectedDocument)
					}
					biff.AssertEqual(resp.StatusCode, http.StatusOK)
				}

			})

			a.Alternative("Patch by fullscan", func(a *biff.A) {

				{
					resp := apiRequest("POST", "/collections/my-collection:patch").
						WithBodyJson(JSON{
							"limit": 10,
							"filter": JSON{
								"name": "Alfonso",
							},
							"patch": JSON{
								"country": "es",
							},
						}).Do()
					Save(resp, "Patch - by fullscan", ``)

					//					biff.AssertEqual(resp.BodyString(), "") // todo: assert body
					biff.AssertEqual(resp.StatusCode, http.StatusOK)
				}

				{
					resp = apiRequest("POST", "/collections/my-collection:find").
						WithBodyJson(JSON{"limit": 10}).Do()

					dec := json.NewDecoder(strings.NewReader(resp.BodyString()))
					expectedDocuments := []JSON{
						{"id": "1", "name": "Alfonso", "country": "es"},
						myDocuments[1],
						{"id": "3", "name": "Alfonso", "country": "es"},
					}

					actualDocuments := map[string]JSON{}
					for {
						var bodyRow JSON
						if err := dec.Decode(&bodyRow); err == io.EOF {
							break
						}
						actualDocuments[bodyRow["id"].(string)] = bodyRow
					}

					for _, expectedDocument := range expectedDocuments {
						id := expectedDocument["id"].(string)
						biff.AssertEqualJson(actualDocuments[id], expectedDocument)
					}
					biff.AssertEqual(resp.StatusCode, http.StatusOK)
				}

			})

			a.Alternative("Patch - not an object", func(a *biff.A) {
				for _, patch := range []interface{}{"str", []int{1}, 5, nil} {
					resp := apiRequest("POST", "/collections/my-collection:patch").
						WithBodyJson(JSON{
							"filter": JSON{"id": "1"},
							"patch":  patch,
						}).Do()
					biff.AssertEqual(resp.StatusCode, http.StatusBadRequest)
				}

				resp := apiRequest("POST", "/collections/my-collection:find").
					WithBodyJson(JSON{"filter": JSON{"id": "1"}}).Do()
				biff.AssertEqualJson(resp.BodyJson(), myDocuments[0])
			})

			a.Alternative("Patch - duplicate names", func(a *biff.A) {
				for _, patch := range []string{`{"n":1,"n":2}`, `{"a":{"n":1,"n":2}}`} {
					resp := apiRequest("POST", "/collections/my-collection:patch").
						WithBodyString(`{"filter":{"id":"1"},"patch":` + patch + `}`).Do()
					biff.AssertEqual(resp.StatusCode, http.StatusBadRequest)
				}

				resp := apiRequest("POST", "/collections/my-collection:find").
					WithBodyJson(JSON{"filter": JSON{"id": "1"}}).Do()
				biff.AssertEqualJson(resp.BodyJson(), myDocuments[0])
			})

		})

		a.Alternative("Create index - map", func(a *biff.A) {
			resp := apiRequest("POST", "/collections/my-collection:createIndex").
				WithBodyJson(JSON{"name": "my-index", "type": "map", "field": "id", "sparse": true}).Do()

			expectedBody := JSON{"type": "map", "name": "my-index", "field": "id", "sparse": true}
			biff.AssertEqual(resp.StatusCode, http.StatusCreated)
			biff.AssertEqualJson(resp.BodyJson(), expectedBody)

			a.Alternative("Create index - already exists", func(a *biff.A) {
				resp := apiRequest("POST", "/collections/my-collection:createIndex").
					WithBodyJson(JSON{"name": "my-index", "type": "map", "field": "name"}).Do()

				errorMessage := resp.BodyJson().(JSON)["error"].(JSON)["message"].(string)
				biff.AssertEqual(errorMessage, "index 'my-index' already exists")
				biff.AssertEqual(resp.StatusCode, http.StatusConflict)
			})

			a.Alternative("Drop index - not found", func(a *biff.A) {
				resp := apiRequest("POST", "/collections/my-collection:dropIndex").
					WithBodyJson(JSON{"name": "invented"}).Do()

				errorMessage := resp.BodyJson().(JSON)["error"].(JSON)["message"].(string)
				biff.AssertEqual(errorMessage, "index 'invented' not found")
				biff.AssertEqual(resp.StatusCode, http.StatusNotFound)
			})

			a.Alternative("Drop index", func(a *biff.A) {

				resp := apiRequest("POST", "/collections/my-collection:dropIndex").
					WithBodyJson(JSON{"name": "my-index"}).Do()

				Save(resp, "Drop index", ``)

				biff.AssertEqual(resp.StatusCode, http.StatusNoContent)

				a.Alternative("Insert twice", func(a *biff.A) {

					{
						resp := apiRequest("GET", "/collections/my-collection").Do()
						biff.AssertEqualJson(resp.BodyJson().(JSON)["total"], 0)
					}

					myDocument := JSON{"id": "duplicated-id"}

					apiRequest("POST", "/collections/my-collection:insert").
						WithBodyJson(myDocument).Do()
					apiRequest("POST", "/collections/my-collection:insert").
						WithBodyJson(myDocument).Do()

					{
						resp := apiRequest("GET", "/collections/my-collection").Do()
						biff.AssertEqualJson(resp.BodyJson().(JSON)["total"], 2)
					}
				})

			})

			a.Alternative("Get index", func(a *biff.A) {
				resp := apiRequest("POST", "/collections/my-collection:getIndex").
					WithBodyJson(JSON{
						"name": "my-index",
					}).Do()
				Save(resp, "Retrieve index", ``)

				biff.AssertEqual(resp.StatusCode, http.StatusOK)
				biff.AssertEqualJson(resp.BodyJson(), expectedBody)
			})

			a.Alternative("List indexes", func(a *biff.A) {
				resp := apiRequest("POST", "/collections/my-collection:listIndexes").Do()
				Save(resp, "List indexes", ``)

				expectedBody := []JSON{{"type": "map", "name": "my-index", "field": "id", "sparse": true}}
				biff.AssertEqual(resp.StatusCode, http.StatusOK)
				biff.AssertEqualJson(resp.BodyJson(), expectedBody)
			})

			a.Alternative("Insert twice", func(a *biff.A) {
				myDocument := JSON{
					"id":      "my-id",
					"name":    "Fulanez",
					"address": "Elm Street 11",
				}

				apiRequest("POST", "/collections/my-collection:insert").
					WithBodyJson(myDocument).Do()
				resp := apiRequest("POST", "/collections/my-collection:insert").
					WithBodyJson(myDocument).Do()
				Save(resp, "Insert - unique index conflict", ``)

				expectedBody := JSON{
					"error": JSON{
						"description": "Unexpected error",
						"message":     "index add 'my-index': index conflict: field 'id' with value 'my-id'",
					},
				}
				biff.AssertEqual(resp.StatusCode, http.StatusConflict)
				biff.AssertEqual(resp.BodyJson(), expectedBody)
			})

			a.Alternative("Find with unique index", func(a *biff.A) {

				myDocument := JSON{
					"id":      "my-id",
					"name":    "Fulanez",
					"address": "Elm Street 11",
				}
				apiRequest("POST", "/collections/my-collection:insert").
					WithBodyJson(myDocument).Do()

				resp := apiRequest("POST", "/collections/my-collection:find").
					WithBodyJson(JSON{
						"index": "my-index",
						"value": "my-id",
					}).Do()
				Save(resp, "Find - by unique index", ``)

				biff.AssertEqual(resp.BodyJson(), myDocument)
				biff.AssertEqual(resp.StatusCode, http.StatusOK)
			})

			a.Alternative("Find - index not found", func(a *biff.A) {
				resp := apiRequest("POST", "/collections/my-collection:find").
					WithBodyJson(JSON{
						"index": "invented",
						"value": "my-id",
					}).Do()
				Save(resp, "Find - index not found", ``)

				expectedBody := JSON{
					"error": JSON{
						"description": "Unexpected error",
						"message":     "index 'invented' not found, available indexes [my-index]",
					},
				}

				biff.AssertEqualJson(resp.BodyJson(), expectedBody)
				biff.AssertEqual(resp.StatusCode, http.StatusBadRequest)
			})

		})

		a.Alternative("Create index - btree compound", func(a *biff.A) {
			resp := apiRequest("POST", "/collections/my-collection:createIndex").
				WithBodyJson(JSON{"name": "my-index", "type": "btree", "fields": []string{"category", "-product"}}).Do()
			Save(resp, "Create index - btree compound", ``)

			a.Alternative("Insert some documents", func(a *biff.A) {
				documents := []JSON{
					{"id": "1", "category": "fruit", "product": "orange"},
					{"id": "2", "category": "drink", "product": "water"},
					{"id": "3", "category": "drink", "product": "milk"},
					{"id": "4", "category": "fruit", "product": "apple"},
				}

				for _, document := range documents {
					resp := apiRequest("POST", "/collections/my-collection:insert").
						WithBodyJson(document).Do()
					fmt.Println(resp.StatusCode, resp.BodyString())
				}

				a.Alternative("Find with BTree", func(a *biff.A) {
					resp := apiRequest("POST", "/collections/my-collection:find").
						WithBodyJson(JSON{
							"index": "my-index",
							"skip":  0,
							"limit": 10,
						}).Do()
					Save(resp, "Find - by BTree", ``)

					expectedOrderIDs := []string{"2", "3", "1", "4"}

					d := json.NewDecoder(bytes.NewReader(resp.BodyBytes()))
					i := 0
					for {
						item := JSON{}
						err := d.Decode(&item)
						if err == io.EOF {
							break
						}
						biff.AssertEqual(item["id"], expectedOrderIDs[i])
						i++
					}
					biff.AssertEqual(i, len(expectedOrderIDs))
				})

			})
		})

		a.Alternative("Create index - btree", func(a *biff.A) {
			resp := apiRequest("POST", "/collections/my-collection:createIndex").
				WithBodyJson(JSON{"name": "my-index", "type": "btree", "fields": []string{"category", "product"}}).Do()
			Save(resp, "Create index - btree", ``)

			expectedBody := JSON{"name": "my-index", "type": "btree", "fields": []interface{}{"category", "product"}, "sparse": false, "unique": false}
			biff.AssertEqual(resp.StatusCode, http.StatusCreated)
			biff.AssertEqual(resp.BodyJson(), expectedBody)

			a.Alternative("Insert some documents", func(a *biff.A) {

				documents := []JSON{
					{"id": "1", "category": "fruit", "product": "orange"},
					{"id": "2", "category": "drink", "product": "water"},
					{"id": "3", "category": "drink", "product": "milk"},
					{"id": "4", "category": "fruit", "product": "apple"},
				}

				for _, document := range documents {
					resp := apiRequest("POST", "/collections/my-collection:insert").
						WithBodyJson(document).Do()
					fmt.Println(resp.StatusCode, resp.BodyString())
				}

				a.Alternative("Find with BTree", func(a *biff.A) {
					resp := apiRequest("POST", "/collections/my-collection:find").
						WithBodyJson(JSON{
							"index": "my-index",
							"skip":  0,
							"limit": 10,
						}).Do()
					Save(resp, "Find - by BTree", ``)

					expectedOrderIDs := []string{"3", "2", "4", "1"}

					d := json.NewDecoder(bytes.NewReader(resp.BodyBytes()))
					i := 0
					for {
						item := JSON{}
						err := d.Decode(&item)
						if err == io.EOF {
							break
						}
						biff.AssertEqual(item["id"], expectedOrderIDs[i])
						i++
					}
					biff.AssertEqual(i, len(expectedOrderIDs))
				})

				a.Alternative("Find with BTree with filter", func(a *biff.A) {
					resp := apiRequest("POST", "/collections/my-collection:find").
						WithBodyJson(JSON{
							"index": "my-index",
							"skip":  0,
							"limit": 10,
							"filter": JSON{
								"category": "fruit",
							},
						}).Do()
					Save(resp, "Find - by BTree with filter", ``)

					expectedOrderIDs := []string{"4", "1"}

					d := json.NewDecoder(bytes.NewReader(resp.BodyBytes()))
					i := 0
					for {
						item := JSON{}
						err := d.Decode(&item)
						if err == io.EOF {
							break
						}
						biff.AssertEqual(item["id"], expectedOrderIDs[i])
						i++
					}
					biff.AssertEqual(i, len(expectedOrderIDs))
				})

				a.Alternative("Remove - BTree ", func(a *biff.A) {
					resp := apiRequest("POST", "/collections/my-collection:find").
						WithBodyJson(JSON{
							"index": "my-index",
							"skip":  0,
							"limit": 10,
						}).Do()
					Save(resp, "Remove - by BTree with filter", ``)

					expectedOrderIDs := []string{"3", "2", "4", "1"}

					d := json.NewDecoder(bytes.NewReader(resp.BodyBytes()))
					i := 0
					for {
						item := JSON{}
						err := d.Decode(&item)
						if err == io.EOF {
							break
						}
						biff.AssertEqual(item["id"], expectedOrderIDs[i])
						i++
					}
					biff.AssertEqual(i, len(expectedOrderIDs))
				})

				a.Alternative("Remove - BTree with filter", func(a *biff.A) {
					resp := apiRequest("POST", "/collections/my-collection:find").
						WithBodyJson(JSON{
							"index": "my-index",
							"skip":  0,
							"limit": 10,
							"filter": JSON{
								"category": "fruit",
							},
						}).Do()
					Save(resp, "Remove - by BTree with filter", ``)

					expectedOrderIDs := []string{"4", "1"}

					d := json.NewDecoder(bytes.NewReader(resp.BodyBytes()))
					i := 0
					for {
						item := JSON{}
						err := d.Decode(&item)
						if err == io.EOF {
							break
						}
						biff.AssertEqual(item["id"], expectedOrderIDs[i])
						i++
					}
					biff.AssertEqual(i, len(expectedOrderIDs))
				})

				a.Alternative("Find with BTree - reverse order", func(a *biff.A) {
					resp := apiRequest("POST", "/collections/my-collection:find").
						WithBodyJson(JSON{
							"index":   "my-index",
							"skip":    0,
							"limit":   10,
							"reverse": true,
						}).Do()
					Save(resp, "Find - by BTree reverse order", ``)

					expectedOrderIDs := []string{"1", "4", "2", "3"}

					d := json.NewDecoder(bytes.NewReader(resp.BodyBytes()))
					i := 0
					for {
						item := JSON{}
						err := d.Decode(&item)
						if err == io.EOF {
							break
						}
						biff.AssertEqual(item["id"], expectedOrderIDs[i])
						i++
					}
				})

				a.Alternative("Find with BTree - exclusive bounds", func(a *biff.A) {
					resp := apiRequest("POST", "/collections/my-collection:find").
						WithBodyJson(JSON{
							"index": "my-index",
							"skip":  0,
							"limit": 10,
							"from>": JSON{
								"category": "drink",
								"product":  "milk",
							},
							"to<": JSON{
								"category": "fruit",
								"product":  "apple",
							},
						}).Do()
					Save(resp, "Find - by BTree with exclusive bounds", ``)

					expectedOrderIDs := []string{"2"}

					d := json.NewDecoder(bytes.NewReader(resp.BodyBytes()))
					i := 0
					for {
						item := JSON{}
						err := d.Decode(&item)
						if err == io.EOF {
							break
						}
						biff.AssertEqual(item["id"], expectedOrderIDs[i])
						i++
					}
					biff.AssertEqual(i, len(expectedOrderIDs))
				})

			})

		})

		a.Alternative("Create collection - already exists", func(a *biff.A) {
			resp := apiRequest("POST", "/collections").
				WithBodyJson(JSON{"name": "my-collection"}).Do()

			biff.AssertEqual(resp.StatusCode, http.StatusConflict)
		})

		a.Alternative("Create index - unknown type", func(a *biff.A) {
			resp := apiRequest("POST", "/collections/my-collection:createIndex").
				WithBodyJson(JSON{"name": "my-index", "type": "zzz", "field": "id"}).Do()

			errorMessage := resp.BodyJson().(JSON)["error"].(JSON)["message"].(string)
			biff.AssertEqual(errorMessage, "unexpected type 'zzz' instead of [map|btree|fts|pk]")
			biff.AssertEqual(resp.StatusCode, http.StatusBadRequest)
		})

		a.Alternative("Create index - existing data without the field", func(a *biff.A) {
			apiRequest("POST", "/collections/my-collection:insert").
				WithBodyJson(JSON{"id": "1", "name": "no email"}).Do()

			resp := apiRequest("POST", "/collections/my-collection:createIndex").
				WithBodyJson(JSON{"name": "by-email", "type": "map", "field": "email"}).Do()

			errorMessage := resp.BodyJson().(JSON)["error"].(JSON)["message"].(string)
			biff.AssertEqual(errorMessage, "error indexing existing data: field `email` is indexed and mandatory")
			biff.AssertEqual(resp.StatusCode, http.StatusUnprocessableEntity)

			resp = apiRequest("POST", "/collections/my-collection:listIndexes").Do()
			biff.AssertEqualJson(resp.BodyJson(), []JSON{})
		})

		a.Alternative("Drop collection - not found", func(a *biff.A) {
			resp := apiRequest("POST", "/collections/your-collection:dropCollection").Do()

			biff.AssertEqual(resp.StatusCode, http.StatusNotFound)
		})

		a.Alternative("Find with collection not found", func(a *biff.A) {

			resp := apiRequest("POST", "/collections/your-collection:find").
				WithBodyJson(JSON{}).Do()

			Save(resp, "Find - collection not found", ``)

			errorMessage := resp.BodyJson().(JSON)["error"].(JSON)["message"].(string)
			biff.AssertEqual(errorMessage, "collection not found")
			biff.AssertEqual(resp.StatusCode, http.StatusNotFound)
		})

		a.Alternative("Set defaults", func(a *biff.A) {
			resp := apiRequest("POST", "/collections/my-collection:setDefaults").
				WithBodyJson(JSON{
					"c":        "auto()",
					"n":        "auto()",
					"name":     "",
					"street":   "",
					"verified": false,
				}).Do()

			expectedBody := JSON{
				"id":       "uuid()",
				"c":        "auto()",
				"n":        "auto()",
				"name":     "",
				"street":   "",
				"verified": false,
			}
			biff.AssertEqualJson(resp.BodyJson(), expectedBody)

			a.Alternative("Insert with defaults - overwrite field", func(a *biff.A) {
				resp := apiRequest("POST", "/collections/my-collection:insert").
					WithBodyJson(JSON{
						"name": "fulanez",
					}).Do()
				expectedBody := JSON{
					"id":       resp.BodyJson().(JSON)["id"],
					"c":        1,
					"n":        1,
					"name":     "fulanez",
					"street":   "",
					"verified": false,
				}
				biff.AssertEqualJson(resp.BodyJson(), expectedBody)
			})

			a.Alternative("Insert with defaults - null field", func(a *biff.A) {
				resp := apiRequest("POST", "/collections/my-collection:insert").
					WithBodyString(`{"id":null,"name":"fulanez","street":null}`).Do()
				biff.AssertEqual(resp.StatusCode, http.StatusCreated)
				id, _ := resp.BodyJson().(JSON)["id"].(string)
				biff.AssertNotEqual(id, "")
				expectedBody := JSON{
					"id":       id,
					"c":        1,
					"n":        1,
					"name":     "fulanez",
					"street":   "",
					"verified": false,
				}
				biff.AssertEqualJson(resp.BodyJson(), expectedBody)
			})

			a.Alternative("Insert with defaults - new field", func(a *biff.A) {
				resp := apiRequest("POST", "/collections/my-collection:insert").
					WithBodyJson(JSON{
						"new": "field",
					}).Do()
				expectedBody := JSON{
					"id":       resp.BodyJson().(JSON)["id"],
					"c":        1,
					"n":        1,
					"name":     "",
					"street":   "",
					"verified": false,
					"new":      "field",
				}
				biff.AssertEqualJson(resp.BodyJson(), expectedBody)
			})

		})

		a.Alternative("Set defaults - example", func(a *biff.A) {
			resp := apiRequest("POST", "/collections/my-collection:setDefaults").
				WithBodyJson(JSON{
					"created_on": "unixnano()",
					"name":       "",
					"street":     "",
					"verified":   false,
				}).Do()

			Save(resp, "Set defaults", `

				The ´SetDefaults´ function is designed to automatically assign predefined default values to specific
				fields in a document when a new entry is added to a database collection. This ensures consistency and 
				completeness of data, especially for fields that require a default state or value.

				## Overview

				When you insert a new document into the collection, ´SetDefaults´ intervenes by checking for any fields 
				that have not been explicitly provided in the input document. For such fields, if default values have 
				been predefined using SetDefaults, those values are automatically added to the document before it is 
				inserted into the collection. This process is seamless and ensures that every new document adheres to 
				a defined structure and contains all necessary information.

				A field set to ´null´ counts as not provided, so it gets its default value too: inserting
				´{"id": null}´ with the default ´"id": "uuid()"´ stores a generated id. Any other value is kept,
				also ´false´, ´0´ and ´""´.

				## Example usage

				Consider a scenario where you are adding a new user record to a collection but only provide the user's
				name. If ´SetDefaults´ has been configured for the collection, it will automatically fill in any missing
				fields that have default values defined.

				### Input Document

				When you attempt to insert a document with just the user's name:

				´´´json
				{
				  "name": "Fulanez"
				}
				´´´

				### Predefined Defaults

				Assume the following default values have been set for the collection:

				´´´json
				{
					"id": "uuid()",      // A function generating a unique identifier
					"verified": false    // A boolean flag set to false by default
				}
				´´´
				
				### Resulting Document
				
				With ´SetDefaults´ applied, the document that gets inserted into the collection will include the missing
				fields with their default values:
				
				´´´json
				{
				  "id": "3bb5afae-c7b7-11ee-86b0-4f000ceb9a36", // Generated unique ID
				  "name": "Fulanez",                             // Provided by the user
				  "verified": false                              // Default value
				}
				´´´

				## Benefits

				* **Consistency**: Ensures that all documents in the collection follow a consistent structure, even when
				some data points are not provided during insertion.
				* **Completeness**: Guarantees that essential fields are always populated, either by the user or through
				default values, ensuring data integrity.
				* **Efficiency**: Saves time and effort by automating the assignment of common default values, reducing 
				the need for manual data entry or post-insertion updates.

				## Configuration

				To utilize ´SetDefaults´, you must first define the default values for the desired fields in your 
				collection's configuration. This typically involves specifying a field name and its corresponding 
				default value or function (e.g., uuid() for generating unique identifiers).

				It's important to note that ´SetDefaults´ only applies to new documents being inserted into the 
				collection. It does not affect documents that are already present in the collection or those being 
				updated.

				## Generative Functions in ´SetDefaults´

				´SetDefaults´ supports a variety of generative functions to automatically assign dynamic values to 
				fields in new documents. These functions are executed at the time of document insertion, ensuring that 
				each entry receives a unique or contextually appropriate value based on the specified function. Below is
				a list of supported generative functions:

				### 1. ´uuid()´

				**Description**: Generates a Universally Unique Identifier (UUID) for the document. This is particularly
				useful for assigning a unique identifier to each entry, ensuring that each document can be distinctly 
				identified within the collection.
				
				**Example Usage**: Ideal for fields requiring a unique ID, such as user identifiers, transaction IDs, etc.
				
				**Output Example**: ´"id": "3bb5afae-c7b7-11ee-86b0-4f000ceb9a36"´
				
				### 2. ´unixnano()´
				**Description**: Produces a numerical value representing the current time in Unix nanoseconds. This 
				function is handy for timestamping documents at the exact time of their creation, providing 
				high-resolution time tracking.
				
				**Example Usage**: Suitable for fields that need to record the precise time of document insertion, 
				like creation timestamps, log entries, etc.
				
				**Output Example**: ´"created_at": 16180339887467395´ (represents the number of nanoseconds since 
				January 1, 1970, 00:00:00 UTC)
				
				### 3. ´auto()´
				**Description**: Generates a number that grows with each insert, also across restarts: a document
				inserted later always gets a greater number. The numbers are not consecutive, there can be gaps
				(e.g. after a failed insert or a restart).
				
				**Example Usage**: Useful to keep the insertion order, such as a serial number, an order number, or
				any scenario where an increasing counter is needed.
				
				**Output Example**: ´"serial_number": 1023´ (greater than the number of any document inserted
				before)
				
				### Implementation Considerations

				When integrating generative functions with ´SetDefaults´, consider the following:
				
				**Uniqueness**: Functions like uuid() guarantee uniqueness, making them ideal for identifiers.

				**Temporal Precision**: unixnano() provides high-precision timestamps, useful for time-sensitive data.

				**Sequential Integrity**: auto() numbers always grow, beneficial for ordering or numbering entries.

				Ensure that the chosen generative function aligns with the field's purpose and the overall data model's 
				requirements. Proper configuration of ´SetDefaults´ with these functions enhances data integrity, 
				consistency, and utility within your application.

			`)

			expectedBody := JSON{
				"id":         "uuid()",
				"created_on": "unixnano()",
				"name":       "",
				"street":     "",
				"verified":   false,
			}
			biff.AssertEqualJson(resp.BodyJson(), expectedBody)
		})

		a.Alternative("Set defaults - auto", func(a *biff.A) {
			apiRequest("POST", "/collections/my-collection:setDefaults").
				WithBodyJson(JSON{
					"id": nil,
					"n":  "auto()",
				}).Do()

			a.Alternative("Insert multiple", func(a *biff.A) {
				for i := 1; i <= 4; i++ {
					resp := apiRequest("POST", "/collections/my-collection:insert").
						WithBodyJson(JSON{}).Do()

					expectedBody := JSON{
						"n": i,
					}
					biff.AssertEqualJson(resp.BodyJson(), expectedBody)
				}
			})

		})

	})

	a.Alternative("Insert on not existing collection", func(a *biff.A) {

		myDocument := JSON{
			"id": "my-id",
		}
		resp := apiRequest("POST", "/collections/my-collection:insert").
			WithBodyJson(myDocument).Do()

		expectedBody := map[string]any{
			"id": "my-id",
		}
		biff.AssertEqual(resp.BodyJson(), expectedBody)
		biff.AssertEqual(resp.StatusCode, http.StatusCreated)

		a.Alternative("List collection", func(a *biff.A) {

			resp := apiRequest("POST", "/collections/my-collection:find").
				WithBodyJson(JSON{}).Do()

			biff.AssertEqual(resp.BodyString(), "{\"id\":\"my-id\"}\n")
			biff.AssertEqual(resp.StatusCode, http.StatusOK)

		})

	})

	a.Alternative("Create collection with strong durability", func(a *biff.A) {
		resp := apiRequest("POST", "/collections").
			WithBodyJson(JSON{
				"name":       "my-collection",
				"durability": "strong",
			}).Do()
		Save(resp, "Create collection - strong durability", `
Writes are acknowledged only after they are fsynced to disk, so an
acknowledged write survives a process crash or a power loss. Bulk operations
group many documents in a single fsync. The default durability is `+"`relaxed`"+`:
writes are acknowledged once applied in memory and queued for the journal.
`)

		biff.AssertEqual(resp.StatusCode, http.StatusCreated)
		biff.AssertEqual(resp.BodyJson().(JSON)["durability"], "strong")

		a.Alternative("Insert, patch and remove", func(a *biff.A) {
			resp := apiRequest("POST", "/collections/my-collection:insert").
				WithBodyString(`{"id":"1","n":1}` + "\n" + `{"id":"2","n":2}` + "\n").Do()
			biff.AssertEqual(resp.StatusCode, http.StatusCreated)
			biff.AssertEqual(resp.BodyString(), `{"id":"1","n":1}`+"\n"+`{"id":"2","n":2}`+"\n")

			resp = apiRequest("POST", "/collections/my-collection:patch").
				WithBodyJson(JSON{"filter": JSON{"id": "1"}, "patch": JSON{"n": 10}}).Do()
			biff.AssertEqual(resp.StatusCode, http.StatusOK)
			biff.AssertEqual(resp.BodyString(), `{"id":"1","n":10}`+"\n")

			resp = apiRequest("POST", "/collections/my-collection:remove").
				WithBodyJson(JSON{"filter": JSON{"id": "2"}}).Do()
			biff.AssertEqual(resp.StatusCode, http.StatusOK)
			biff.AssertEqual(resp.BodyString(), `{"id":"2","n":2}`+"\n")

			resp = apiRequest("POST", "/collections/my-collection:find").
				WithBodyJson(JSON{"limit": 10}).Do()
			biff.AssertEqual(resp.BodyString(), `{"id":"1","n":10}`+"\n")
		})
	})

	a.Alternative("Create collection with unknown durability", func(a *biff.A) {
		resp := apiRequest("POST", "/collections").
			WithBodyJson(JSON{
				"name":       "my-collection",
				"durability": "eventually",
			}).Do()

		biff.AssertEqual(resp.StatusCode, http.StatusBadRequest)
	})

	// todo review this alternative
	a.Alternative("Create index on not existing collection", func(a *biff.A) {

		resp := apiRequest("POST", "/collections/my-collection:createIndex").
			WithBodyJson(JSON{
				"kind":  "map",
				"field": "id",
			}).Do()

		biff.AssertEqual(resp.StatusCode, http.StatusBadRequest) // "type" is missing
	})

}
