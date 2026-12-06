package command

import (
	"redis-from-scratch/internal/protocol"
	"redis-from-scratch/internal/store"
)

// getSet returns the set at key. obj is nil when the key does not exist;
// errv is non-nil when the key holds another type.
func getSet(db *store.DB, key string) (obj *store.Object, errv *protocol.Value) {
	obj, ok := db.Get(key)
	if !ok {
		return nil, nil
	}
	if obj.Type != store.TypeSet {
		e := errWrongType()
		return nil, &e
	}
	return obj, nil
}

func sadd(db *store.DB, args [][]byte) protocol.Value {
	key := string(args[1])
	obj, errv := getSet(db, key)
	if errv != nil {
		return *errv
	}
	var s map[string]struct{}
	if obj != nil {
		s = obj.Set
	} else {
		s = make(map[string]struct{}, len(args)-2)
	}
	var added int64
	for _, member := range args[2:] {
		m := string(member)
		if _, exists := s[m]; !exists {
			s[m] = struct{}{}
			added++
		}
	}
	if obj == nil {
		db.Set(key, store.NewSet(s))
	} else if added > 0 {
		db.MarkDirty()
	}
	return integer(added)
}

func srem(db *store.DB, args [][]byte) protocol.Value {
	key := string(args[1])
	obj, errv := getSet(db, key)
	if errv != nil {
		return *errv
	}
	if obj == nil {
		return integer(0)
	}
	var removed int64
	for _, member := range args[2:] {
		m := string(member)
		if _, ok := obj.Set[m]; ok {
			delete(obj.Set, m)
			removed++
		}
	}
	if removed > 0 {
		db.MarkDirty()
	}
	if len(obj.Set) == 0 {
		db.Delete(key)
	}
	return integer(removed)
}

func smembers(db *store.DB, args [][]byte) protocol.Value {
	obj, errv := getSet(db, string(args[1]))
	if errv != nil {
		return *errv
	}
	if obj == nil {
		return protocol.Value{Kind: protocol.Array, Array: []protocol.Value{}}
	}
	elems := make([]protocol.Value, 0, len(obj.Set))
	for m := range obj.Set {
		elems = append(elems, bulk([]byte(m)))
	}
	return protocol.Value{Kind: protocol.Array, Array: elems}
}

func sismember(db *store.DB, args [][]byte) protocol.Value {
	obj, errv := getSet(db, string(args[1]))
	if errv != nil {
		return *errv
	}
	if obj == nil {
		return integer(0)
	}
	if _, ok := obj.Set[string(args[2])]; ok {
		return integer(1)
	}
	return integer(0)
}

func sinter(db *store.DB, args [][]byte) protocol.Value {
	keys := args[1:]
	// Validate all types first; collect sets.
	sets := make([]map[string]struct{}, 0, len(keys))
	for _, key := range keys {
		obj, errv := getSet(db, string(key))
		if errv != nil {
			return *errv
		}
		if obj == nil {
			// Missing key is treated as empty set → intersection is empty.
			return protocol.Value{Kind: protocol.Array, Array: []protocol.Value{}}
		}
		sets = append(sets, obj.Set)
	}

	// Intersect: iterate over smallest set for efficiency.
	smallest := sets[0]
	for _, s := range sets[1:] {
		if len(s) < len(smallest) {
			smallest = s
		}
	}
	elems := make([]protocol.Value, 0)
	for m := range smallest {
		inAll := true
		for _, s := range sets {
			if _, ok := s[m]; !ok {
				inAll = false
				break
			}
		}
		if inAll {
			elems = append(elems, bulk([]byte(m)))
		}
	}
	return protocol.Value{Kind: protocol.Array, Array: elems}
}
