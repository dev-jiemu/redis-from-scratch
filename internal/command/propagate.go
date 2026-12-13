package command

import (
	"strconv"
	"strings"

	"redis-from-scratch/internal/store"
)

// logArgs returns the command to write to the AOF for a write command that
// just ran and changed the keyspace. Most commands are logged as received, but
// a relative TTL would restart from the replay time, so it is rewritten to the
// absolute time the command stored (Redis does the same):
//
//	EXPIRE/PEXPIRE k n        -> PEXPIREAT k at   (DEL k if the time was already past)
//	SET k v EX|PX n [NX|XX]   -> SET k v PXAT at  (DEL k if the key is already gone)
//
// Keeping SET as one command means a crash can never leave the value logged
// without its TTL. NX/XX are dropped: the command already succeeded, and
// replaying the log in order reaches the same decision.
func logArgs(db *store.DB, name string, args [][]byte) [][]byte {
	switch name {
	case "expire", "pexpire":
		return absoluteExpire(db, args[1], func(at []byte) [][]byte {
			return [][]byte{[]byte("PEXPIREAT"), args[1], at}
		})
	case "set":
		if !hasRelativeTTL(args[3:]) {
			return args
		}
		return absoluteExpire(db, args[1], func(at []byte) [][]byte {
			return [][]byte{[]byte("SET"), args[1], args[2], []byte("PXAT"), at}
		})
	}
	return args
}

// absoluteExpire builds the logged command from the key's expire time, or a DEL
// when the key no longer exists (its time was already past).
func absoluteExpire(db *store.DB, key []byte, build func(at []byte) [][]byte) [][]byte {
	at, ok := db.ExpireAt(string(key))
	if !ok {
		return [][]byte{[]byte("DEL"), key}
	}
	return build(strconv.AppendInt(nil, at, 10))
}

// hasRelativeTTL reports whether SET options include EX or PX. The options were
// already validated by set.
func hasRelativeTTL(opts [][]byte) bool {
	for _, o := range opts {
		if s := strings.ToLower(string(o)); s == "ex" || s == "px" {
			return true
		}
	}
	return false
}
