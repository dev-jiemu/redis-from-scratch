package command

import (
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	aofstore "redis-from-scratch/internal/persist"
	"redis-from-scratch/internal/store"
)

type recordLogger struct {
	cmds [][]string
	err  error
}

func (l *recordLogger) Append(args [][]byte) error {
	if l.err != nil {
		return l.err
	}
	c := make([]string, len(args))
	for i, a := range args {
		c[i] = string(a)
	}
	l.cmds = append(l.cmds, c)
	return nil
}

// 마지막 명령이 AOF에 기록되는지(데이터가 실제로 바뀌었을 때만) 확인한다.
func TestAOF_LogsOnlyRealChanges(t *testing.T) {
	tests := []struct {
		name  string
		setup [][]string
		cmd   []string
		log   bool
	}{
		{"SET", nil, []string{"SET", "k", "v"}, true},
		{"SET NX hit", nil, []string{"SET", "k", "v", "NX"}, true},
		{"SET NX miss", [][]string{{"SET", "k", "a"}}, []string{"SET", "k", "v", "NX"}, false},
		{"SET XX miss", nil, []string{"SET", "k", "v", "XX"}, false},
		{"SET syntax error", nil, []string{"SET", "k", "v", "FOO"}, false},
		{"SET bad EX", nil, []string{"SET", "k", "v", "EX", "0"}, false},
		{"SETNX hit", nil, []string{"SETNX", "k", "v"}, true},
		{"SETNX miss", [][]string{{"SET", "k", "a"}}, []string{"SETNX", "k", "v"}, false},
		{"MSET", nil, []string{"MSET", "a", "1", "b", "2"}, true},
		{"MSET odd args", nil, []string{"MSET", "a", "1", "b"}, false},
		{"GET", [][]string{{"SET", "k", "v"}}, []string{"GET", "k"}, false},
		{"DEL existing", [][]string{{"SET", "k", "v"}}, []string{"DEL", "k"}, true},
		{"DEL missing", nil, []string{"DEL", "k"}, false},
		{"INCR", nil, []string{"INCR", "k"}, true},
		{"INCR not integer", [][]string{{"SET", "k", "abc"}}, []string{"INCR", "k"}, false},
		{"INCR wrong type", [][]string{{"RPUSH", "k", "a"}}, []string{"INCR", "k"}, false},
		{"APPEND", nil, []string{"APPEND", "k", "x"}, true},
		{"LPUSH", nil, []string{"LPUSH", "k", "a"}, true},
		{"RPUSH", nil, []string{"RPUSH", "k", "a"}, true},
		{"LPOP", [][]string{{"RPUSH", "k", "a"}}, []string{"LPOP", "k"}, true},
		{"LPOP missing", nil, []string{"LPOP", "k"}, false},
		{"LPOP count 0", [][]string{{"RPUSH", "k", "a"}}, []string{"LPOP", "k", "0"}, false},
		{"RPOP", [][]string{{"RPUSH", "k", "a", "b"}}, []string{"RPOP", "k"}, true},
		{"LRANGE", [][]string{{"RPUSH", "k", "a"}}, []string{"LRANGE", "k", "0", "-1"}, false},
		{"HSET new", nil, []string{"HSET", "k", "f", "v"}, true},
		{"HSET existing field", [][]string{{"HSET", "k", "f", "v"}}, []string{"HSET", "k", "f", "w"}, true},
		{"HSET wrong type", [][]string{{"SET", "k", "v"}}, []string{"HSET", "k", "f", "v"}, false},
		{"HDEL existing", [][]string{{"HSET", "k", "f", "v", "g", "w"}}, []string{"HDEL", "k", "f"}, true},
		{"HDEL last field", [][]string{{"HSET", "k", "f", "v"}}, []string{"HDEL", "k", "f"}, true},
		{"HDEL missing field", [][]string{{"HSET", "k", "f", "v"}}, []string{"HDEL", "k", "x"}, false},
		{"HDEL missing key", nil, []string{"HDEL", "k", "f"}, false},
		{"SADD new", nil, []string{"SADD", "k", "a"}, true},
		{"SADD new member", [][]string{{"SADD", "k", "a"}}, []string{"SADD", "k", "b"}, true},
		{"SADD duplicate", [][]string{{"SADD", "k", "a"}}, []string{"SADD", "k", "a"}, false},
		{"SREM existing", [][]string{{"SADD", "k", "a", "b"}}, []string{"SREM", "k", "a"}, true},
		{"SREM missing", [][]string{{"SADD", "k", "a"}}, []string{"SREM", "k", "x"}, false},
		{"ZADD new", nil, []string{"ZADD", "k", "1", "a"}, true},
		{"ZADD new member", [][]string{{"ZADD", "k", "1", "a"}}, []string{"ZADD", "k", "2", "b"}, true},
		{"ZADD score changed", [][]string{{"ZADD", "k", "1", "a"}}, []string{"ZADD", "k", "2", "a"}, true},
		{"ZADD same score", [][]string{{"ZADD", "k", "1", "a"}}, []string{"ZADD", "k", "1", "a"}, false},
		{"ZADD bad score", nil, []string{"ZADD", "k", "x", "a"}, false},
		{"ZREM existing", [][]string{{"ZADD", "k", "1", "a", "2", "b"}}, []string{"ZREM", "k", "a"}, true},
		{"ZREM missing", [][]string{{"ZADD", "k", "1", "a"}}, []string{"ZREM", "k", "x"}, false},
		{"ZRANGE", [][]string{{"ZADD", "k", "1", "a"}}, []string{"ZRANGE", "k", "0", "-1"}, false},
		{"PEXPIREAT existing", [][]string{{"SET", "k", "v"}}, []string{"PEXPIREAT", "k", "1100000"}, true},
		{"EXPIRE missing", nil, []string{"EXPIRE", "k", "100"}, false},
		{"PEXPIREAT in the past deletes", [][]string{{"SET", "k", "v"}}, []string{"PEXPIREAT", "k", "1"}, true},
		{"PERSIST with TTL", [][]string{{"SET", "k", "v"}, {"EXPIRE", "k", "100"}}, []string{"PERSIST", "k"}, true},
		{"PERSIST without TTL", [][]string{{"SET", "k", "v"}}, []string{"PERSIST", "k"}, false},
		{"TTL", [][]string{{"SET", "k", "v"}, {"EXPIRE", "k", "100"}}, []string{"TTL", "k"}, false},
		{"unknown command", nil, []string{"FOO", "k"}, false},
		{"wrong arity", nil, []string{"SET", "k"}, false},
		{"PING", nil, []string{"PING"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := New(store.NewWithClock(&fakeClock{now: 1_000_000}))
			for _, c := range tt.setup {
				run(d, c...)
			}
			rec := &recordLogger{}
			d.SetLogger(rec)
			run(d, tt.cmd...)

			if !tt.log {
				if len(rec.cmds) != 0 {
					t.Errorf("logged %v, want nothing", rec.cmds)
				}
				return
			}
			if len(rec.cmds) != 1 || !reflect.DeepEqual(rec.cmds[0], tt.cmd) {
				t.Errorf("logged %v, want exactly %v", rec.cmds, tt.cmd)
			}
		})
	}
}

// 접근 없이 만료된 키를 읽거나 지워도(lazy expiry) 읽기 명령은 기록되지 않는다.
func TestAOF_ExpiryAloneIsNotLogged(t *testing.T) {
	clock := &fakeClock{now: 1_000_000}
	d := New(store.NewWithClock(clock))
	run(d, "SET", "k", "v", "PX", "100")
	rec := &recordLogger{}
	d.SetLogger(rec)
	clock.now += 1000
	run(d, "GET", "k")
	run(d, "EXISTS", "k")
	d.Cron()
	if len(rec.cmds) != 0 {
		t.Errorf("logged %v, want nothing", rec.cmds)
	}
}

func TestAOF_AppendFailureReturnsError(t *testing.T) {
	d := New(store.New())
	d.SetLogger(&recordLogger{err: fmt.Errorf("disk full")})
	got := run(d, "SET", "k", "v")
	if got != "-ERR failed to write the append only file\r\n" {
		t.Errorf("reply = %q", got)
	}
	// 읽기 명령은 로그를 쓰지 않으므로 영향이 없다.
	if got := run(d, "PING"); got != "+PONG\r\n" {
		t.Errorf("PING = %q", got)
	}
}

// 4-1 검증: 서버를 껐다 켜도 데이터가 복원된다.
func TestAOF_RestartRestoresData(t *testing.T) {
	path := filepath.Join(t.TempDir(), "appendonly.aof")

	// 첫 번째 서버: 모든 타입에 쓰기 명령을 실행한다.
	d1 := New(store.New())
	aof, err := aofstore.OpenAOF(path, aofstore.SyncNo)
	if err != nil {
		t.Fatal(err)
	}
	d1.SetLogger(aof)
	writes := [][]string{
		{"SET", "s", "hello"},
		{"SET", "binary", "a\r\nb\x00c"},
		{"MSET", "m1", "1", "m2", "2"},
		{"INCR", "counter"}, {"INCR", "counter"}, {"DECR", "counter"},
		{"APPEND", "s", " world"},
		{"RPUSH", "list", "a", "b", "c"}, {"LPUSH", "list", "z"}, {"LPOP", "list"}, {"RPOP", "list"},
		{"HSET", "hash", "f1", "v1", "f2", "v2"}, {"HDEL", "hash", "f1"},
		{"SADD", "set", "a", "b", "c"}, {"SREM", "set", "b"},
		{"ZADD", "zset", "1", "a", "2.5", "b", "-3", "c"}, {"ZADD", "zset", "10", "a"}, {"ZREM", "zset", "c"},
		{"SET", "gone", "x"}, {"DEL", "gone"},
		{"RPUSH", "emptied", "a"}, {"LPOP", "emptied"},
	}
	for _, c := range writes {
		run(d1, c...)
	}
	// 실패하거나 안 바뀐 명령은 파일에 없어야 한다.
	run(d1, "INCR", "s")
	run(d1, "SADD", "set", "a")
	run(d1, "GET", "s")
	aof.Close()

	// 두 번째 서버: 파일을 재생해 복원한다. 재생 중에는 로그를 붙이지 않는다.
	d2 := New(store.New())
	n, _, err := aofstore.Load(path, func(args [][]byte) { d2.Handle(args) })
	if err != nil {
		t.Fatal(err)
	}
	if n != len(writes) {
		t.Errorf("replayed %d commands, want %d (only the changing ones)", n, len(writes))
	}

	reads := [][]string{
		{"GET", "s"}, {"GET", "binary"}, {"MGET", "m1", "m2"}, {"GET", "counter"},
		{"LRANGE", "list", "0", "-1"}, {"LLEN", "list"},
		{"HGETALL", "hash"}, {"HLEN", "hash"},
		{"SMEMBERS", "set"}, {"SISMEMBER", "set", "b"},
		{"ZRANGE", "zset", "0", "-1", "WITHSCORES"}, {"ZSCORE", "zset", "c"},
		{"EXISTS", "gone"}, {"EXISTS", "emptied"},
	}
	for _, r := range reads {
		a, b := run(d1, r...), run(d2, r...)
		// Set와 Hash는 map이라 응답 원소 순서가 실행마다 다르다. 원소 구성만 비교한다.
		if name := strings.ToUpper(r[0]); name == "SMEMBERS" || name == "HGETALL" {
			if !reflect.DeepEqual(sortedArray(a), sortedArray(b)) {
				t.Errorf("%s differs after restart:\n before %q\n after  %q", strings.Join(r, " "), a, b)
			}
		} else if a != b {
			t.Errorf("%s differs after restart:\n before %q\n after  %q", strings.Join(r, " "), a, b)
		}
	}
	// 값 자체도 직접 확인한다(두 서버가 같이 틀리는 경우를 막는다).
	if got := run(d2, "GET", "s"); got != "$11\r\nhello world\r\n" {
		t.Errorf("GET s = %q", got)
	}
	if got := run(d2, "GET", "counter"); got != "$1\r\n1\r\n" {
		t.Errorf("GET counter = %q", got)
	}
	if got := run(d2, "ZRANGE", "zset", "0", "-1", "WITHSCORES"); got != "*4\r\n$1\r\nb\r\n$3\r\n2.5\r\n$1\r\na\r\n$2\r\n10\r\n" {
		t.Errorf("ZRANGE = %q", got)
	}
}

// 재생 중에는 로그에 다시 쓰지 않는다: 같은 파일을 두 번 로드해도 길이가 늘지 않는다.
func TestAOF_ReplayDoesNotGrowFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "appendonly.aof")
	d1 := New(store.New())
	aof, _ := aofstore.OpenAOF(path, aofstore.SyncNo)
	d1.SetLogger(aof)
	run(d1, "SET", "k", "v")
	run(d1, "RPUSH", "l", "a")
	aof.Close()

	var counts []int
	for i := 0; i < 2; i++ {
		d := New(store.New())
		n, _, err := aofstore.Load(path, func(a [][]byte) { d.Handle(a) })
		if err != nil {
			t.Fatal(err)
		}
		counts = append(counts, n)
	}
	if !reflect.DeepEqual(counts, []int{2, 2}) {
		t.Errorf("replay counts = %v, want [2 2]", counts)
	}
}
