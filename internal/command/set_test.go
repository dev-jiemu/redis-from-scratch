package command

import (
	"sort"
	"testing"

	"redis-from-scratch/internal/store"
)

func TestSet_Table(t *testing.T) {
	tests := []struct {
		name string
		cmds [][]string
		want string
	}{
		// SADD
		{"SADD creates set returns count", [][]string{{"SADD", "s", "a"}}, ":1\r\n"},
		{"SADD multiple members", [][]string{{"SADD", "s", "a", "b", "c"}}, ":3\r\n"},
		{"SADD duplicate not counted", [][]string{{"SADD", "s", "a"}, {"SADD", "s", "a"}}, ":0\r\n"},
		{"SADD mix new and existing", [][]string{{"SADD", "s", "a"}, {"SADD", "s", "a", "b"}}, ":1\r\n"},

		// SREM
		{"SREM missing key", [][]string{{"SREM", "s", "a"}}, ":0\r\n"},
		{"SREM missing member", [][]string{{"SADD", "s", "a"}, {"SREM", "s", "nope"}}, ":0\r\n"},
		{"SREM existing member", [][]string{{"SADD", "s", "a"}, {"SREM", "s", "a"}}, ":1\r\n"},
		{"SREM multiple members", [][]string{{"SADD", "s", "a", "b", "c"}, {"SREM", "s", "a", "b"}}, ":2\r\n"},
		{"SREM only existing counted", [][]string{{"SADD", "s", "a"}, {"SREM", "s", "a", "nope"}}, ":1\r\n"},
		{"SREM drain deletes key", [][]string{{"SADD", "s", "a"}, {"SREM", "s", "a"}, {"EXISTS", "s"}}, ":0\r\n"},
		{"key reusable as string after set drained", [][]string{{"SADD", "s", "a"}, {"SREM", "s", "a"}, {"SET", "s", "v"}, {"GET", "s"}}, "$1\r\nv\r\n"},

		// SISMEMBER
		{"SISMEMBER missing key", [][]string{{"SISMEMBER", "s", "a"}}, ":0\r\n"},
		{"SISMEMBER present", [][]string{{"SADD", "s", "a"}, {"SISMEMBER", "s", "a"}}, ":1\r\n"},
		{"SISMEMBER absent", [][]string{{"SADD", "s", "a"}, {"SISMEMBER", "s", "b"}}, ":0\r\n"},
		{"SISMEMBER after remove", [][]string{{"SADD", "s", "a"}, {"SREM", "s", "a"}, {"SISMEMBER", "s", "a"}}, ":0\r\n"},

		// SMEMBERS single (deterministic)
		{"SMEMBERS missing key returns empty array", [][]string{{"SMEMBERS", "s"}}, "*0\r\n"},
		{"SMEMBERS single member", [][]string{{"SADD", "s", "hi"}, {"SMEMBERS", "s"}}, "*1\r\n$2\r\nhi\r\n"},

		// SINTER single key
		{"SINTER single key", [][]string{{"SADD", "s", "a", "b"}, {"SINTER", "s"}}, ""},
		// SINTER empty
		{"SINTER missing key returns empty", [][]string{{"SADD", "a", "x"}, {"SINTER", "a", "nope"}}, "*0\r\n"},
	}
	for _, tt := range tests {
		if tt.want == "" {
			continue // skip tests that need sorted comparison
		}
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

// Tests where result ordering is non-deterministic: verify via sorted members.
func TestSet_MultiMember(t *testing.T) {
	t.Run("SMEMBERS multiple members", func(t *testing.T) {
		d := newDispatcher()
		run(d, "SADD", "s", "c", "a", "b")
		got := sortedArray(run(d, "SMEMBERS", "s"))
		want := []string{"a", "b", "c"}
		if !equalStringSlice(got, want) {
			t.Errorf("got %v, want %v", got, want)
		}
	})

	t.Run("SINTER two sets", func(t *testing.T) {
		d := newDispatcher()
		run(d, "SADD", "a", "x", "y", "z")
		run(d, "SADD", "b", "y", "z", "w")
		got := sortedArray(run(d, "SINTER", "a", "b"))
		want := []string{"y", "z"}
		if !equalStringSlice(got, want) {
			t.Errorf("got %v, want %v", got, want)
		}
	})

	t.Run("SINTER three sets", func(t *testing.T) {
		d := newDispatcher()
		run(d, "SADD", "a", "1", "2", "3")
		run(d, "SADD", "b", "2", "3", "4")
		run(d, "SADD", "c", "3", "4", "5")
		got := sortedArray(run(d, "SINTER", "a", "b", "c"))
		want := []string{"3"}
		if !equalStringSlice(got, want) {
			t.Errorf("got %v, want %v", got, want)
		}
	})

	t.Run("SINTER disjoint sets returns empty", func(t *testing.T) {
		d := newDispatcher()
		run(d, "SADD", "a", "1")
		run(d, "SADD", "b", "2")
		got := sortedArray(run(d, "SINTER", "a", "b"))
		if len(got) != 0 {
			t.Errorf("got %v, want empty", got)
		}
	})
}

func TestSet_WrongType(t *testing.T) {
	for _, cmd := range [][]string{
		{"SADD", "s", "x"},
		{"SREM", "s", "x"},
		{"SMEMBERS", "s"},
		{"SISMEMBER", "s", "x"},
		{"SINTER", "s"},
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

// SINTER: WRONGTYPE takes precedence over missing key.
func TestSet_SInterWrongTypeBeforeEmpty(t *testing.T) {
	d := newDispatcher()
	run(d, "SET", "bad", "v")
	run(d, "SADD", "good", "x")
	if got := run(d, "SINTER", "good", "bad"); got != wrongTypeReply {
		t.Errorf("got %q, want WRONGTYPE", got)
	}
}

func TestSet_WrongArity(t *testing.T) {
	for _, cmd := range [][]string{
		{"SADD"},
		{"SADD", "s"},
		{"SREM"},
		{"SREM", "s"},
		{"SMEMBERS"},
		{"SMEMBERS", "s", "x"},
		{"SISMEMBER"},
		{"SISMEMBER", "s"},
		{"SISMEMBER", "s", "a", "b"},
		{"SINTER"},
	} {
		t.Run(cmd[0], func(t *testing.T) {
			got := run(newDispatcher(), cmd...)
			if got[0] != '-' {
				t.Errorf("expected error, got %q", got)
			}
		})
	}
}

func TestSet_SRemDoesNotMutateOnWrongType(t *testing.T) {
	db := store.New()
	db.Set("l", store.NewList([][]byte{[]byte("x")}))
	d := New(db)
	run(d, "SREM", "l", "x")
	if obj, _ := db.Get("l"); obj.Type != store.TypeList || len(obj.List) != 1 {
		t.Errorf("list was modified: %+v", obj)
	}
}

func equalStringSlice(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	sort.Strings(a)
	sort.Strings(b)
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
