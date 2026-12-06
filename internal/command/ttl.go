package command

import (
	"math"
	"strconv"

	"redis-from-scratch/internal/protocol"
	"redis-from-scratch/internal/store"
)

func expire(db *store.DB, args [][]byte) protocol.Value {
	return setExpire(db, args, "expire", 1000, false)
}

func pexpire(db *store.DB, args [][]byte) protocol.Value {
	return setExpire(db, args, "pexpire", 1, false)
}

func expireat(db *store.DB, args [][]byte) protocol.Value {
	return setExpire(db, args, "expireat", 1000, true)
}

func pexpireat(db *store.DB, args [][]byte) protocol.Value {
	return setExpire(db, args, "pexpireat", 1, true)
}

// setExpire implements the four EXPIRE variants. unitMs is the size of the
// argument's unit in milliseconds; absolute means the argument is a Unix time
// rather than an offset from now. The NX/XX/GT/LT options are not supported.
func setExpire(db *store.DB, args [][]byte, name string, unitMs int64, absolute bool) protocol.Value {
	if len(args) > 3 {
		return errReply("syntax error")
	}
	n, ok := parseStrictInt(args[2])
	if !ok {
		return errNotInteger()
	}
	errInvalid := errReply("invalid expire time in '" + name + "' command")
	if n > math.MaxInt64/unitMs || n < math.MinInt64/unitMs {
		return errInvalid
	}
	at := n * unitMs
	now := db.Now()
	if !absolute {
		if at > math.MaxInt64-now {
			return errInvalid
		}
		at += now
	}

	key := string(args[1])
	if !db.Exists(key) {
		return integer(0)
	}
	// Like Redis, a time that is already past deletes the key instead of
	// storing a TTL that is dead on arrival.
	if at <= now {
		db.Delete(key)
		return integer(1)
	}
	db.SetExpire(key, at)
	return integer(1)
}

func ttl(db *store.DB, args [][]byte) protocol.Value {
	return remainingTTL(db, args, true)
}

func pttl(db *store.DB, args [][]byte) protocol.Value {
	return remainingTTL(db, args, false)
}

// remainingTTL implements TTL and PTTL: -2 for a missing key, -1 for a key
// without TTL, otherwise the time left. TTL rounds to the nearest second like
// Redis, so 1499ms reports 1 and 1500ms reports 2.
func remainingTTL(db *store.DB, args [][]byte, seconds bool) protocol.Value {
	key := string(args[1])
	if !db.Exists(key) {
		return integer(-2)
	}
	at, ok := db.ExpireAt(key)
	if !ok {
		return integer(-1)
	}
	// ExpireAt dropped the key if it had expired, so left is never negative.
	left := at - db.Now()
	if seconds {
		left = (left + 500) / 1000
	}
	return integer(left)
}

// persist removes the TTL of a key: 1 if it had one, 0 if the key is missing
// or already persistent.
func persist(db *store.DB, args [][]byte) protocol.Value {
	key := string(args[1])
	if !db.Exists(key) || !db.Persist(key) {
		return integer(0)
	}
	return integer(1)
}

// parseStrictInt parses a decimal int64 the way Redis does (string2ll):
// no "+" sign, no leading zeros, no "-0", no surrounding spaces. Go's
// strconv.ParseInt accepts all of those, so it cannot be used on its own.
func parseStrictInt(b []byte) (int64, bool) {
	if string(b) == "0" {
		return 0, true
	}
	digits := b
	if len(digits) > 0 && digits[0] == '-' {
		digits = digits[1:]
	}
	if len(digits) == 0 || digits[0] < '1' || digits[0] > '9' {
		return 0, false
	}
	n, err := strconv.ParseInt(string(b), 10, 64)
	return n, err == nil
}
