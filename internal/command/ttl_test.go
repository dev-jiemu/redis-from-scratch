package command

import (
	"testing"

	"redis-from-scratch/internal/store"
)

type fakeClock struct{ now int64 }

func (c *fakeClock) Now() int64 { return c.now }

func TestExpire_Table(t *testing.T) {
	const (
		notInt  = "-ERR value is not an integer or out of range\r\n"
		syntax  = "-ERR syntax error\r\n"
		missing = ":0\r\n"
		ok      = ":1\r\n"
	)
	tests := []struct {
		name    string
		cmds    [][]string // 마지막 명령의 응답만 검증한다
		want    string
		wantTTL int64 // 0이면 TTL이 없어야 한다 (fake clock = 1_000_000)
	}{
		{"EXPIRE sets TTL", [][]string{{"SET", "k", "v"}, {"EXPIRE", "k", "10"}}, ok, 1_010_000},
		{"PEXPIRE sets TTL", [][]string{{"SET", "k", "v"}, {"PEXPIRE", "k", "1500"}}, ok, 1_001_500},
		{"EXPIREAT sets absolute TTL", [][]string{{"SET", "k", "v"}, {"EXPIREAT", "k", "2000"}}, ok, 2_000_000},
		{"PEXPIREAT sets absolute TTL", [][]string{{"SET", "k", "v"}, {"PEXPIREAT", "k", "1234567"}}, ok, 1_234_567},
		{"EXPIRE overwrites previous TTL", [][]string{{"SET", "k", "v"}, {"EXPIRE", "k", "10"}, {"EXPIRE", "k", "20"}}, ok, 1_020_000},
		{"EXPIRE on missing key", [][]string{{"EXPIRE", "k", "10"}}, missing, 0},
		{"EXPIRE works on any type", [][]string{{"RPUSH", "k", "a"}, {"EXPIRE", "k", "10"}}, ok, 1_010_000},
		{"EXPIRE 0 deletes key", [][]string{{"SET", "k", "v"}, {"EXPIRE", "k", "0"}, {"EXISTS", "k"}}, missing, 0},
		{"EXPIRE 0 returns 1", [][]string{{"SET", "k", "v"}, {"EXPIRE", "k", "0"}}, ok, 0},
		{"EXPIRE negative deletes key", [][]string{{"SET", "k", "v"}, {"EXPIRE", "k", "-5"}, {"EXISTS", "k"}}, missing, 0},
		{"EXPIREAT in the past deletes key", [][]string{{"SET", "k", "v"}, {"EXPIREAT", "k", "10"}, {"EXISTS", "k"}}, missing, 0},
		{"EXPIRE on missing key with past time", [][]string{{"EXPIRE", "k", "-5"}}, missing, 0},
		{"EXPIRE non-integer", [][]string{{"SET", "k", "v"}, {"EXPIRE", "k", "abc"}}, notInt, 0},
		{"EXPIRE float", [][]string{{"SET", "k", "v"}, {"EXPIRE", "k", "1.5"}}, notInt, 0},
		{"EXPIRE non-integer on missing key", [][]string{{"EXPIRE", "k", "abc"}}, notInt, 0},
		{"EXPIRE seconds overflow", [][]string{{"SET", "k", "v"}, {"EXPIRE", "k", "9223372036854775807"}}, "-ERR invalid expire time in 'expire' command\r\n", 0},
		{"PEXPIRE now+ms overflow", [][]string{{"SET", "k", "v"}, {"PEXPIRE", "k", "9223372036854775807"}}, "-ERR invalid expire time in 'pexpire' command\r\n", 0},
		{"EXPIREAT seconds overflow", [][]string{{"SET", "k", "v"}, {"EXPIREAT", "k", "9223372036854775807"}}, "-ERR invalid expire time in 'expireat' command\r\n", 0},
		{"PEXPIREAT max is accepted", [][]string{{"SET", "k", "v"}, {"PEXPIREAT", "k", "9223372036854775807"}}, ok, 9223372036854775807},
		{"EXPIRE option is unsupported", [][]string{{"SET", "k", "v"}, {"EXPIRE", "k", "10", "NX"}}, syntax, 0},
		{"EXPIRE arity", [][]string{{"EXPIRE", "k"}}, "-ERR wrong number of arguments for 'expire' command\r\n", 0},
		{"SET discards TTL set by EXPIRE", [][]string{{"SET", "k", "v"}, {"EXPIRE", "k", "10"}, {"SET", "k", "w"}, {"EXISTS", "k"}}, ok, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := store.NewWithClock(&fakeClock{now: 1_000_000})
			d := New(db)
			var got string
			for _, c := range tt.cmds {
				got = run(d, c...)
			}
			if got != tt.want {
				t.Errorf("reply = %q, want %q", got, tt.want)
			}
			at, has := db.ExpireAt("k")
			if tt.wantTTL == 0 && has {
				t.Errorf("unexpected TTL %d", at)
			}
			if tt.wantTTL != 0 && (!has || at != tt.wantTTL) {
				t.Errorf("TTL = %d, %v; want %d", at, has, tt.wantTTL)
			}
		})
	}
}

func TestTTL_Table(t *testing.T) {
	tests := []struct {
		name string
		cmds [][]string // 마지막 명령의 응답만 검증한다 (fake clock = 1_000_000)
		want string
	}{
		{"TTL missing key", [][]string{{"TTL", "k"}}, ":-2\r\n"},
		{"PTTL missing key", [][]string{{"PTTL", "k"}}, ":-2\r\n"},
		{"TTL without expiry", [][]string{{"SET", "k", "v"}, {"TTL", "k"}}, ":-1\r\n"},
		{"PTTL without expiry", [][]string{{"SET", "k", "v"}, {"PTTL", "k"}}, ":-1\r\n"},
		{"TTL after EXPIRE", [][]string{{"SET", "k", "v"}, {"EXPIRE", "k", "10"}, {"TTL", "k"}}, ":10\r\n"},
		{"PTTL after EXPIRE", [][]string{{"SET", "k", "v"}, {"EXPIRE", "k", "10"}, {"PTTL", "k"}}, ":10000\r\n"},
		{"PTTL after PEXPIRE", [][]string{{"SET", "k", "v"}, {"PEXPIRE", "k", "1234"}, {"PTTL", "k"}}, ":1234\r\n"},
		{"TTL rounds down below .5s", [][]string{{"SET", "k", "v"}, {"PEXPIRE", "k", "1499"}, {"TTL", "k"}}, ":1\r\n"},
		{"TTL rounds up from .5s", [][]string{{"SET", "k", "v"}, {"PEXPIRE", "k", "1500"}, {"TTL", "k"}}, ":2\r\n"},
		{"TTL of sub-500ms is 0", [][]string{{"SET", "k", "v"}, {"PEXPIRE", "k", "499"}, {"TTL", "k"}}, ":0\r\n"},
		{"TTL after EXPIREAT", [][]string{{"SET", "k", "v"}, {"EXPIREAT", "k", "1060"}, {"TTL", "k"}}, ":60\r\n"},
		{"TTL on a list", [][]string{{"RPUSH", "k", "a"}, {"EXPIRE", "k", "5"}, {"TTL", "k"}}, ":5\r\n"},
		{"TTL kept by INCR", [][]string{{"SET", "k", "1"}, {"EXPIRE", "k", "10"}, {"INCR", "k"}, {"TTL", "k"}}, ":10\r\n"},
		{"TTL discarded by SET", [][]string{{"SET", "k", "1"}, {"EXPIRE", "k", "10"}, {"SET", "k", "2"}, {"TTL", "k"}}, ":-1\r\n"},
		{"TTL after key deleted by EXPIRE 0", [][]string{{"SET", "k", "v"}, {"EXPIRE", "k", "0"}, {"TTL", "k"}}, ":-2\r\n"},
		{"TTL arity", [][]string{{"TTL"}}, "-ERR wrong number of arguments for 'ttl' command\r\n"},
		{"PTTL arity", [][]string{{"PTTL", "a", "b"}}, "-ERR wrong number of arguments for 'pttl' command\r\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := New(store.NewWithClock(&fakeClock{now: 1_000_000}))
			var got string
			for _, c := range tt.cmds {
				got = run(d, c...)
			}
			if got != tt.want {
				t.Errorf("reply = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestExpiry_LazyThroughCommands(t *testing.T) {
	// PEXPIRE로 1000ms 뒤 만료. 시계를 1000ms까지 옮기면 아직 살아 있고, 1001ms부터 사라진다.
	const start = 1_000_000
	setup := func() (*Dispatcher, *fakeClock) {
		clock := &fakeClock{now: start}
		d := New(store.NewWithClock(clock))
		run(d, "SET", "k", "v")
		run(d, "PEXPIRE", "k", "1000")
		return d, clock
	}
	t.Run("alive during the expiry millisecond", func(t *testing.T) {
		d, clock := setup()
		clock.now = start + 1000
		if got := run(d, "GET", "k"); got != "$1\r\nv\r\n" {
			t.Errorf("GET = %q, want v", got)
		}
		if got := run(d, "PTTL", "k"); got != ":0\r\n" {
			t.Errorf("PTTL = %q, want :0", got)
		}
	})
	tests := []struct {
		name string
		cmd  []string
		want string
	}{
		{"GET", []string{"GET", "k"}, "$-1\r\n"},
		{"EXISTS", []string{"EXISTS", "k"}, ":0\r\n"},
		{"TTL", []string{"TTL", "k"}, ":-2\r\n"},
		{"PTTL", []string{"PTTL", "k"}, ":-2\r\n"},
		{"EXPIRE", []string{"EXPIRE", "k", "10"}, ":0\r\n"},
		{"PERSIST", []string{"PERSIST", "k"}, ":0\r\n"},
		{"DEL", []string{"DEL", "k"}, ":0\r\n"},
		{"MGET", []string{"MGET", "k"}, "*1\r\n$-1\r\n"},
		{"SETNX succeeds", []string{"SETNX", "k", "w"}, ":1\r\n"},
		{"SET NX succeeds", []string{"SET", "k", "w", "NX"}, "+OK\r\n"},
		{"SET XX fails", []string{"SET", "k", "w", "XX"}, "$-1\r\n"},
		{"LLEN", []string{"LLEN", "k"}, ":0\r\n"},
		{"INCR starts from 0", []string{"INCR", "k"}, ":1\r\n"},
		{"APPEND starts empty", []string{"APPEND", "k", "x"}, ":1\r\n"},
		{"LPUSH creates a list", []string{"LPUSH", "k", "a"}, ":1\r\n"},
		{"HSET creates a hash", []string{"HSET", "k", "f", "v"}, ":1\r\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name+" after expiry", func(t *testing.T) {
			d, clock := setup()
			clock.now = start + 1001
			if got := run(d, tt.cmd...); got != tt.want {
				t.Errorf("reply = %q, want %q", got, tt.want)
			}
		})
	}
	t.Run("recreated key has no TTL", func(t *testing.T) {
		d, clock := setup()
		clock.now = start + 1001
		run(d, "INCR", "k")
		if got := run(d, "TTL", "k"); got != ":-1\r\n" {
			t.Errorf("TTL = %q, want :-1", got)
		}
	})
}

func TestPersist_Table(t *testing.T) {
	tests := []struct {
		name string
		cmds [][]string // 마지막 명령의 응답만 검증한다
		want string
	}{
		{"PERSIST removes TTL", [][]string{{"SET", "k", "v"}, {"EXPIRE", "k", "10"}, {"PERSIST", "k"}}, ":1\r\n"},
		{"TTL after PERSIST", [][]string{{"SET", "k", "v"}, {"EXPIRE", "k", "10"}, {"PERSIST", "k"}, {"TTL", "k"}}, ":-1\r\n"},
		{"key and value survive PERSIST", [][]string{{"SET", "k", "v"}, {"EXPIRE", "k", "10"}, {"PERSIST", "k"}, {"GET", "k"}}, "$1\r\nv\r\n"},
		{"PERSIST without TTL", [][]string{{"SET", "k", "v"}, {"PERSIST", "k"}}, ":0\r\n"},
		{"PERSIST twice", [][]string{{"SET", "k", "v"}, {"EXPIRE", "k", "10"}, {"PERSIST", "k"}, {"PERSIST", "k"}}, ":0\r\n"},
		{"PERSIST missing key", [][]string{{"PERSIST", "k"}}, ":0\r\n"},
		{"PERSIST on a list", [][]string{{"RPUSH", "k", "a"}, {"EXPIRE", "k", "10"}, {"PERSIST", "k"}}, ":1\r\n"},
		{"PERSIST after key deleted by EXPIRE 0", [][]string{{"SET", "k", "v"}, {"EXPIRE", "k", "0"}, {"PERSIST", "k"}}, ":0\r\n"},
		{"EXPIRE again after PERSIST", [][]string{{"SET", "k", "v"}, {"EXPIRE", "k", "10"}, {"PERSIST", "k"}, {"EXPIRE", "k", "20"}, {"TTL", "k"}}, ":20\r\n"},
		{"PERSIST arity", [][]string{{"PERSIST"}}, "-ERR wrong number of arguments for 'persist' command\r\n"},
		{"PERSIST arity extra", [][]string{{"PERSIST", "a", "b"}}, "-ERR wrong number of arguments for 'persist' command\r\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := New(store.NewWithClock(&fakeClock{now: 1_000_000}))
			var got string
			for _, c := range tt.cmds {
				got = run(d, c...)
			}
			if got != tt.want {
				t.Errorf("reply = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestDispatcher_CronRemovesUnaccessedExpiredKeys(t *testing.T) {
	clock := &fakeClock{now: 1_000_000}
	db := store.NewWithClock(clock)
	d := New(db)
	for _, k := range []string{"a", "b", "c"} {
		run(d, "SET", k, "v", "PX", "100")
	}
	run(d, "SET", "keep", "v")

	d.Cron()
	if db.Len() != 4 {
		t.Errorf("Len = %d before expiry, want 4", db.Len())
	}
	clock.now += 101
	d.Cron()
	if db.Len() != 1 {
		t.Errorf("Len = %d after Cron, want only the key without TTL", db.Len())
	}
	if got := run(d, "GET", "keep"); got != "$1\r\nv\r\n" {
		t.Errorf("GET keep = %q", got)
	}
}

// Redis(string2ll)는 "+10", "010", "-0", " 10" 같은 표기를 정수로 보지 않는다.
func TestParseStrictInt(t *testing.T) {
	valid := map[string]int64{
		"0": 0, "5": 5, "10": 10, "-1": -1, "-10": -10,
		"9223372036854775807": 9223372036854775807, "-9223372036854775808": -9223372036854775808,
	}
	for in, want := range valid {
		if got, ok := parseStrictInt([]byte(in)); !ok || got != want {
			t.Errorf("parseStrictInt(%q) = %d, %v; want %d, true", in, got, ok, want)
		}
	}
	for _, in := range []string{"", "+", "-", "+10", "+0", "-0", "00", "010", "-010", " 10", "10 ", "1.5", "abc", "1e3", "0x10", "1_000", "9223372036854775808", "-9223372036854775809"} {
		if got, ok := parseStrictInt([]byte(in)); ok {
			t.Errorf("parseStrictInt(%q) = %d, true; want not an integer", in, got)
		}
	}
}

func TestExpireAndSet_RejectNonCanonicalIntegers(t *testing.T) {
	const notInt = "-ERR value is not an integer or out of range\r\n"
	for _, in := range []string{"+10", "010", "-0", "00", " 10"} {
		for _, cmd := range [][]string{{"EXPIRE", "k", in}, {"PEXPIRE", "k", in}, {"EXPIREAT", "k", in}, {"PEXPIREAT", "k", in}, {"SET", "k", "v", "EX", in}, {"SET", "k", "v", "PX", in}} {
			d := New(store.NewWithClock(&fakeClock{now: 1_000_000}))
			run(d, "SET", "k", "v")
			if got := run(d, cmd...); got != notInt {
				t.Errorf("%v = %q, want %q", cmd, got, notInt)
			}
		}
	}
}
