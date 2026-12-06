package command

import (
	"testing"

	"redis-from-scratch/internal/store"
)

func TestSetOptions_Table(t *testing.T) {
	const (
		ok      = "+OK\r\n"
		null    = "$-1\r\n"
		syntax  = "-ERR syntax error\r\n"
		notInt  = "-ERR value is not an integer or out of range\r\n"
		badTime = "-ERR invalid expire time in 'set' command\r\n"
	)
	tests := []struct {
		name    string
		cmds    [][]string // 마지막 명령의 응답만 검증한다 (fake clock = 1_000_000)
		want    string
		wantTTL int64 // 0이면 TTL이 없어야 한다
	}{
		{"SET EX", [][]string{{"SET", "k", "v", "EX", "10"}}, ok, 1_010_000},
		{"SET PX", [][]string{{"SET", "k", "v", "PX", "1500"}}, ok, 1_001_500},
		{"options are case-insensitive", [][]string{{"SET", "k", "v", "ex", "10"}}, ok, 1_010_000},
		{"SET EX replaces old TTL", [][]string{{"SET", "k", "v", "EX", "10"}, {"SET", "k", "w", "EX", "20"}}, ok, 1_020_000},
		{"SET without EX discards old TTL", [][]string{{"SET", "k", "v", "EX", "10"}, {"SET", "k", "w"}}, ok, 0},
		{"repeated EX: last wins", [][]string{{"SET", "k", "v", "EX", "10", "EX", "20"}}, ok, 1_020_000},

		{"NX on missing key", [][]string{{"SET", "k", "v", "NX"}}, ok, 0},
		{"NX on existing key", [][]string{{"SET", "k", "a"}, {"SET", "k", "v", "NX"}}, null, 0},
		{"NX keeps old value", [][]string{{"SET", "k", "a"}, {"SET", "k", "v", "NX"}, {"GET", "k"}}, "$1\r\na\r\n", 0},
		{"NX miss keeps old TTL", [][]string{{"SET", "k", "a", "EX", "10"}, {"SET", "k", "v", "NX", "EX", "99"}}, null, 1_010_000},
		{"XX on missing key", [][]string{{"SET", "k", "v", "XX"}}, null, 0},
		{"XX miss creates nothing", [][]string{{"SET", "k", "v", "XX"}, {"EXISTS", "k"}}, ":0\r\n", 0},
		{"XX on existing key", [][]string{{"SET", "k", "a"}, {"SET", "k", "v", "XX"}, {"GET", "k"}}, "$1\r\nv\r\n", 0},
		{"XX over a list", [][]string{{"RPUSH", "k", "a"}, {"SET", "k", "v", "XX"}}, ok, 0},
		{"NX EX together", [][]string{{"SET", "k", "v", "NX", "EX", "10"}}, ok, 1_010_000},
		{"EX XX together", [][]string{{"SET", "k", "a"}, {"SET", "k", "v", "EX", "10", "XX"}}, ok, 1_010_000},
		{"repeated NX", [][]string{{"SET", "k", "v", "NX", "NX"}}, ok, 0},

		{"NX with XX", [][]string{{"SET", "k", "v", "NX", "XX"}}, syntax, 0},
		{"XX with NX", [][]string{{"SET", "k", "v", "XX", "NX"}}, syntax, 0},
		{"EX with PX", [][]string{{"SET", "k", "v", "EX", "10", "PX", "100"}}, syntax, 0},
		{"PX with EX", [][]string{{"SET", "k", "v", "PX", "100", "EX", "10"}}, syntax, 0},
		{"EX without value", [][]string{{"SET", "k", "v", "EX"}}, syntax, 0},
		{"unknown option", [][]string{{"SET", "k", "v", "FOO"}}, syntax, 0},
		{"extra arg", [][]string{{"SET", "k", "v", "extra"}}, syntax, 0},
		{"GET unsupported", [][]string{{"SET", "k", "v", "GET"}}, syntax, 0},
		{"KEEPTTL unsupported", [][]string{{"SET", "k", "v", "KEEPTTL"}}, syntax, 0},
		{"EXAT unsupported", [][]string{{"SET", "k", "v", "EXAT", "2000"}}, syntax, 0},
		{"syntax error wins over bad number", [][]string{{"SET", "k", "v", "EX", "abc", "FOO"}}, syntax, 0},
		{"syntax error leaves key untouched", [][]string{{"SET", "k", "v", "FOO"}, {"EXISTS", "k"}}, ":0\r\n", 0},

		{"EX not an integer", [][]string{{"SET", "k", "v", "EX", "abc"}}, notInt, 0},
		{"EX float", [][]string{{"SET", "k", "v", "EX", "1.5"}}, notInt, 0},
		{"EX 0", [][]string{{"SET", "k", "v", "EX", "0"}}, badTime, 0},
		{"EX negative", [][]string{{"SET", "k", "v", "EX", "-1"}}, badTime, 0},
		{"PX 0", [][]string{{"SET", "k", "v", "PX", "0"}}, badTime, 0},
		{"EX overflow", [][]string{{"SET", "k", "v", "EX", "9223372036854775807"}}, badTime, 0},
		{"PX now+ms overflow", [][]string{{"SET", "k", "v", "PX", "9223372036854775807"}}, badTime, 0},
		{"bad EX leaves key untouched", [][]string{{"SET", "k", "a"}, {"SET", "k", "v", "EX", "0"}, {"GET", "k"}}, "$1\r\na\r\n", 0},
		{"bad EX on NX-blocked key still errors", [][]string{{"SET", "k", "a"}, {"SET", "k", "v", "NX", "EX", "0"}}, badTime, 0},
		{"SET arity", [][]string{{"SET", "k"}}, "-ERR wrong number of arguments for 'set' command\r\n", 0},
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
