package command

import (
	"fmt"
	"math/rand"
	"sort"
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
