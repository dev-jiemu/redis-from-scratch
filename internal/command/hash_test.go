package command

import (
	"sort"
	"testing"

	"redis-from-scratch/internal/protocol"
	"redis-from-scratch/internal/store"
)

// parseStringArray parses a RESP array of bulk strings into a []string.
// Used where order is non-deterministic (e.g. HGETALL over a map).
func parseStringArray(wire string) []string {
	val, _, err := protocol.Parse([]byte(wire))
	if err != nil || val.Kind != protocol.Array {
		return nil
	}
	result := make([]string, len(val.Array))
	for i, v := range val.Array {
		result[i] = string(v.Str)
	}
	return result
}

func sortedArray(wire string) []string {
	a := parseStringArray(wire)
	sort.Strings(a)
	return a
}

func TestHash_Table(t *testing.T) {
	tests := []struct {
		name string
		cmds [][]string
		want string
	}{
		// HSET / HGET
		{"HSET creates new field returns 1", [][]string{{"HSET", "h", "f", "v"}}, ":1\r\n"},
		{"HSET updates existing field returns 0", [][]string{{"HSET", "h", "f", "a"}, {"HSET", "h", "f", "b"}}, ":0\r\n"},
		{"HSET multiple fields counts new", [][]string{{"HSET", "h", "f1", "a", "f2", "b"}}, ":2\r\n"},
		{"HSET add one to existing", [][]string{{"HSET", "h", "f1", "a"}, {"HSET", "h", "f1", "x", "f2", "b"}}, ":1\r\n"},
		{"HGET existing", [][]string{{"HSET", "h", "f", "v"}, {"HGET", "h", "f"}}, "$1\r\nv\r\n"},
		{"HGET missing field", [][]string{{"HSET", "h", "f", "v"}, {"HGET", "h", "nope"}}, "$-1\r\n"},
		{"HGET missing key", [][]string{{"HGET", "h", "f"}}, "$-1\r\n"},
		{"HGET updated value", [][]string{{"HSET", "h", "f", "old"}, {"HSET", "h", "f", "new"}, {"HGET", "h", "f"}}, "$3\r\nnew\r\n"},
		{"HGET binary-safe value", [][]string{{"HSET", "h", "f", "a\r\nb"}, {"HGET", "h", "f"}}, "$4\r\na\r\nb\r\n"},

		// HLEN
		{"HLEN missing key", [][]string{{"HLEN", "h"}}, ":0\r\n"},
		{"HLEN single field", [][]string{{"HSET", "h", "f", "v"}, {"HLEN", "h"}}, ":1\r\n"},
		{"HLEN multiple fields", [][]string{{"HSET", "h", "f1", "a", "f2", "b", "f3", "c"}, {"HLEN", "h"}}, ":3\r\n"},

		// HDEL
		{"HDEL missing key", [][]string{{"HDEL", "h", "f"}}, ":0\r\n"},
		{"HDEL missing field", [][]string{{"HSET", "h", "f", "v"}, {"HDEL", "h", "nope"}}, ":0\r\n"},
		{"HDEL existing field", [][]string{{"HSET", "h", "f", "v"}, {"HDEL", "h", "f"}}, ":1\r\n"},
		{"HDEL multiple fields", [][]string{{"HSET", "h", "f1", "a", "f2", "b"}, {"HDEL", "h", "f1", "f2"}}, ":2\r\n"},
		{"HDEL only existing counted", [][]string{{"HSET", "h", "f1", "a"}, {"HDEL", "h", "f1", "nope"}}, ":1\r\n"},
		{"HDEL field gone after del", [][]string{{"HSET", "h", "f", "v"}, {"HDEL", "h", "f"}, {"HGET", "h", "f"}}, "$-1\r\n"},
		{"HDEL drain deletes key", [][]string{{"HSET", "h", "f", "v"}, {"HDEL", "h", "f"}, {"EXISTS", "h"}}, ":0\r\n"},
		{"key reusable as string after hash drained", [][]string{{"HSET", "h", "f", "v"}, {"HDEL", "h", "f"}, {"SET", "h", "s"}, {"GET", "h"}}, "$1\r\ns\r\n"},

		// HGETALL with single field (deterministic)
		{"HGETALL missing key returns empty array", [][]string{{"HGETALL", "h"}}, "*0\r\n"},
		{"HGETALL single field", [][]string{{"HSET", "h", "f", "v"}, {"HGETALL", "h"}}, "*2\r\n$1\r\nf\r\n$1\r\nv\r\n"},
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

// HGETALL with multiple fields: order is non-deterministic, so verify via
// sorted field-value pairs.
func TestHash_HGetAllMultiField(t *testing.T) {
	d := newDispatcher()
	run(d, "HSET", "h", "b", "2", "a", "1", "c", "3")
	got := sortedArray(run(d, "HGETALL", "h"))
	want := []string{"1", "2", "3", "a", "b", "c"}
	if len(got) != len(want) {
		t.Fatalf("len=%d, want %d: %v", len(got), len(want), got)
	}
	for i, w := range want {
		if got[i] != w {
			t.Errorf("[%d] got %q, want %q", i, got[i], w)
		}
	}
}

func TestHash_WrongType(t *testing.T) {
	for _, cmd := range [][]string{
		{"HSET", "s", "f", "v"},
		{"HGET", "s", "f"},
		{"HDEL", "s", "f"},
		{"HGETALL", "s"},
		{"HLEN", "s"},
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

func TestHash_WrongArity(t *testing.T) {
	for _, cmd := range [][]string{
		{"HSET"},
		{"HSET", "h"},
		{"HSET", "h", "f"},      // missing value → arity error (odd pairs)
		{"HGET"},
		{"HGET", "h"},
		{"HGET", "h", "f", "x"}, // too many
		{"HDEL"},
		{"HDEL", "h"},
		{"HGETALL"},
		{"HGETALL", "h", "x"},
		{"HLEN"},
		{"HLEN", "h", "x"},
	} {
		t.Run(cmd[0]+"_"+lower(cmd[len(cmd)-1]), func(t *testing.T) {
			got := run(newDispatcher(), cmd...)
			if got[0] != '-' {
				t.Errorf("expected error, got %q", got)
			}
		})
	}
}

// HSET on a list must not set any field.
func TestHash_HSetDoesNotMutateOnWrongType(t *testing.T) {
	db := store.New()
	db.Set("l", store.NewList([][]byte{[]byte("x")}))
	d := New(db)
	run(d, "HSET", "l", "f", "v")
	if obj, _ := db.Get("l"); obj.Type != store.TypeList {
		t.Errorf("type changed: %+v", obj)
	}
}
