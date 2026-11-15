package command

import (
	"math"
	"strconv"
	"strings"

	"redis-from-scratch/internal/protocol"
	"redis-from-scratch/internal/store"
)

// getZSet returns the ZSet at key. obj is nil when the key does not exist;
// errv is non-nil when the key holds another type.
func getZSet(db *store.DB, key string) (obj *store.Object, errv *protocol.Value) {
	obj, ok := db.Get(key)
	if !ok {
		return nil, nil
	}
	if obj.Type != store.TypeZSet {
		e := errWrongType()
		return nil, &e
	}
	return obj, nil
}

// formatScore converts a score float to its string representation as Redis
// does (%.17g equivalent).
func formatScore(s float64) []byte {
	switch {
	case math.IsInf(s, 1):
		return []byte("inf")
	case math.IsInf(s, -1):
		return []byte("-inf")
	default:
		return []byte(strconv.FormatFloat(s, 'g', 17, 64))
	}
}

// parseScoreBound parses a ZRANGEBYSCORE bound (supports "-inf", "+inf",
// "(value" for exclusive, and plain float strings).
func parseScoreBound(b []byte) (score float64, exclusive bool, err error) {
	if len(b) > 0 && b[0] == '(' {
		exclusive = true
		b = b[1:]
	}
	s := strings.ToLower(string(b))
	switch s {
	case "-inf":
		return math.Inf(-1), exclusive, nil
	case "+inf", "inf":
		return math.Inf(1), exclusive, nil
	}
	score, err = strconv.ParseFloat(string(b), 64)
	return
}

func zadd(db *store.DB, args [][]byte) protocol.Value {
	pairs := args[2:]
	if len(pairs)%2 != 0 {
		return wrongArity("zadd")
	}
	key := string(args[1])
	obj, errv := getZSet(db, key)
	if errv != nil {
		return *errv
	}
	var z *store.ZSet
	if obj != nil {
		z = obj.ZSet
	} else {
		z = store.NewZSetValue()
	}
	var added int64
	for i := 0; i < len(pairs); i += 2 {
		score, err := strconv.ParseFloat(string(pairs[i]), 64)
		if err != nil || math.IsNaN(score) {
			return errNotFloat()
		}
		if z.Add(score, string(pairs[i+1])) {
			added++
		}
	}
	if obj == nil {
		db.Set(key, store.NewZSet(z))
	}
	return integer(added)
}

func zscore(db *store.DB, args [][]byte) protocol.Value {
	obj, errv := getZSet(db, string(args[1]))
	if errv != nil {
		return *errv
	}
	if obj == nil {
		return protocol.Value{Kind: protocol.BulkString, Null: true}
	}
	s, ok := obj.ZSet.Score(string(args[2]))
	if !ok {
		return protocol.Value{Kind: protocol.BulkString, Null: true}
	}
	return bulk(formatScore(s))
}

func zrange(db *store.DB, args [][]byte) protocol.Value {
	start, err := strconv.ParseInt(string(args[2]), 10, 64)
	if err != nil {
		return errNotInteger()
	}
	stop, err := strconv.ParseInt(string(args[3]), 10, 64)
	if err != nil {
		return errNotInteger()
	}
	obj, errv := getZSet(db, string(args[1]))
	if errv != nil {
		return *errv
	}
	if obj == nil {
		return protocol.Value{Kind: protocol.Array, Array: []protocol.Value{}}
	}
	members := obj.ZSet.RangeByRank(start, stop)
	elems := make([]protocol.Value, len(members))
	for i, m := range members {
		elems[i] = bulk([]byte(m))
	}
	return protocol.Value{Kind: protocol.Array, Array: elems}
}

func zrangebyscore(db *store.DB, args [][]byte) protocol.Value {
	minScore, minEx, err := parseScoreBound(args[2])
	if err != nil {
		return errNotFloat()
	}
	maxScore, maxEx, err := parseScoreBound(args[3])
	if err != nil {
		return errNotFloat()
	}
	obj, errv := getZSet(db, string(args[1]))
	if errv != nil {
		return *errv
	}
	if obj == nil {
		return protocol.Value{Kind: protocol.Array, Array: []protocol.Value{}}
	}
	rs := store.NewRangeSpec(minScore, maxScore, minEx, maxEx)
	members := obj.ZSet.RangeByScore(rs)
	elems := make([]protocol.Value, len(members))
	for i, m := range members {
		elems[i] = bulk([]byte(m))
	}
	return protocol.Value{Kind: protocol.Array, Array: elems}
}

func zrem(db *store.DB, args [][]byte) protocol.Value {
	key := string(args[1])
	obj, errv := getZSet(db, key)
	if errv != nil {
		return *errv
	}
	if obj == nil {
		return integer(0)
	}
	var removed int64
	for _, member := range args[2:] {
		if obj.ZSet.Remove(string(member)) {
			removed++
		}
	}
	if obj.ZSet.Len() == 0 {
		db.Delete(key)
	}
	return integer(removed)
}

func errNotFloat() protocol.Value {
	return errReply("value is not a valid float")
}
