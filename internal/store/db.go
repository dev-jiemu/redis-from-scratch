package store

import "time"

// Type is the logical data type of an Object.
type Type uint8

const (
	TypeString Type = iota
	TypeList
	TypeHash
	TypeSet
	TypeZSet
)

// Object is a value stored under a key (Redis robj). Later phases add more
// types and encodings.
type Object struct {
	Type Type
	// Str must never be modified in place; replace it with a new slice instead.
	// A reply shares these bytes with a connection goroutine that copies them
	// after the executor has moved on, so in-place changes would be a data race.
	Str []byte // TypeString
	// List must never be modified in place either; replace it with a new
	// slice (or a re-slice of the old one) instead. Elements are immutable.
	List [][]byte            // TypeList
	Hash map[string][]byte   // TypeHash
	Set  map[string]struct{} // TypeSet
	ZSet *ZSet               // TypeZSet
}

// NewString returns a string Object that owns s.
func NewString(s []byte) *Object {
	return &Object{Type: TypeString, Str: s}
}

// NewList returns a list Object that owns items.
func NewList(items [][]byte) *Object {
	return &Object{Type: TypeList, List: items}
}

// NewHash returns a hash Object that owns h.
func NewHash(h map[string][]byte) *Object {
	return &Object{Type: TypeHash, Hash: h}
}

// NewSet returns a set Object that owns s.
func NewSet(s map[string]struct{}) *Object {
	return &Object{Type: TypeSet, Set: s}
}

// NewZSet returns a ZSet Object that owns z.
func NewZSet(z *ZSet) *Object {
	return &Object{Type: TypeZSet, ZSet: z}
}

// Clock supplies the current time in Unix milliseconds. Tests inject a fake one
// so expiry can be checked without sleeping.
type Clock interface {
	Now() int64
}

type systemClock struct{}

func (systemClock) Now() int64 { return time.Now().UnixMilli() }

// DB is the in-memory keyspace. It is not safe for concurrent use: the server
// runs every command on a single executor goroutine, so it needs no locking.
type DB struct {
	data map[string]*Object
	// expires maps a key to its absolute expiry time in Unix milliseconds.
	// Only keys that exist in data and have a TTL appear here. Every method
	// that looks a key up first drops it if its time has passed (lazy expiry).
	expires map[string]int64
	clock   Clock
	// dirty counts changes made to the keyspace. The dispatcher compares it
	// before and after a write command to learn whether the command really
	// changed anything (and so belongs in the AOF). Lazy and active expiry do
	// not count.
	dirty uint64
}

func New() *DB {
	return NewWithClock(systemClock{})
}

// NewWithClock returns a DB that reads the time from clock.
func NewWithClock(clock Clock) *DB {
	return &DB{data: make(map[string]*Object), expires: make(map[string]int64), clock: clock}
}

// Now returns the current time in Unix milliseconds.
func (db *DB) Now() int64 {
	return db.clock.Now()
}

// expireIfNeeded deletes key when its expiry time has passed and reports
// whether it did. Like Redis, a key is still alive during its expiry
// millisecond. Every method that reads or updates a key calls it first.
func (db *DB) expireIfNeeded(key string) bool {
	at, ok := db.expires[key]
	if !ok || db.clock.Now() <= at {
		return false
	}
	delete(db.data, key)
	delete(db.expires, key)
	return true
}

// Get returns the object stored at key.
func (db *DB) Get(key string) (*Object, bool) {
	db.expireIfNeeded(key)
	obj, ok := db.data[key]
	return obj, ok
}

// Set stores obj at key with SET semantics: it replaces any existing value and
// discards the key's TTL.
func (db *DB) Set(key string, obj *Object) {
	db.dirty++
	db.data[key] = obj
	delete(db.expires, key)
}

// Replace stores obj at key but keeps the key's TTL. Commands that modify an
// existing value (INCR, APPEND, LPUSH, LPOP, ...) use it, as Redis keeps the
// TTL across such writes.
func (db *DB) Replace(key string, obj *Object) {
	db.expireIfNeeded(key)
	db.dirty++
	db.data[key] = obj
}

// Delete removes key and reports whether it existed.
func (db *DB) Delete(key string) bool {
	db.expireIfNeeded(key)
	_, ok := db.data[key]
	delete(db.data, key)
	delete(db.expires, key)
	if ok {
		db.dirty++
	}
	return ok
}

func (db *DB) Exists(key string) bool {
	db.expireIfNeeded(key)
	_, ok := db.data[key]
	return ok
}

// Len returns the number of keys, including expired ones not yet removed.
func (db *DB) Len() int {
	return len(db.data)
}

// SetExpire sets the absolute expiry time (Unix ms) of key. It reports false,
// leaving nothing behind, when the key does not exist.
func (db *DB) SetExpire(key string, atMs int64) bool {
	db.expireIfNeeded(key)
	if _, ok := db.data[key]; !ok {
		return false
	}
	db.expires[key] = atMs
	db.dirty++
	return true
}

// ExpireAt returns the expiry time (Unix ms) of key and whether it has one.
func (db *DB) ExpireAt(key string) (int64, bool) {
	db.expireIfNeeded(key)
	at, ok := db.expires[key]
	return at, ok
}

// Persist removes the TTL of key and reports whether it had one.
func (db *DB) Persist(key string) bool {
	db.expireIfNeeded(key)
	_, ok := db.expires[key]
	delete(db.expires, key)
	if ok {
		db.dirty++
	}
	return ok
}

// Dirty returns the number of changes made so far; see the dirty field.
func (db *DB) Dirty() uint64 {
	return db.dirty
}

// MarkDirty records a change made to a value in place. Commands that edit a
// hash, set or sorted set without going through Set or Replace must call it.
func (db *DB) MarkDirty() {
	db.dirty++
}

const (
	// activeExpireSamples is how many TTL keys one sampling pass inspects
	// (Redis ACTIVE_EXPIRE_CYCLE_KEYS_PER_LOOP).
	activeExpireSamples = 20
	// activeExpireRepeatPercent: another pass runs while more than this share
	// of the sample was expired (Redis ACTIVE_EXPIRE_CYCLE_ACCEPTABLE_STALE).
	activeExpireRepeatPercent = 25
)

// ActiveExpireCycle removes expired keys that nobody has accessed, which lazy
// expiry alone would keep in memory forever. It samples up to 20 keys that have
// a TTL, deletes the expired ones, and samples again while more than 25% of the
// last sample was expired. It returns how many keys it deleted.
//
// The caller is the single executor goroutine, so every pass delays the commands
// queued behind it. The loop therefore stops once budget has elapsed, even if
// many expired keys remain, and the next cycle continues. At least one pass
// always runs, so a budget of 0 means exactly one pass; the cycle overshoots the
// budget by at most one pass (20 keys).
func (db *DB) ActiveExpireCycle(budget time.Duration) int {
	start := time.Now()
	var deleted int
	for {
		sampled, expired := db.sampleExpires()
		deleted += expired
		if sampled == 0 || expired*100/sampled <= activeExpireRepeatPercent {
			return deleted
		}
		if time.Since(start) >= budget {
			return deleted
		}
	}
}

// sampleExpires inspects up to activeExpireSamples keys with a TTL, deletes the
// expired ones and returns how many it looked at and how many it deleted. Go
// starts a map range at a random position, so successive passes look at
// different keys. Keys that share a bucket are not independent samples, which
// is coarser than Redis's dictGetSomeKeys.
func (db *DB) sampleExpires() (sampled, expired int) {
	now := db.clock.Now()
	for key, at := range db.expires {
		if sampled == activeExpireSamples {
			break
		}
		sampled++
		if now > at {
			delete(db.data, key)
			delete(db.expires, key)
			expired++
		}
	}
	return sampled, expired
}
