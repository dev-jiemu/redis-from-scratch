package command

import (
	"fmt"
	"math/rand"
	"sort"
	"strconv"
	"strings"
	"testing"

	"redis-from-scratch/internal/store"
)

func TestZSet_Table(t *testing.T) {
	const (
		nullBulk = "$-1\r\n"
		empty    = "*0\r\n"
	)
	tests := []struct {
		name string
		cmds [][]string
		want string
	}{
		// ZADD
		{"ZADD creates new member returns 1", [][]string{{"ZADD", "z", "1", "a"}}, ":1\r\n"},
		{"ZADD multiple new members", [][]string{{"ZADD", "z", "1", "a", "2", "b"}}, ":2\r\n"},
		{"ZADD update existing score returns 0", [][]string{{"ZADD", "z", "1", "a"}, {"ZADD", "z", "2", "a"}}, ":0\r\n"},
		{"ZADD mix new and update", [][]string{{"ZADD", "z", "1", "a"}, {"ZADD", "z", "2", "a", "3", "b"}}, ":1\r\n"},
		{"ZADD same score same member no-op", [][]string{{"ZADD", "z", "1", "a"}, {"ZADD", "z", "1", "a"}}, ":0\r\n"},

		// ZSCORE
		{"ZSCORE missing key", [][]string{{"ZSCORE", "z", "a"}}, nullBulk},
		{"ZSCORE missing member", [][]string{{"ZADD", "z", "1", "a"}, {"ZSCORE", "z", "nope"}}, nullBulk},
		{"ZSCORE existing", [][]string{{"ZADD", "z", "1", "a"}, {"ZSCORE", "z", "a"}}, "$1\r\n1\r\n"},
		{"ZSCORE float", [][]string{{"ZADD", "z", "1.5", "a"}, {"ZSCORE", "z", "a"}}, "$3\r\n1.5\r\n"},
		{"ZSCORE after update", [][]string{{"ZADD", "z", "1", "a"}, {"ZADD", "z", "99", "a"}, {"ZSCORE", "z", "a"}}, "$2\r\n99\r\n"},
		{"ZSCORE +inf", [][]string{{"ZADD", "z", "+inf", "a"}, {"ZSCORE", "z", "a"}}, "$3\r\ninf\r\n"},
		{"ZSCORE -inf", [][]string{{"ZADD", "z", "-inf", "a"}, {"ZSCORE", "z", "a"}}, "$4\r\n-inf\r\n"},

		// ZRANGE
		{"ZRANGE missing key", [][]string{{"ZRANGE", "z", "0", "-1"}}, empty},
		{"ZRANGE 0 -1 returns all", [][]string{{"ZADD", "z", "1", "a", "2", "b", "3", "c"}, {"ZRANGE", "z", "0", "-1"}}, "*3\r\n$1\r\na\r\n$1\r\nb\r\n$1\r\nc\r\n"},
		{"ZRANGE 0 0 returns first", [][]string{{"ZADD", "z", "1", "a", "2", "b"}, {"ZRANGE", "z", "0", "0"}}, "*1\r\n$1\r\na\r\n"},
		{"ZRANGE -1 -1 returns last", [][]string{{"ZADD", "z", "1", "a", "2", "b"}, {"ZRANGE", "z", "-1", "-1"}}, "*1\r\n$1\r\nb\r\n"},
		{"ZRANGE out of bounds clamped", [][]string{{"ZADD", "z", "1", "a", "2", "b"}, {"ZRANGE", "z", "0", "100"}}, "*2\r\n$1\r\na\r\n$1\r\nb\r\n"},
		{"ZRANGE start > stop returns empty", [][]string{{"ZADD", "z", "1", "a"}, {"ZRANGE", "z", "1", "0"}}, empty},
		{"ZRANGE by score order not insertion order", [][]string{{"ZADD", "z", "3", "c", "1", "a", "2", "b"}, {"ZRANGE", "z", "0", "-1"}}, "*3\r\n$1\r\na\r\n$1\r\nb\r\n$1\r\nc\r\n"},
		{"ZRANGE tie broken by member lex order", [][]string{{"ZADD", "z", "1", "b", "1", "a", "1", "c"}, {"ZRANGE", "z", "0", "-1"}}, "*3\r\n$1\r\na\r\n$1\r\nb\r\n$1\r\nc\r\n"},

		// ZRANGEBYSCORE
		{"ZRANGEBYSCORE missing key", [][]string{{"ZRANGEBYSCORE", "z", "-inf", "+inf"}}, empty},
		{"ZRANGEBYSCORE -inf +inf all", [][]string{{"ZADD", "z", "1", "a", "2", "b", "3", "c"}, {"ZRANGEBYSCORE", "z", "-inf", "+inf"}}, "*3\r\n$1\r\na\r\n$1\r\nb\r\n$1\r\nc\r\n"},
		{"ZRANGEBYSCORE range subset", [][]string{{"ZADD", "z", "1", "a", "2", "b", "3", "c"}, {"ZRANGEBYSCORE", "z", "2", "3"}}, "*2\r\n$1\r\nb\r\n$1\r\nc\r\n"},
		{"ZRANGEBYSCORE exclusive min", [][]string{{"ZADD", "z", "1", "a", "2", "b"}, {"ZRANGEBYSCORE", "z", "(1", "2"}}, "*1\r\n$1\r\nb\r\n"},
		{"ZRANGEBYSCORE exclusive max", [][]string{{"ZADD", "z", "1", "a", "2", "b"}, {"ZRANGEBYSCORE", "z", "1", "(2"}}, "*1\r\n$1\r\na\r\n"},
		{"ZRANGEBYSCORE no match returns empty", [][]string{{"ZADD", "z", "1", "a"}, {"ZRANGEBYSCORE", "z", "5", "10"}}, empty},

		// ZREM
		{"ZREM missing key", [][]string{{"ZREM", "z", "a"}}, ":0\r\n"},
		{"ZREM missing member", [][]string{{"ZADD", "z", "1", "a"}, {"ZREM", "z", "nope"}}, ":0\r\n"},
		{"ZREM existing member", [][]string{{"ZADD", "z", "1", "a"}, {"ZREM", "z", "a"}}, ":1\r\n"},
		{"ZREM multiple members", [][]string{{"ZADD", "z", "1", "a", "2", "b"}, {"ZREM", "z", "a", "b"}}, ":2\r\n"},
		{"ZREM drain deletes key", [][]string{{"ZADD", "z", "1", "a"}, {"ZREM", "z", "a"}, {"EXISTS", "z"}}, ":0\r\n"},
		{"ZREM member gone from ZSCORE", [][]string{{"ZADD", "z", "1", "a"}, {"ZREM", "z", "a"}, {"ZSCORE", "z", "a"}}, nullBulk},
		{"ZREM member gone from ZRANGE", [][]string{{"ZADD", "z", "1", "a", "2", "b"}, {"ZREM", "z", "a"}, {"ZRANGE", "z", "0", "-1"}}, "*1\r\n$1\r\nb\r\n"},
		{"key reusable after ZSet drained", [][]string{{"ZADD", "z", "1", "a"}, {"ZREM", "z", "a"}, {"SET", "z", "v"}, {"GET", "z"}}, "$1\r\nv\r\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := newDispatcher()
			var got string
			for _, c := range tt.cmds {
				got = run(d, c...)
			}
			if got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestZSet_WrongType(t *testing.T) {
	for _, cmd := range [][]string{
		{"ZADD", "s", "1", "x"},
		{"ZSCORE", "s", "x"},
		{"ZRANGE", "s", "0", "-1"},
		{"ZRANGEBYSCORE", "s", "-inf", "+inf"},
		{"ZREM", "s", "x"},
	} {
		t.Run(cmd[0], func(t *testing.T) {
			d := newDispatcher()
			run(d, "SET", "s", "v")
			if got := run(d, cmd...); got != wrongTypeReply {
				t.Errorf("got %q, want WRONGTYPE", got)
			}
			if got := run(d, "GET", "s"); got != "$1\r\nv\r\n" {
				t.Errorf("string was modified: %q", got)
			}
		})
	}
}

func TestZSet_WrongArity(t *testing.T) {
	for _, cmd := range [][]string{
		{"ZADD"},
		{"ZADD", "z"},
		{"ZADD", "z", "1"},
		{"ZSCORE"},
		{"ZSCORE", "z"},
		{"ZSCORE", "z", "a", "b"},
		{"ZRANGE"},
		{"ZRANGE", "z"},
		{"ZRANGE", "z", "0"},
		{"ZRANGEBYSCORE"},
		{"ZRANGEBYSCORE", "z"},
		{"ZRANGEBYSCORE", "z", "0"},
		{"ZREM"},
		{"ZREM", "z"},
	} {
		t.Run(fmt.Sprintf("%v", cmd), func(t *testing.T) {
			got := run(newDispatcher(), cmd...)
			if got[0] != '-' {
				t.Errorf("expected error, got %q", got)
			}
		})
	}
}

func TestZSet_ZAddErrors(t *testing.T) {
	t.Run("ZADD NaN score", func(t *testing.T) {
		got := run(newDispatcher(), "ZADD", "z", "nan", "a")
		if got[0] != '-' {
			t.Errorf("expected error for NaN score, got %q", got)
		}
	})
	t.Run("ZADD non-float score", func(t *testing.T) {
		got := run(newDispatcher(), "ZADD", "z", "notafloat", "a")
		if got[0] != '-' {
			t.Errorf("expected error for non-float score, got %q", got)
		}
	})
}

// Property test: insert N random (score, member) pairs and verify ZRANGE
// returns them in ascending score order, ties broken by member lex order.
func TestZSet_SortedOrderProperty(t *testing.T) {
	const N = 500
	rng := rand.New(rand.NewSource(42))

	type entry struct {
		score  float64
		member string
	}
	entries := make([]entry, N)
	d := newDispatcher()

	for i := 0; i < N; i++ {
		score := rng.Float64()*200 - 100 // [-100, 100)
		member := fmt.Sprintf("m%d", rng.Intn(1000))
		entries[i] = entry{score, member}
		run(d, "ZADD", "z", fmt.Sprintf("%g", score), member)
	}

	// Collect expected state: last score per member (ZADD updates), sorted.
	latest := make(map[string]float64)
	for _, e := range entries {
		latest[e.member] = e.score
	}
	sorted := make([]entry, 0, len(latest))
	for m, s := range latest {
		sorted = append(sorted, entry{s, m})
	}
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].score != sorted[j].score {
			return sorted[i].score < sorted[j].score
		}
		return sorted[i].member < sorted[j].member
	})

	got := parseStringArray(run(d, "ZRANGE", "z", "0", "-1"))
	if len(got) != len(sorted) {
		t.Fatalf("ZRANGE len=%d, want %d", len(got), len(sorted))
	}
	for i, e := range sorted {
		if got[i] != e.member {
			t.Errorf("[%d] got %q, want %q (score %g)", i, got[i], e.member, e.score)
		}
	}
}

// Verify ZREM correctly updates ZRANGE after removing mid-list elements.
func TestZSet_RemoveMidAndReRange(t *testing.T) {
	d := newDispatcher()
	run(d, "ZADD", "z", "1", "a", "2", "b", "3", "c", "4", "d")
	run(d, "ZREM", "z", "b", "d")
	got := run(d, "ZRANGE", "z", "0", "-1")
	want := "*2\r\n$1\r\na\r\n$1\r\nc\r\n"
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestZSet_ZRemDoesNotMutateOnWrongType(t *testing.T) {
	db := store.New()
	db.Set("l", store.NewList([][]byte{[]byte("x")}))
	d := New(db)
	run(d, "ZREM", "l", "x")
	if obj, _ := db.Get("l"); obj.Type != store.TypeList || len(obj.List) != 1 {
		t.Errorf("list was modified: %+v", obj)
	}
}

// WITHSCORES / LIMIT / 에러 메시지는 redis-server 8.10.3의 응답과 맞춘다.
func TestZSet_WithScoresLimitAndErrors(t *testing.T) {
	const (
		empty    = "*0\r\n"
		notFloat = "-ERR value is not a valid float\r\n"
		syntax   = "-ERR syntax error\r\n"
		notInt   = "-ERR value is not an integer or out of range\r\n"
		badBound = "-ERR min or max is not a float\r\n"
		all      = "-inf"
	)
	abc := []string{"ZADD", "z", "1", "a", "2", "b", "3", "c"}
	tests := []struct {
		name string
		cmds [][]string // 마지막 명령의 응답만 검증한다
		want string
	}{
		{"ZRANGE withscores", [][]string{abc, {"ZRANGE", "z", "0", "1", "WITHSCORES"}}, "*4\r\n$1\r\na\r\n$1\r\n1\r\n$1\r\nb\r\n$1\r\n2\r\n"},
		{"ZRANGE withscores lowercase", [][]string{abc, {"ZRANGE", "z", "0", "0", "withscores"}}, "*2\r\n$1\r\na\r\n$1\r\n1\r\n"},
		{"ZRANGE withscores missing key", [][]string{{"ZRANGE", "z", "0", "-1", "WITHSCORES"}}, empty},
		{"ZRANGE unknown option", [][]string{abc, {"ZRANGE", "z", "0", "1", "FOO"}}, syntax},
		{"ZRANGE too many options", [][]string{abc, {"ZRANGE", "z", "0", "1", "WITHSCORES", "x"}}, syntax},
		{"ZRANGE not an integer", [][]string{abc, {"ZRANGE", "z", "x", "1"}}, notInt},

		{"ZRANGEBYSCORE withscores", [][]string{abc, {"ZRANGEBYSCORE", "z", "2", "2", "WITHSCORES"}}, "*2\r\n$1\r\nb\r\n$1\r\n2\r\n"},
		{"ZRANGEBYSCORE bad bound", [][]string{abc, {"ZRANGEBYSCORE", "z", "x", "1"}}, badBound},
		{"ZRANGEBYSCORE NaN bound", [][]string{abc, {"ZRANGEBYSCORE", "z", "nan", "1"}}, badBound},
		{"ZRANGEBYSCORE bad bound checked before key lookup", [][]string{{"ZRANGEBYSCORE", "nope", "0", "x"}}, badBound},
		{"ZRANGEBYSCORE unknown option", [][]string{abc, {"ZRANGEBYSCORE", "z", "0", "1", "FOO"}}, syntax},
		{"ZRANGEBYSCORE LIMIT missing args", [][]string{abc, {"ZRANGEBYSCORE", "z", "0", "5", "LIMIT", "1"}}, syntax},
		{"ZRANGEBYSCORE LIMIT not integer", [][]string{abc, {"ZRANGEBYSCORE", "z", "0", "5", "LIMIT", "x", "1"}}, notInt},
		{"ZRANGEBYSCORE LIMIT offset count", [][]string{abc, {"ZRANGEBYSCORE", "z", all, "+inf", "LIMIT", "1", "1"}}, "*1\r\n$1\r\nb\r\n"},
		{"ZRANGEBYSCORE LIMIT negative count is rest", [][]string{abc, {"ZRANGEBYSCORE", "z", all, "+inf", "LIMIT", "1", "-1"}}, "*2\r\n$1\r\nb\r\n$1\r\nc\r\n"},
		{"ZRANGEBYSCORE LIMIT negative offset is empty", [][]string{abc, {"ZRANGEBYSCORE", "z", all, "+inf", "LIMIT", "-1", "2"}}, empty},
		{"ZRANGEBYSCORE LIMIT offset past end", [][]string{abc, {"ZRANGEBYSCORE", "z", all, "+inf", "LIMIT", "5", "2"}}, empty},
		{"ZRANGEBYSCORE LIMIT zero count", [][]string{abc, {"ZRANGEBYSCORE", "z", all, "+inf", "LIMIT", "0", "0"}}, empty},
		{"ZRANGEBYSCORE LIMIT then WITHSCORES", [][]string{abc, {"ZRANGEBYSCORE", "z", all, "+inf", "LIMIT", "0", "1", "WITHSCORES"}}, "*2\r\n$1\r\na\r\n$1\r\n1\r\n"},
		{"ZRANGEBYSCORE WITHSCORES then LIMIT", [][]string{abc, {"ZRANGEBYSCORE", "z", all, "+inf", "WITHSCORES", "LIMIT", "2", "5"}}, "*2\r\n$1\r\nc\r\n$1\r\n3\r\n"},

		{"ZADD odd args is syntax error", [][]string{{"ZADD", "z", "1", "a", "2"}}, syntax},
		{"ZADD bad score message", [][]string{{"ZADD", "z", "x", "a"}}, notFloat},
		{"ZADD bad later score leaves new key absent", [][]string{{"ZADD", "z", "1", "a", "x", "b"}, {"EXISTS", "z"}}, ":0\r\n"},
		{"ZADD bad later score leaves existing zset unchanged", [][]string{abc, {"ZADD", "z", "9", "a", "x", "d"}, {"ZSCORE", "z", "a"}}, "$1\r\n1\r\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := newDispatcher()
			var got string
			for _, c := range tt.cmds {
				got = run(d, c...)
			}
			if got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

// 기대값은 redis-server 8.10.3의 ZSCORE 출력을 그대로 옮긴 것이다.
func TestFormatScore_MatchesRedis(t *testing.T) {
	for in, want := range map[string]string{
		"1234567": "1234567", "1e17": "100000000000000000", "1e18": "1000000000000000000",
		"1e19": "1e+19", "1e20": "1e+20", "1.5e19": "1.5e+19", "-1e20": "-1e+20",
		"123456789012345678": "123456789012345680", "12345678901234567890": "12345678901234567000",
		"0.0001": "0.0001", "0.00001": "0.00001", "1e-6": "0.000001", "0.0000012345": "1.2345e-6",
		"1e-7": "1e-7", "1.5e-7": "1.5e-7", "-1e-7": "-1e-7", "5e-324": "5e-324",
		"123456789.123": "123456789.123", "0.1": "0.1", "-0": "0", "3.0e2": "300", "-2.25": "-2.25",
		"1.7976931348623157e308": "1.7976931348623157e+308",
	} {
		f, err := strconv.ParseFloat(in, 64)
		if err != nil {
			t.Fatalf("ParseFloat(%q): %v", in, err)
		}
		if got := string(formatScore(f)); got != want {
			t.Errorf("formatScore(%s) = %q, want %q", in, got, want)
		}
	}
}

func TestZSet_ScoreInfAndFractionReplies(t *testing.T) {
	d := newDispatcher()
	run(d, "ZADD", "z", "0.1", "a", "+inf", "b", "-inf", "c")
	for member, want := range map[string]string{"a": "$3\r\n0.1\r\n", "b": "$3\r\ninf\r\n", "c": "$4\r\n-inf\r\n"} {
		if got := run(d, "ZSCORE", "z", member); got != want {
			t.Errorf("ZSCORE %s: got %q, want %q", member, got, want)
		}
	}
}

// 응답에 실린 값이 이후 명령으로 바뀌지 않아야 한다.
func TestZSet_ReplyUnaffectedByLaterCommands(t *testing.T) {
	d := newDispatcher()
	run(d, "ZADD", "z", "1", "a", "2", "b")
	reply := d.Handle([][]byte{[]byte("ZRANGE"), []byte("z"), []byte("0"), []byte("-1"), []byte("WITHSCORES")})
	run(d, "ZADD", "z", "9", "a")
	run(d, "ZREM", "z", "b")
	var got []string
	for _, v := range reply.Array {
		got = append(got, string(v.Str))
	}
	if strings.Join(got, ",") != "a,1,b,2" {
		t.Errorf("reply changed: %v", got)
	}
}
