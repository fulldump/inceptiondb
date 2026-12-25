package collection

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/fulldump/inceptiondb/collection/records"
	"github.com/fulldump/inceptiondb/collection/stores"
	"github.com/fulldump/inceptiondb/simdscan"
)

// Record es la celda de nuestro FlatSlice
type Record struct {
	Data   []byte // El JSON puro
	Parsed any    // Espacio para caché del JSON parseado (Lazy)
	Active bool   // true si tiene datos, false si es un hueco
}

// collectionLockStripes is the number of write locks. Writes to the same id
// share a stripe, so their order in memory and in the WAL is the same.
const collectionLockStripesBits = 10
const collectionLockStripes = 1 << collectionLockStripesBits

type stripeLock struct {
	sync.Mutex
	// count of active records whose id maps to this stripe. A single shared
	// counter would bounce its cache line between cores on every write.
	count atomic.Int64
	// bytes is the payload size of those records
	bytes atomic.Int64
	_     [40]byte // padding to prevent false sharing between stripes
}

var ErrCollectionClosed = errors.New("collection closed")

// ErrDocumentNotObject rejects a document that is not a JSON object.
var ErrDocumentNotObject = errors.New("document must be a JSON object")

// Errors of the indexes, to check with errors.Is. Their messages say more.
var (
	ErrIndexAlreadyExists = errors.New("index already exists")
	ErrIndexNotFound      = errors.New("index not found")
	ErrIndexType          = errors.New("unknown index type")
	ErrIndexData          = errors.New("existing data does not meet the index")
)

// kindError has its own message and matches its kind and its cause with
// errors.Is.
type kindError struct {
	kind    error
	cause   error
	message string
}

func (e *kindError) Error() string { return e.message }

func (e *kindError) Unwrap() []error {
	if e.cause == nil {
		return []error{e.kind}
	}
	return []error{e.kind, e.cause}
}

func newKindError(kind, cause error, format string, a ...any) error {
	return &kindError{kind: kind, cause: cause, message: fmt.Sprintf(format, a...)}
}

type Collection struct {
	name       string
	filepath   atomic.Pointer[string]
	store      stores.Store
	records    records.Records[Record]
	newRecords func() records.Records[Record]
	autoID     atomic.Int64
	indexes    atomic.Pointer[map[string]Index]
	defaults   atomic.Pointer[map[string]any]
	locks      [collectionLockStripes]stripeLock
	closed     bool // guarded by every stripe: readable holding any, writable holding all
	durability string
	idxQueue   *indexQueue
}

type asyncIndexReq struct {
	op      uint8
	id      int64
	data    []byte
	oldData []byte
	done    chan struct{}
}

func NewCollection(name string, store stores.Store) *Collection {
	return NewCollectionBase(name, store, records.NewRecordsUltra[Record]())
}

func NewCollectionBase(name string, store stores.Store, rr records.Records[Record]) *Collection {
	return NewCollectionConfigured(name, store, rr, func() records.Records[Record] {
		return records.NewRecordsUltra[Record]()
	})
}

func NewCollectionConfigured(name string, store stores.Store, rr records.Records[Record], newRecords func() records.Records[Record]) *Collection {
	if newRecords == nil {
		newRecords = func() records.Records[Record] {
			return records.NewRecordsUltra[Record]()
		}
	}
	c := &Collection{
		name:       name,
		store:      store,
		records:    rr,
		newRecords: newRecords,
		idxQueue:   newIndexQueue(),
	}
	emptyPath := ""
	c.filepath.Store(&emptyPath)
	emptyIndexes := map[string]Index{}
	c.indexes.Store(&emptyIndexes)
	var emptyDefaults map[string]any = nil
	c.defaults.Store(&emptyDefaults)
	go c.indexWorker()
	return c
}

func (c *Collection) indexWorker() {
	c.idxQueue.run(func(batch []asyncIndexReq) {
		for _, req := range batch {
			if req.done != nil {
				close(req.done)
				continue
			}

			indexes := *c.indexes.Load()

			switch req.op {
			case stores.OpInsert:
				for _, idx := range indexes {
					if !idx.IsUnique() {
						_ = idx.Add(req.id, req.data)
					}
				}
			case stores.OpDelete:
				for _, idx := range indexes {
					if !idx.IsUnique() {
						_ = idx.Remove(req.id, req.oldData)
					}
				}
			case stores.OpUpdate:
				for _, idx := range indexes {
					if !idx.IsUnique() {
						_ = idx.Remove(req.id, req.oldData)
						_ = idx.Add(req.id, req.data)
					}
				}
			}
		}
	})
}

func (c *Collection) SyncIndexes() {
	mu := c.stripe(0)
	mu.Lock()
	if c.closed {
		mu.Unlock()
		return
	}
	done := make(chan struct{})
	c.idxQueue.push(asyncIndexReq{done: done})
	mu.Unlock()
	<-done
}

// stripe returns the write lock that serializes operations on id. The id is
// hashed (Fibonacci hashing) because consecutive ids of the same records
// shard are often written concurrently and must not share a stripe.
func (c *Collection) stripe(id int64) *stripeLock {
	return &c.locks[(uint64(id)*0x9E3779B97F4A7C15)>>(64-collectionLockStripesBits)]
}

// lockAll blocks every writer. Used by schema changes and Close.
func (c *Collection) lockAll() {
	for i := range c.locks {
		c.locks[i].Lock()
	}
}

func (c *Collection) unlockAll() {
	for i := range c.locks {
		c.locks[i].Unlock()
	}
}

// SetDurability sets how writes are acknowledged, see DurabilityStrong.
func (c *Collection) SetDurability(durability string) {
	c.durability = durability
}

func (c *Collection) Durability() string {
	if c.durability == "" {
		return DurabilityRelaxed
	}
	return c.durability
}

// Commit waits until every write previously made by the caller is durable
// (fsync) when wait is true or the collection has strong durability.
func (c *Collection) Commit(wait bool) error {
	if !wait && c.durability != DurabilityStrong {
		return nil
	}
	return c.store.Sync()
}

func (c *Collection) asyncIndexOp(op uint8, id int64, data []byte, oldData []byte) {
	c.idxQueue.push(asyncIndexReq{
		op:      op,
		id:      id,
		data:    data,
		oldData: oldData,
	})
}

func (c *Collection) SetFilepath(filepath string) {
	c.filepath.Store(&filepath)
}

func (c *Collection) Filepath() string {
	ptr := c.filepath.Load()
	if ptr == nil {
		return ""
	}
	return *ptr
}

func (c *Collection) Close() error {
	c.lockAll()
	wasClosed := c.closed
	c.closed = true
	c.unlockAll()
	if wasClosed {
		return nil
	}

	if c.idxQueue != nil {
		c.idxQueue.close()
	}
	if c.store == nil {
		return nil
	}
	return c.store.Close()
}

func (c *Collection) Count() int64 {
	var count int64
	for i := range c.locks {
		count += c.locks[i].count.Load()
	}
	return count
}

// DataSize returns the size in bytes of the documents.
func (c *Collection) DataSize() int64 {
	var size int64
	for i := range c.locks {
		size += c.locks[i].bytes.Load()
	}
	return size
}

// recordOverhead estimates the memory a record takes besides its payload.
const recordOverhead = int64(unsafe.Sizeof(Record{})) + 8 // + slot flag and padding

// MemorySize estimates the memory taken by the documents.
func (c *Collection) MemorySize() int64 {
	return c.DataSize() + c.Count()*recordOverhead
}

func (c *Collection) MaxID() int64 {
	if ul, ok := c.records.(*records.RecordsUltra[Record]); ok {
		return ul.MaxID()
	}
	var maxID int64
	c.records.Traverse(func(id int64, val Record) bool {
		if id > maxID {
			maxID = id
		}
		return true
	})
	return maxID
}

func (c *Collection) Defaults() map[string]any {
	defsPtr := c.defaults.Load()
	if defsPtr == nil || *defsPtr == nil {
		return nil
	}
	defs := *defsPtr
	out := make(map[string]any, len(defs))
	for k, v := range defs {
		out[k] = v
	}
	return out
}

func (c *Collection) ListIndexes() map[string]Index {
	idxPtr := c.indexes.Load()
	if idxPtr == nil {
		return nil
	}
	indexes := *idxPtr
	out := make(map[string]Index, len(indexes))
	for name, index := range indexes {
		out[name] = index
	}
	return out
}

func (c *Collection) Get(id int64) ([]byte, bool) {
	rec := c.records.Get(id)
	if !rec.Active {
		return nil, false
	}
	return rec.Data, true
}

func (c *Collection) Insert(jsonData []byte, wait bool) (int64, error) {
	id, err := c.InsertDeferred(jsonData)
	if err != nil {
		return 0, err
	}
	return id, c.Commit(wait)
}

// InsertDeferred inserts without waiting for durability, see Commit.
func (c *Collection) InsertDeferred(jsonData []byte) (int64, error) {
	// Reserve the id. The record stays invisible until it is in the journal,
	// so nobody can patch or delete it before its insert is logged.
	id := c.records.Insert(Record{Data: jsonData})

	mu := c.stripe(id)
	mu.Lock()
	defer mu.Unlock()

	if c.closed {
		c.records.Delete(id)
		return 0, ErrCollectionClosed
	}

	indexes := *c.indexes.Load()
	hasAsync, err := indexInsertSync(indexes, id, jsonData)
	if err != nil {
		c.records.Delete(id)
		return 0, err
	}

	if err := c.store.Append(stores.OpInsert, id, jsonData, false); err != nil {
		indexRemoveSync(indexes, id, jsonData)
		c.records.Delete(id)
		return 0, fmt.Errorf("journal write failed: %w", err)
	}

	c.records.Set(id, Record{Data: jsonData, Active: true})
	mu.count.Add(1)
	mu.bytes.Add(int64(len(jsonData)))

	if hasAsync {
		c.asyncIndexOp(stores.OpInsert, id, append([]byte(nil), jsonData...), nil)
	}

	return id, nil
}

func (c *Collection) Delete(id int64, wait bool) error {
	if err := c.DeleteDeferred(id); err != nil {
		return err
	}
	return c.Commit(wait)
}

// DeleteDeferred deletes without waiting for durability, see Commit.
func (c *Collection) DeleteDeferred(id int64) error {
	_, _, err := c.DeleteIfDeferred(id, nil)
	return err
}

// DeleteIfDeferred deletes the document only if it still exists and cond (nil:
// always) accepts it, see PatchIfDeferred. It returns the deleted document;
// ok is false when nothing was deleted.
func (c *Collection) DeleteIfDeferred(id int64, cond func(data []byte) bool) (deleted []byte, ok bool, err error) {
	mu := c.stripe(id)
	mu.Lock()
	defer mu.Unlock()

	if c.closed {
		return nil, false, ErrCollectionClosed
	}

	rec := c.records.Get(id)
	if !rec.Active || (cond != nil && !cond(rec.Data)) {
		return nil, false, nil
	}

	// Journal first: if it fails, nothing has changed
	if err := c.store.Append(stores.OpDelete, id, nil, false); err != nil {
		return nil, false, fmt.Errorf("journal write failed: %w", err)
	}

	indexes := *c.indexes.Load()
	hasAsync, _ := indexRemoveSync(indexes, id, rec.Data)
	if hasAsync {
		c.asyncIndexOp(stores.OpDelete, id, nil, append([]byte(nil), rec.Data...))
	}

	// Liberar memoria para el GC y marcar como inactivo
	c.records.Delete(id)
	mu.count.Add(-1)
	mu.bytes.Add(-int64(len(rec.Data)))

	return rec.Data, true, nil
}

// Recover lee el WAL y reconstruye el estado exacto de la base de datos
func (c *Collection) Recover() error { // nolint:gocyclo
	// 1. Limpiamos cualquier estado previo
	c.records = c.newRecords()
	emptyIndexes := map[string]Index{}
	c.indexes.Store(&emptyIndexes)
	var emptyDefaults map[string]any = nil
	c.defaults.Store(&emptyDefaults)
	for i := range c.locks {
		c.locks[i].count.Store(0)
		c.locks[i].bytes.Store(0)
	}

	var localMaxID int64 = 0

	// 2. Función que reacciona a cada línea del Journal
	err := c.store.Replay(func(op uint8, id int64, data []byte) error {
		if id > localMaxID {
			localMaxID = id
		}

		switch op {
		case stores.OpInsert, stores.OpUpdate:
			// Si es un update, comprobamos si ya había un dato anterior para limpiar los índices
			rec := c.records.Get(id)
			if rec.Active {
				indexRemoveFull(*c.indexes.Load(), id, rec.Data)
			}

			wasActive := rec.Active
			c.records.Set(id, Record{
				Data:   data,
				Active: true,
			})
			if !wasActive {
				c.stripe(id).count.Add(1)
			}
			c.stripe(id).bytes.Add(int64(len(data) - len(rec.Data)))

			indexInsertFull(*c.indexes.Load(), id, data)

		case stores.OpDelete:
			rec := c.records.Get(id)
			if rec.Active {
				indexRemoveFull(*c.indexes.Load(), id, rec.Data)
				c.stripe(id).count.Add(-1)
				c.stripe(id).bytes.Add(-int64(len(rec.Data)))
				c.records.Delete(id)
			}

		case stores.OpCreateIndex:
			cmd := &CreateIndexCommand{}
			if err := json.Unmarshal(data, cmd); err != nil {
				return err
			}

			index, err := newIndexFromCreateCommand(cmd)
			if err != nil {
				return err
			}

			oldIdxes := *c.indexes.Load()
			newIdxes := make(map[string]Index, len(oldIdxes)+1)
			for k, v := range oldIdxes {
				newIdxes[k] = v
			}
			newIdxes[cmd.Name] = index
			c.indexes.Store(&newIdxes)

			for i := int64(0); i <= localMaxID; i++ {
				rec := c.records.Get(i)
				if rec.Active {
					if err := index.Add(i, rec.Data); err != nil {
						return fmt.Errorf("error indexing existing data: %w", err)
					}
				}
			}

		case stores.OpDropIndex:
			cmd := &DropIndexCommand{}
			if err := json.Unmarshal(data, cmd); err == nil {
				oldIdxes := *c.indexes.Load()
				newIdxes := make(map[string]Index, len(oldIdxes))
				for k, v := range oldIdxes {
					if k != cmd.Name {
						newIdxes[k] = v
					}
				}
				c.indexes.Store(&newIdxes)
			}

		case stores.OpSetDefaults:
			var defaults map[string]any
			if err := json.Unmarshal(data, &defaults); err == nil {
				c.defaults.Store(&defaults)
			}

		default:
			return fmt.Errorf("operación desconocida en el WAL: %d", op)
		}

		return nil
	})

	c.autoID.Store(c.Count())
	c.restoreAutoID()

	if err != nil {
		return fmt.Errorf("error recuperando datos: %v", err)
	}

	fmt.Printf("Recuperación exitosa: maxID = %d\n", localMaxID)

	return nil
}

func (c *Collection) CreateIndex(name string, options interface{}) error {
	c.lockAll()
	defer c.unlockAll()

	if c.closed {
		return ErrCollectionClosed
	}

	idxMap := *c.indexes.Load()
	if _, exists := idxMap[name]; exists {
		return newKindError(ErrIndexAlreadyExists, nil, "index '%s' already exists", name)
	}

	var index Index
	var typeStr string

	switch value := options.(type) {
	case *IndexMapOptions:
		typeStr = "map"
		index = NewIndexMap(value)
	case *IndexBTreeOptions:
		typeStr = "btree"
		index = NewIndexBTree(value)
	case *IndexFTSOptions:
		typeStr = "fts"
		index = NewIndexFTS(value)
	case *IndexPKOptions:
		typeStr = "pk"
		index = NewIndexPK(value)
	default:
		return newKindError(ErrIndexType, nil, "unexpected options parameters, it should be [*IndexMapOptions|*IndexBTreeOptions|*IndexFTSOptions|*IndexPKOptions]")
	}

	// Writers are blocked; apply pending async index operations so none of
	// them reaches the new index after the backfill.
	done := make(chan struct{})
	c.idxQueue.push(asyncIndexReq{done: done})
	<-done

	newIdxMap := make(map[string]Index, len(idxMap)+1)
	for k, v := range idxMap {
		newIdxMap[k] = v
	}
	newIdxMap[name] = index
	c.indexes.Store(&newIdxMap)

	// Llenar el índice con los datos existentes
	maxID := c.MaxID()
	for i := int64(0); i <= maxID; i++ {
		rec := c.records.Get(i)
		if !rec.Active {
			continue
		}
		if err := index.Add(i, rec.Data); err != nil {
			// En caso de error, podríamos hacer rollback borbrando el index de c.indexes.
			// Pero por ahora, devolvemos el error y lo removemos.
			c.indexes.Store(&idxMap)
			return newKindError(ErrIndexData, err, "error indexing existing data: %s", err)
		}
	}

	// Persistir la creación
	payload, err := json.Marshal(&CreateIndexCommand{
		Name:    name,
		Type:    typeStr,
		Options: options,
	})
	if err != nil {
		c.indexes.Store(&idxMap)
		return fmt.Errorf("json encode payload: %w", err)
	}

	if err := c.store.Append(stores.OpCreateIndex, 0, payload, true); err != nil {
		c.indexes.Store(&idxMap)
		return err
	}
	return nil
}

func (c *Collection) Index(name string, options interface{}) error {
	return c.CreateIndex(name, options)
}

func (c *Collection) DropIndex(name string) error {
	c.lockAll()
	defer c.unlockAll()

	if c.closed {
		return ErrCollectionClosed
	}

	idxMap := *c.indexes.Load()
	if _, exists := idxMap[name]; !exists {
		return newKindError(ErrIndexNotFound, nil, "dropIndex: index '%s' not found", name)
	}

	newIdxMap := make(map[string]Index, len(idxMap))
	for k, v := range idxMap {
		if k != name {
			newIdxMap[k] = v
		}
	}
	c.indexes.Store(&newIdxMap)

	payload, err := json.Marshal(&DropIndexCommand{
		Name: name,
	})
	if err != nil {
		return fmt.Errorf("json encode payload: %w", err)
	}

	return c.store.Append(stores.OpDropIndex, 0, payload, true)
}

func (c *Collection) TraverseIndex(name string, options []byte, f func(id int64, data []byte) bool) error {
	idxMap := *c.indexes.Load()
	index, exists := idxMap[name]
	if !exists {
		return newKindError(ErrIndexNotFound, nil, "index '%s' not found", name)
	}

	index.Traverse(options, func(id int64, data []byte) bool {
		if data == nil {
			resolved, ok := c.Get(id)
			if !ok {
				return true
			}
			return f(id, resolved)
		}
		return f(id, data)
	})
	return nil
}

// TraverseIndexForUpdate is TraverseIndex for callbacks that write to the
// collection. TraverseIndex holds the lock of the index while it calls f, and
// a write that changes the index waits for that lock: forever, if f does it.
// Here f runs without locks and is called once per document at most, even if
// f moves it forward in the index.
//
// The index may change meanwhile: matches tells whether a document (its
// current payload, see PatchIfDeferred) is still one the traversal looks for.
func (c *Collection) TraverseIndexForUpdate(name string, options []byte, f func(id int64, data []byte, matches func(data []byte) bool) bool) error {
	index, exists := (*c.indexes.Load())[name]
	if !exists {
		return newKindError(ErrIndexNotFound, nil, "index '%s' not found", name)
	}

	matches := func([]byte) bool { return true }
	if m, ok := index.(indexMatcher); ok {
		matches = m.matcher(options)
	}
	visit := func(id int64) bool {
		data, ok := c.Get(id)
		if !ok || !matches(data) {
			return true
		}
		return f(id, data, matches)
	}

	if b, ok := index.(*IndexBtree); ok {
		b.traverseUnlocked(options, visit)
		return nil
	}

	var ids []int64
	index.Traverse(options, func(id int64, _ []byte) bool {
		ids = append(ids, id)
		return true
	})
	for _, id := range ids {
		if !visit(id) {
			break
		}
	}
	return nil
}

func newIndexFromCreateCommand(cmd *CreateIndexCommand) (Index, error) {
	if cmd == nil {
		return nil, fmt.Errorf("nil create index command")
	}

	if cmd.Options == nil {
		return nil, fmt.Errorf("index '%s' has nil options", cmd.Name)
	}

	optionsData, err := json.Marshal(cmd.Options)
	if err != nil {
		return nil, fmt.Errorf("marshal index options: %w", err)
	}

	switch cmd.Type {
	case "map":
		options := &IndexMapOptions{}
		if err := json.Unmarshal(optionsData, options); err != nil {
			return nil, fmt.Errorf("decode map index options: %w", err)
		}
		return NewIndexMap(options), nil
	case "btree":
		options := &IndexBTreeOptions{}
		if err := json.Unmarshal(optionsData, options); err != nil {
			return nil, fmt.Errorf("decode btree index options: %w", err)
		}
		return NewIndexBTree(options), nil
	case "fts":
		options := &IndexFTSOptions{}
		if err := json.Unmarshal(optionsData, options); err != nil {
			return nil, fmt.Errorf("decode fts index options: %w", err)
		}
		return NewIndexFTS(options), nil
	case "pk":
		options := &IndexPKOptions{}
		if err := json.Unmarshal(optionsData, options); err != nil {
			return nil, fmt.Errorf("decode pk index options: %w", err)
		}
		return NewIndexPK(options), nil
	default:
		return nil, fmt.Errorf("unexpected index type '%s'", cmd.Type)
	}
}

func (c *Collection) FindOne(data interface{}) error { // nolint:gocyclo
	// Just get the first one
	rows := c.Scan()
	if rows.Next() {
		_, payload := rows.Read()
		return json.Unmarshal(payload, data)
	}
	return fmt.Errorf("collection is empty")
}

func (c *Collection) TraverseRecords(f func(id int64, data []byte) bool) {
	c.records.Traverse(func(id int64, val Record) bool {
		if !val.Active {
			return true // continue traversing
		}
		return f(id, val.Data)
	})
}

func (c *Collection) Traverse(f func(data []byte)) {
	c.TraverseRecords(func(id int64, data []byte) bool {
		f(data)
		return true
	})
}

func (c *Collection) TraverseRange(from, to int, f func(data []byte)) {
	count := 0
	rows := c.Scan()
	for rows.Next() {
		if count >= to && to > 0 {
			break
		}
		if count >= from {
			_, payload := rows.Read()
			f(payload)
		}
		count++
	}
}

func (c *Collection) SetDefaults(defaults map[string]any) error {
	c.lockAll()
	defer c.unlockAll()

	if c.closed {
		return ErrCollectionClosed
	}

	payload, err := json.Marshal(defaults)
	if err != nil {
		return fmt.Errorf("json encode payload: %w", err)
	}

	if err := c.store.Append(stores.OpSetDefaults, 0, payload, true); err != nil {
		return err
	}
	c.defaults.Store(&defaults)
	c.restoreAutoID()
	return nil
}

// restoreAutoID makes auto() continue after the largest number already in
// its fields: Count() falls behind it once documents are deleted. auto() only
// has to grow, gaps are fine.
func (c *Collection) restoreAutoID() {
	var fields []string
	for k, v := range c.Defaults() {
		if v == "auto()" {
			fields = append(fields, k)
		}
	}
	if len(fields) == 0 {
		return
	}

	maxAuto := c.autoID.Load()
	c.records.Traverse(func(id int64, rec Record) bool {
		for _, k := range fields {
			val, t, err := simdscan.GetField(rec.Data, k)
			if err != nil || t != simdscan.TypeNumber {
				continue
			}
			n, err := strconv.ParseFloat(string(val), 64)
			if err == nil && n > float64(maxAuto) && n < math.MaxInt64 {
				maxAuto = int64(n)
			}
		}
		return true
	})
	c.autoID.Store(maxAuto)
}

func (c *Collection) InsertMap(item map[string]any, wait bool) (int64, error) {
	id, err := c.InsertMapDeferred(item)
	if err != nil {
		return 0, err
	}
	return id, c.Commit(wait)
}

// InsertMapDeferred inserts without waiting for durability, see Commit.
func (c *Collection) InsertMapDeferred(item map[string]any) (int64, error) {
	defsPtr := c.defaults.Load()
	var defs map[string]any
	if defsPtr != nil {
		defs = *defsPtr
	}

	auto := c.autoID.Add(1)

	for k, v := range defs {
		if item[k] != nil {
			continue
		}
		switch v {
		case "uuid()":
			item[k] = FastUUID()
		case "unixnano()":
			item[k] = time.Now().UnixNano()
		case "auto()":
			item[k] = auto
		default:
			item[k] = v
		}
	}

	payload, err := json.Marshal(item)
	if err != nil {
		return 0, fmt.Errorf("json encode payload: %w", err)
	}

	return c.InsertDeferred(payload)
}

func (c *Collection) InsertJSON(payload []byte, wait bool) (int64, error) {
	id, err := c.InsertJSONDeferred(payload)
	if err != nil {
		return 0, err
	}
	return id, c.Commit(wait)
}

// InsertJSONDeferred inserts without waiting for durability, see Commit.
func (c *Collection) InsertJSONDeferred(payload []byte) (int64, error) {
	if trimmed := bytes.TrimSpace(payload); len(trimmed) == 0 || trimmed[0] != '{' {
		return 0, ErrDocumentNotObject
	}

	defsPtr := c.defaults.Load()
	var defs map[string]any
	if defsPtr != nil {
		defs = *defsPtr
	}

	if len(defs) == 0 {
		return c.InsertDeferred(bytes.Clone(payload))
	}

	auto := c.autoID.Add(1)
	changed := false
	var item map[string]any

	for k, v := range defs {
		// A null field counts as not set, like in InsertMapDeferred
		_, t, err := simdscan.GetField(payload, k)
		if err == nil && t != simdscan.TypeNull {
			continue
		}

		if !changed {
			changed = true
			item = map[string]any{}
			if err := json.Unmarshal(payload, &item); err != nil {
				return 0, fmt.Errorf("json decode payload: %w", err)
			}
		}

		switch v {
		case "uuid()":
			item[k] = FastUUID()
		case "unixnano()":
			item[k] = time.Now().UnixNano()
		case "auto()":
			item[k] = auto
		default:
			item[k] = v
		}
	}

	if !changed {
		return c.InsertDeferred(bytes.Clone(payload))
	}

	payload, err := json.Marshal(item)
	if err != nil {
		return 0, fmt.Errorf("json encode payload: %w", err)
	}

	return c.InsertDeferred(payload)
}
