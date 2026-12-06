package command

import (
	"testing"

	"redis-from-scratch/internal/store"
)

// DB에 TTL을 직접 심어서(fake clock보다 미래 시각) 어떤 명령이 TTL을 유지·제거하는지 확인한다.
// 값만 바꾸는 명령은 TTL을 유지하고, SET/MSET은 지우고, 키가 사라지면 TTL도 사라진다.
func TestTTL_WhichCommandsKeepIt(t *testing.T) {
	const at = 123456 // fake clock(1000)보다 미래
	tests := []struct {
		name     string
		setup    [][]string
		cmd      []string
		wantTTL  bool
		wantKeep string // 비어 있지 않으면 이 키가 존재해야 한다
	}{
		{"INCR keeps", [][]string{{"SET", "k", "1"}}, []string{"INCR", "k"}, true, "k"},
		{"DECR keeps", [][]string{{"SET", "k", "1"}}, []string{"DECR", "k"}, true, "k"},
		{"APPEND keeps", [][]string{{"SET", "k", "a"}}, []string{"APPEND", "k", "b"}, true, "k"},
		{"LPUSH keeps", [][]string{{"RPUSH", "k", "a"}}, []string{"LPUSH", "k", "b"}, true, "k"},
		{"RPUSH keeps", [][]string{{"RPUSH", "k", "a"}}, []string{"RPUSH", "k", "b"}, true, "k"},
		{"LPOP keeps", [][]string{{"RPUSH", "k", "a", "b"}}, []string{"LPOP", "k"}, true, "k"},
		{"RPOP keeps", [][]string{{"RPUSH", "k", "a", "b"}}, []string{"RPOP", "k"}, true, "k"},
		{"HSET keeps", [][]string{{"HSET", "k", "f", "v"}}, []string{"HSET", "k", "g", "w"}, true, "k"},
		{"SADD keeps", [][]string{{"SADD", "k", "a"}}, []string{"SADD", "k", "b"}, true, "k"},
		{"ZADD keeps", [][]string{{"ZADD", "k", "1", "a"}}, []string{"ZADD", "k", "2", "b"}, true, "k"},
		{"SET discards", [][]string{{"SET", "k", "a"}}, []string{"SET", "k", "b"}, false, "k"},
		{"MSET discards", [][]string{{"SET", "k", "a"}}, []string{"MSET", "k", "b"}, false, "k"},
		{"SET over a list discards", [][]string{{"RPUSH", "k", "a"}}, []string{"SET", "k", "b"}, false, "k"},
		{"DEL discards", [][]string{{"SET", "k", "a"}}, []string{"DEL", "k"}, false, ""},
		{"popping the last element deletes key and TTL", [][]string{{"RPUSH", "k", "a"}}, []string{"LPOP", "k"}, false, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := store.NewWithClock(&fakeClock{now: 1000})
			d := New(db)
			for _, c := range tt.setup {
				run(d, c...)
			}
			db.SetExpire("k", at)
			run(d, tt.cmd...)

			got, ok := db.ExpireAt("k")
			if ok != tt.wantTTL || (ok && got != at) {
				t.Errorf("ExpireAt = %d, %v; want ttl=%v", got, ok, tt.wantTTL)
			}
			if tt.wantKeep != "" && !db.Exists(tt.wantKeep) {
				t.Errorf("key %q is gone", tt.wantKeep)
			}
		})
	}
}
