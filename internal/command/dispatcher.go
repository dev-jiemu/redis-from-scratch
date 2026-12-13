package command

import (
	"log"
	"math"
	"strconv"
	"strings"
	"time"

	"redis-from-scratch/internal/protocol"
	"redis-from-scratch/internal/store"
)

// maxEchoedInput bounds how many bytes of client input an error message
// repeats back (Redis uses 128), so one huge argument cannot be amplified.
const maxEchoedInput = 128

// command is one entry of the command table.
type command struct {
	name string
	// arity follows Redis: N > 0 means exactly N arguments including the
	// command name, -N means at least N.
	arity int
	run   func(db *store.DB, args [][]byte) protocol.Value
	// write marks commands that can change the keyspace. Only these are
	// appended to the AOF, and only when they really changed something.
	write bool
}

func (c *command) arityOK(argc int) bool {
	if c.arity >= 0 {
		return argc == c.arity
	}
	return argc >= -c.arity
}

var table = map[string]*command{
	"ping":   {"ping", -1, ping, false},
	"echo":   {"echo", 2, echo, false},
	"get":    {"get", 2, get, false},
	"set":    {"set", -3, set, true},
	"del":    {"del", -2, del, true},
	"exists": {"exists", -2, exists, false},
	"incr":   {"incr", 2, incr, true},
	"decr":   {"decr", 2, decr, true},
	"append": {"append", 3, cmdAppend, true},
	"mget":   {"mget", -2, mget, false},
	"mset":   {"mset", -3, mset, true},
	"setnx":  {"setnx", 3, setnx, true},
	"lpush":  {"lpush", -3, lpush, true},
	"rpush":  {"rpush", -3, rpush, true},
	"lpop":   {"lpop", -2, lpop, true},
	"rpop":   {"rpop", -2, rpop, true},
	"llen":   {"llen", 2, llen, false},
	"lrange": {"lrange", 4, lrange, false},
	// Hash
	"hset":    {"hset", -4, hset, true},
	"hget":    {"hget", 3, hget, false},
	"hdel":    {"hdel", -3, hdel, true},
	"hgetall": {"hgetall", 2, hgetall, false},
	"hlen":    {"hlen", 2, hlen, false},
	// Set
	"sadd":      {"sadd", -3, sadd, true},
	"srem":      {"srem", -3, srem, true},
	"smembers":  {"smembers", 2, smembers, false},
	"sismember": {"sismember", 3, sismember, false},
	"sinter":    {"sinter", -2, sinter, false},
	// TTL
	"expire":    {"expire", -3, expire, true},
	"pexpire":   {"pexpire", -3, pexpire, true},
	"expireat":  {"expireat", -3, expireat, true},
	"pexpireat": {"pexpireat", -3, pexpireat, true},
	"ttl":       {"ttl", 2, ttl, false},
	"pttl":      {"pttl", 2, pttl, false},
	"persist":   {"persist", 2, persist, true},
	// ZSet
	"zadd":          {"zadd", -4, zadd, true},
	"zscore":        {"zscore", 3, zscore, false},
	"zrange":        {"zrange", -4, zrange, false},
	"zrangebyscore": {"zrangebyscore", -4, zrangebyscore, false},
	"zrem":          {"zrem", -3, zrem, true},
}

// Dispatcher looks up a command and runs it against a DB. It implements
// network.Handler and is called from the single executor goroutine only.
type Dispatcher struct {
	db  *store.DB
	log Logger
}

// Logger records write commands for persistence. persist.AOF implements it.
type Logger interface {
	Append(args [][]byte) error
}

// SetLogger makes the dispatcher append every write command that changed the
// keyspace to l. Attach it after replaying an existing log, or the replay would
// be written back into the log.
func (d *Dispatcher) SetLogger(l Logger) {
	d.log = l
}

func New(db *store.DB) *Dispatcher {
	return &Dispatcher{db: db}
}

// activeExpireBudget caps how long one Cron call may hold the executor. The
// server runs Cron every 100ms, so 25ms is 25% of the executor's time, the same
// share Redis gives active expiry.
const activeExpireBudget = 25 * time.Millisecond

// Cron runs the periodic housekeeping: it removes expired keys that were never
// accessed. The server calls it from the executor goroutine between commands.
func (d *Dispatcher) Cron() {
	d.db.ActiveExpireCycle(activeExpireBudget)
}

// Handle runs one command. args is non-empty: args[0] is the command name.
// Arguments are validated before anything is changed, so a rejected command
// never leaves partial state behind.
func (d *Dispatcher) Handle(args [][]byte) protocol.Value {
	cmd, ok := table[strings.ToLower(string(args[0]))]
	if !ok {
		return unknownCommand(args)
	}
	if !cmd.arityOK(len(args)) {
		return wrongArity(cmd.name)
	}
	if d.log == nil || !cmd.write {
		return cmd.run(d.db, args)
	}
	before := d.db.Dirty()
	reply := cmd.run(d.db, args)
	if reply.Kind == protocol.Error || d.db.Dirty() == before {
		return reply
	}
	// Written before the reply goes out, so a client that got its reply can
	// count on the command being in the log.
	if err := d.log.Append(logArgs(d.db, cmd.name, args)); err != nil {
		log.Printf("aof: append %q failed: %v", args[0], err)
		return errReply("failed to write the append only file")
	}
	return reply
}

func ping(_ *store.DB, args [][]byte) protocol.Value {
	switch len(args) {
	case 1:
		return simple("PONG")
	case 2:
		return bulk(args[1])
	default:
		return wrongArity("ping")
	}
}

func echo(_ *store.DB, args [][]byte) protocol.Value {
	return bulk(args[1])
}

func get(db *store.DB, args [][]byte) protocol.Value {
	obj, ok := db.Get(string(args[1]))
	if !ok {
		return protocol.Value{Kind: protocol.BulkString, Null: true}
	}
	if obj.Type != store.TypeString {
		return errWrongType()
	}
	return bulk(obj.Str)
}

// set implements SET key value [NX|XX] [EX seconds|PX milliseconds]. The GET,
// EXAT, PXAT and KEEPTTL options are not supported and reply with a syntax
// error.
func set(db *store.DB, args [][]byte) protocol.Value {
	var nx, xx bool
	var ttlOpt string // "ex", "px" or "pxat"; at most one kind may appear
	var expireArg []byte
	// Every option is checked before anything else, as in Redis, so a syntax
	// error wins over a bad number.
	for i := 3; i < len(args); i++ {
		switch strings.ToLower(string(args[i])) {
		case "nx":
			if xx {
				return errReply("syntax error")
			}
			nx = true
		case "xx":
			if nx {
				return errReply("syntax error")
			}
			xx = true
		case "ex", "px", "pxat":
			opt := strings.ToLower(string(args[i]))
			if (ttlOpt != "" && ttlOpt != opt) || i+1 >= len(args) {
				return errReply("syntax error")
			}
			ttlOpt = opt
			i++
			expireArg = args[i]
		default:
			return errReply("syntax error")
		}
	}

	var atMs int64
	if ttlOpt != "" {
		n, ok := parseStrictInt(expireArg)
		if !ok {
			return errNotInteger()
		}
		unitMs := int64(1)
		if ttlOpt == "ex" {
			unitMs = 1000
		}
		now := db.Now()
		if n <= 0 || n > math.MaxInt64/unitMs || n*unitMs > math.MaxInt64-now {
			return errReply("invalid expire time in 'set' command")
		}
		atMs = n * unitMs
		if ttlOpt != "pxat" {
			atMs += now
		}
	}

	key := string(args[1])
	if exists := db.Exists(key); (nx && exists) || (xx && !exists) {
		return protocol.Value{Kind: protocol.BulkString, Null: true}
	}
	db.Set(key, store.NewString(args[2]))
	if atMs != 0 {
		// Like EXPIRE, a time already past deletes the key (PXAT can be).
		if atMs <= db.Now() {
			db.Delete(key)
		} else {
			db.SetExpire(key, atMs)
		}
	}
	return simple("OK")
}

func del(db *store.DB, args [][]byte) protocol.Value {
	var n int64
	for _, key := range args[1:] {
		if db.Delete(string(key)) {
			n++
		}
	}
	return integer(n)
}

func exists(db *store.DB, args [][]byte) protocol.Value {
	var n int64
	for _, key := range args[1:] {
		if db.Exists(string(key)) {
			n++
		}
	}
	return integer(n)
}

func incr(db *store.DB, args [][]byte) protocol.Value {
	return incrBy(db, string(args[1]), 1)
}

func decr(db *store.DB, args [][]byte) protocol.Value {
	return incrBy(db, string(args[1]), -1)
}

func incrBy(db *store.DB, key string, delta int64) protocol.Value {
	var cur int64
	if obj, ok := db.Get(key); ok {
		if obj.Type != store.TypeString {
			return errWrongType()
		}
		n, ok := parseStrictInt(obj.Str)
		if !ok {
			return errNotInteger()
		}
		cur = n
	}
	if (delta > 0 && cur > math.MaxInt64-delta) || (delta < 0 && cur < math.MinInt64-delta) {
		return errOverflow()
	}
	result := cur + delta
	db.Replace(key, store.NewString(strconv.AppendInt(nil, result, 10)))
	return integer(result)
}

func cmdAppend(db *store.DB, args [][]byte) protocol.Value {
	key := string(args[1])
	var base []byte
	if obj, ok := db.Get(key); ok {
		if obj.Type != store.TypeString {
			return errWrongType()
		}
		base = obj.Str
	}
	newVal := make([]byte, len(base)+len(args[2]))
	copy(newVal, base)
	copy(newVal[len(base):], args[2])
	db.Replace(key, store.NewString(newVal))
	return integer(int64(len(newVal)))
}

func mget(db *store.DB, args [][]byte) protocol.Value {
	elems := make([]protocol.Value, len(args)-1)
	for i, key := range args[1:] {
		// Like Redis, MGET replies null for a key that is not a string.
		if obj, ok := db.Get(string(key)); ok && obj.Type == store.TypeString {
			elems[i] = bulk(obj.Str)
		} else {
			elems[i] = protocol.Value{Kind: protocol.BulkString, Null: true}
		}
	}
	return protocol.Value{Kind: protocol.Array, Array: elems}
}

func mset(db *store.DB, args [][]byte) protocol.Value {
	if len(args[1:])%2 != 0 {
		return wrongArity("mset")
	}
	for i := 1; i < len(args); i += 2 {
		db.Set(string(args[i]), store.NewString(args[i+1]))
	}
	return simple("OK")
}

func setnx(db *store.DB, args [][]byte) protocol.Value {
	key := string(args[1])
	if db.Exists(key) {
		return integer(0)
	}
	db.Set(key, store.NewString(args[2]))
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

func errNotInteger() protocol.Value {
	return errReply("value is not an integer or out of range")
}

func errOverflow() protocol.Value {
	return errReply("increment or decrement would overflow")
}

func unknownCommand(args [][]byte) protocol.Value {
	msg := make([]byte, 0, 2*maxEchoedInput)
	msg = append(msg, "unknown command '"...)
	msg = append(msg, clip(args[0], maxEchoedInput)...)
	msg = append(msg, '\'')
	if len(args) == 1 {
		return errReply(string(msg))
	}
	msg = append(msg, ", with args beginning with: "...)

	var rest []byte
	for i := 1; i < len(args) && len(rest) < maxEchoedInput; i++ {
		rest = append(rest, '\'')
		rest = append(rest, clip(args[i], maxEchoedInput-len(rest))...)
		rest = append(rest, '\'', ' ')
	}
	return errReply(string(append(msg, rest...)))
}

func wrongArity(name string) protocol.Value {
	return errReply("wrong number of arguments for '" + name + "' command")
}

func clip(b []byte, max int) []byte {
	if len(b) > max {
		return b[:max]
	}
	return b
}

// errWrongType is shared by every command that requires a specific type.
func errWrongType() protocol.Value {
	return protocol.Value{Kind: protocol.Error, Str: []byte("WRONGTYPE Operation against a key holding the wrong kind of value")}
}

func errReply(msg string) protocol.Value {
	return protocol.Value{Kind: protocol.Error, Str: []byte("ERR " + msg)}
}

func simple(s string) protocol.Value {
	return protocol.Value{Kind: protocol.SimpleString, Str: []byte(s)}
}

func bulk(b []byte) protocol.Value {
	return protocol.Value{Kind: protocol.BulkString, Str: b}
}

func integer(n int64) protocol.Value {
	return protocol.Value{Kind: protocol.Integer, Int: n}
}
