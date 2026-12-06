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

// formatScore renders a score the way Redis does: integer-valued scores that
// fit in an int64 print as integers; others use the shortest round-trip
// digits, plain unless the exponent is far from zero (Redis's fpconv rules).
func formatScore(f float64) []byte {
	switch {
	case math.IsInf(f, 1):
		return []byte("inf")
	case math.IsInf(f, -1):
		return []byte("-inf")
	case f == math.Trunc(f) && f >= -(1<<63) && f < 1<<63:
		return strconv.AppendInt(nil, int64(f), 10)
	}
	// 'e' with precision -1 gives the shortest digits as "d.ddde±XX".
	e := strconv.FormatFloat(math.Abs(f), 'e', -1, 64)
	mant, expStr, _ := strings.Cut(e, "e")
	digits := strings.Replace(mant, ".", "", 1)
	exp, _ := strconv.Atoi(expStr)
	k := exp - (len(digits) - 1) // value = digits * 10^k
	var out string
	switch {
	case k >= 0 && exp < len(digits)+7:
		out = digits + strings.Repeat("0", k)
	case k < 0 && (k > -7 || exp > -4 && exp < 4):
		if exp < 0 {
			out = "0." + strings.Repeat("0", -exp-1) + digits
		} else {
			out = digits[:exp+1] + "." + digits[exp+1:]
		}
	default:
		out = digits[:1]
		if len(digits) > 1 {
			out += "." + digits[1:]
		}
		sign := "+"
		if exp < 0 {
			sign = "-"
		}
		out += "e" + sign + strconv.Itoa(int(math.Abs(float64(exp))))
	}
	if f < 0 {
		out = "-" + out
	}
	return []byte(out)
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
	if err == nil && math.IsNaN(score) {
		err = strconv.ErrSyntax
	}
	return
}

// zadd validates every score before changing anything, so a bad argument
// never leaves a partially applied command behind.
func zadd(db *store.DB, args [][]byte) protocol.Value {
	pairs := args[2:]
	if len(pairs)%2 != 0 {
		return errSyntax()
	}
	scores := make([]float64, 0, len(pairs)/2)
	for i := 0; i < len(pairs); i += 2 {
		score, err := strconv.ParseFloat(string(pairs[i]), 64)
		if err != nil || math.IsNaN(score) {
			return errNotFloat()
		}
		scores = append(scores, score)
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
	var changed bool
	for i, score := range scores {
		member := string(pairs[2*i+1])
		// Add reports only new members, but a new score is a change too.
		if old, exists := z.Score(member); !exists || old != score {
			changed = true
		}
		if z.Add(score, member) {
			added++
		}
	}
	if obj == nil {
		db.Set(key, store.NewZSet(z))
	} else if changed {
		db.MarkDirty()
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

// entriesReply builds the reply for a range query; WITHSCORES interleaves
// each member with its score.
func entriesReply(entries []store.ZEntry, withScores bool) protocol.Value {
	n := len(entries)
	if withScores {
		n *= 2
	}
	elems := make([]protocol.Value, 0, n)
	for _, e := range entries {
		elems = append(elems, bulk([]byte(e.Member)))
		if withScores {
			elems = append(elems, bulk(formatScore(e.Score)))
		}
	}
	return protocol.Value{Kind: protocol.Array, Array: elems}
}

// zrange supports rank ranges and WITHSCORES only (no BYSCORE/REV/LIMIT).
func zrange(db *store.DB, args [][]byte) protocol.Value {
	var withScores bool
	switch {
	case len(args) == 4:
	case len(args) == 5 && strings.EqualFold(string(args[4]), "withscores"):
		withScores = true
	default:
		return errSyntax()
	}
	start, ok := parseStrictInt(args[2])
	if !ok {
		return errNotInteger()
	}
	stop, ok := parseStrictInt(args[3])
	if !ok {
		return errNotInteger()
	}
	obj, errv := getZSet(db, string(args[1]))
	if errv != nil {
		return *errv
	}
	if obj == nil {
		return entriesReply(nil, withScores)
	}
	return entriesReply(obj.ZSet.RangeByRank(start, stop), withScores)
}

// zrangebyscore supports WITHSCORES and LIMIT offset count, in any order.
func zrangebyscore(db *store.DB, args [][]byte) protocol.Value {
	var withScores bool
	offset, count := int64(0), int64(-1)
	for i := 4; i < len(args); i++ {
		switch {
		case strings.EqualFold(string(args[i]), "withscores"):
			withScores = true
		case strings.EqualFold(string(args[i]), "limit") && i+2 < len(args):
			var ok1, ok2 bool
			offset, ok1 = parseStrictInt(args[i+1])
			count, ok2 = parseStrictInt(args[i+2])
			if !ok1 || !ok2 {
				return errNotInteger()
			}
			i += 2
		default:
			return errSyntax()
		}
	}
	minScore, minEx, err := parseScoreBound(args[2])
	if err != nil {
		return errNotFloatRange()
	}
	maxScore, maxEx, err := parseScoreBound(args[3])
	if err != nil {
		return errNotFloatRange()
	}
	obj, errv := getZSet(db, string(args[1]))
	if errv != nil {
		return *errv
	}
	if obj == nil {
		return entriesReply(nil, withScores)
	}
	rs := store.NewRangeSpec(minScore, maxScore, minEx, maxEx)
	entries := obj.ZSet.RangeByScore(rs)
	// A negative offset yields an empty reply; a negative count means "to the end".
	if offset < 0 || offset >= int64(len(entries)) {
		return entriesReply(nil, withScores)
	}
	entries = entries[offset:]
	if count >= 0 && count < int64(len(entries)) {
		entries = entries[:count]
	}
	return entriesReply(entries, withScores)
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
	if removed > 0 {
		db.MarkDirty()
	}
	if obj.ZSet.Len() == 0 {
		db.Delete(key)
	}
	return integer(removed)
}

func errNotFloat() protocol.Value {
	return errReply("value is not a valid float")
}

func errNotFloatRange() protocol.Value {
	return errReply("min or max is not a float")
}

func errSyntax() protocol.Value {
	return errReply("syntax error")
}
