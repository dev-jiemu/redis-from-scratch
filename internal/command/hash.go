package command

import (
	"redis-from-scratch/internal/protocol"
	"redis-from-scratch/internal/store"
)

// getHash returns the hash at key. obj is nil when the key does not exist;
// errv is non-nil when the key holds another type.
func getHash(db *store.DB, key string) (obj *store.Object, errv *protocol.Value) {
	obj, ok := db.Get(key)
	if !ok {
		return nil, nil
	}
	if obj.Type != store.TypeHash {
		e := errWrongType()
		return nil, &e
	}
	return obj, nil
}

func hset(db *store.DB, args [][]byte) protocol.Value {
	pairs := args[2:]
	if len(pairs)%2 != 0 {
		return wrongArity("hset")
	}
	key := string(args[1])
	obj, errv := getHash(db, key)
	if errv != nil {
		return *errv
	}
	var h map[string][]byte
	if obj != nil {
		h = obj.Hash
	} else {
		h = make(map[string][]byte, len(pairs)/2)
	}
	var added int64
	for i := 0; i < len(pairs); i += 2 {
		field := string(pairs[i])
		if _, exists := h[field]; !exists {
			added++
		}
		h[field] = pairs[i+1]
	}
	if obj == nil {
		db.Set(key, store.NewHash(h))
	} else {
		// Like Redis, HSET on an existing hash counts as a change even when
		// the values are the same.
		db.MarkDirty()
	}
	return integer(added)
}

func hget(db *store.DB, args [][]byte) protocol.Value {
	obj, errv := getHash(db, string(args[1]))
	if errv != nil {
		return *errv
	}
	if obj == nil {
		return protocol.Value{Kind: protocol.BulkString, Null: true}
	}
	val, ok := obj.Hash[string(args[2])]
	if !ok {
		return protocol.Value{Kind: protocol.BulkString, Null: true}
	}
	return bulk(val)
}

func hdel(db *store.DB, args [][]byte) protocol.Value {
	key := string(args[1])
	obj, errv := getHash(db, key)
	if errv != nil {
		return *errv
	}
	if obj == nil {
		return integer(0)
	}
	var deleted int64
	for _, field := range args[2:] {
		if _, ok := obj.Hash[string(field)]; ok {
			delete(obj.Hash, string(field))
			deleted++
		}
	}
	if deleted > 0 {
		db.MarkDirty()
	}
	if len(obj.Hash) == 0 {
		db.Delete(key)
	}
	return integer(deleted)
}

func hgetall(db *store.DB, args [][]byte) protocol.Value {
	obj, errv := getHash(db, string(args[1]))
	if errv != nil {
		return *errv
	}
	if obj == nil {
		return protocol.Value{Kind: protocol.Array, Array: []protocol.Value{}}
	}
	elems := make([]protocol.Value, 0, len(obj.Hash)*2)
	for k, v := range obj.Hash {
		elems = append(elems, bulk([]byte(k)))
		elems = append(elems, bulk(v))
	}
	return protocol.Value{Kind: protocol.Array, Array: elems}
}

func hlen(db *store.DB, args [][]byte) protocol.Value {
	obj, errv := getHash(db, string(args[1]))
	if errv != nil {
		return *errv
	}
	if obj == nil {
		return integer(0)
	}
	return integer(int64(len(obj.Hash)))
}
