package command

import (
	"path/filepath"
	"reflect"
	"testing"

	aofstore "redis-from-scratch/internal/persist"
	"redis-from-scratch/internal/store"
)

// 상대 TTL은 명령이 저장한 절대 시각으로 바꿔 기록한다 (fake clock = 1_000_000).
func TestAOF_RelativeTTLIsLoggedAbsolute(t *testing.T) {
	tests := []struct {
		name  string
		setup [][]string
		cmd   []string
		want  []string
	}{
		{"EXPIRE", [][]string{{"SET", "k", "v"}}, []string{"EXPIRE", "k", "100"}, []string{"PEXPIREAT", "k", "1100000"}},
		{"PEXPIRE", [][]string{{"SET", "k", "v"}}, []string{"PEXPIRE", "k", "250"}, []string{"PEXPIREAT", "k", "1000250"}},
		{"EXPIRE in the past", [][]string{{"SET", "k", "v"}}, []string{"EXPIRE", "k", "-1"}, []string{"DEL", "k"}},
		{"EXPIREAT stays as is", [][]string{{"SET", "k", "v"}}, []string{"EXPIREAT", "k", "2000"}, []string{"EXPIREAT", "k", "2000"}},
		{"SET EX", nil, []string{"SET", "k", "v", "EX", "100"}, []string{"SET", "k", "v", "PXAT", "1100000"}},
		{"SET px lowercase", nil, []string{"set", "k", "v", "px", "250"}, []string{"SET", "k", "v", "PXAT", "1000250"}},
		{"SET EX NX drops NX", nil, []string{"SET", "k", "v", "EX", "5", "NX"}, []string{"SET", "k", "v", "PXAT", "1005000"}},
		{"SET PXAT stays as is", nil, []string{"SET", "k", "v", "PXAT", "1500000"}, []string{"SET", "k", "v", "PXAT", "1500000"}},
		{"SET PXAT in the past replays to the same delete", [][]string{{"SET", "k", "old"}}, []string{"SET", "k", "v", "PXAT", "5"}, []string{"SET", "k", "v", "PXAT", "5"}},
		{"SET without TTL", nil, []string{"SET", "k", "v", "NX"}, []string{"SET", "k", "v", "NX"}},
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
			if len(rec.cmds) != 1 || !reflect.DeepEqual(rec.cmds[0], tt.want) {
				t.Errorf("logged %v, want exactly %v", rec.cmds, tt.want)
			}
		})
	}
}

func TestSet_PXAT(t *testing.T) {
	tests := []struct {
		name string
		cmd  []string
		want string
	}{
		{"future", []string{"SET", "k", "v", "PXAT", "1500000"}, "+OK\r\n"},
		{"lowercase", []string{"set", "k", "v", "pxat", "1500000"}, "+OK\r\n"},
		{"same option twice", []string{"SET", "k", "v", "PXAT", "1500000", "PXAT", "1600000"}, "+OK\r\n"},
		{"zero", []string{"SET", "k", "v", "PXAT", "0"}, "-ERR invalid expire time in 'set' command\r\n"},
		{"negative", []string{"SET", "k", "v", "PXAT", "-5"}, "-ERR invalid expire time in 'set' command\r\n"},
		{"not a number", []string{"SET", "k", "v", "PXAT", "x"}, "-ERR value is not an integer or out of range\r\n"},
		{"missing value", []string{"SET", "k", "v", "PXAT"}, "-ERR syntax error\r\n"},
		{"with EX", []string{"SET", "k", "v", "PXAT", "1500000", "EX", "5"}, "-ERR syntax error\r\n"},
		{"with PX", []string{"SET", "k", "v", "PX", "5", "PXAT", "1500000"}, "-ERR syntax error\r\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := New(store.NewWithClock(&fakeClock{now: 1_000_000}))
			if got := run(d, tt.cmd...); got != tt.want {
				t.Errorf("reply = %q, want %q", got, tt.want)
			}
		})
	}

	d := New(store.NewWithClock(&fakeClock{now: 1_000_000}))
	run(d, "SET", "k", "v", "PXAT", "1500000")
	if got := run(d, "PTTL", "k"); got != ":500000\r\n" {
		t.Errorf("PTTL after PXAT = %q, want 500000", got)
	}
	// 이미 지난 시각이면 키가 지워지고 응답은 OK다.
	run(d, "SET", "gone", "old")
	if got := run(d, "SET", "gone", "v", "PXAT", "5"); got != "+OK\r\n" {
		t.Errorf("SET PXAT in the past = %q, want +OK", got)
	}
	if got := run(d, "EXISTS", "gone"); got != ":0\r\n" {
		t.Errorf("key survived a past PXAT: EXISTS = %q", got)
	}
	// 거부된 명령은 키를 건드리지 않는다.
	run(d, "SET", "kept", "a")
	run(d, "SET", "kept", "b", "PXAT", "0")
	if got := run(d, "GET", "kept"); got != "$1\r\na\r\n" {
		t.Errorf("rejected SET changed the value: %q", got)
	}
}

// 4-4 검증: 재시작해도 TTL은 원래 만료 시각을 유지하고, 꺼져 있는 동안 만료된 키는 되살아나지 않는다.
func TestAOF_RestartKeepsAbsoluteTTL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "appendonly.aof")
	clock1 := &fakeClock{now: 1_000_000}
	d1 := New(store.NewWithClock(clock1))
	aof, err := aofstore.OpenAOF(path, aofstore.SyncNo)
	if err != nil {
		t.Fatal(err)
	}
	d1.SetLogger(aof)
	run(d1, "SET", "a", "v", "EX", "100") // 만료: 1_100_000
	run(d1, "SET", "b", "v")
	run(d1, "PEXPIRE", "b", "30000") // 만료: 1_030_000
	run(d1, "SET", "c", "v")
	run(d1, "EXPIRE", "c", "1000") // 만료: 2_000_000
	run(d1, "SET", "plain", "v")
	aof.Close()

	// 50초 뒤 재시작: b는 이미 만료됐고 a는 50초 남았다.
	clock2 := &fakeClock{now: 1_050_000}
	d2 := New(store.NewWithClock(clock2))
	if _, _, err := aofstore.Load(path, func(args [][]byte) { d2.Handle(args) }); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ cmd, want string }{
		{"a", ":50000\r\n"},
		{"b", ":-2\r\n"},
		{"c", ":950000\r\n"},
		{"plain", ":-1\r\n"},
	} {
		if got := run(d2, "PTTL", c.cmd); got != c.want {
			t.Errorf("PTTL %s after restart = %q, want %q", c.cmd, got, c.want)
		}
	}
	if got := run(d2, "GET", "b"); got != "$-1\r\n" {
		t.Errorf("key that expired while down came back: GET b = %q", got)
	}
}
