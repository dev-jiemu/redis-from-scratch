package store

import (
	"fmt"
	"testing"
	"time"
)

type fakeClock struct{ now int64 }

func (c *fakeClock) Now() int64 { return c.now }

func TestDB_GetMissing(t *testing.T) {
	db := New()
	if obj, ok := db.Get("nope"); ok || obj != nil {
		t.Errorf("Get(missing) = %v, %v; want nil, false", obj, ok)
	}
}

func TestDB_SetThenGet(t *testing.T) {
	db := New()
	db.Set("k", NewString([]byte("v")))

	obj, ok := db.Get("k")
	if !ok {
		t.Fatal("Get(k) not found")
	}
	if obj.Type != TypeString || string(obj.Str) != "v" {
		t.Errorf("got %+v, want string object holding %q", obj, "v")
	}
}

func TestDB_SetOverwrites(t *testing.T) {
	db := New()
	db.Set("k", NewString([]byte("old")))
	db.Set("k", NewString([]byte("new")))

	obj, _ := db.Get("k")
	if string(obj.Str) != "new" {
		t.Errorf("got %q, want %q", obj.Str, "new")
	}
	if db.Len() != 1 {
		t.Errorf("Len = %d, want 1", db.Len())
	}
}

func TestDB_Delete(t *testing.T) {
	db := New()
	db.Set("k", NewString([]byte("v")))

	if !db.Delete("k") {
		t.Error("Delete(existing) = false, want true")
	}
	if db.Delete("k") {
		t.Error("Delete(already deleted) = true, want false")
	}
	if _, ok := db.Get("k"); ok {
		t.Error("key still present after Delete")
	}
}

func TestDB_Exists(t *testing.T) {
	db := New()
	if db.Exists("k") {
		t.Error("Exists(missing) = true")
	}
	db.Set("k", NewString([]byte("v")))
	if !db.Exists("k") {
		t.Error("Exists(present) = false")
	}
}

// 키는 바이너리 안전해야 한다(빈 문자열, NUL, CRLF 포함 가능).
func TestDB_BinarySafeKeys(t *testing.T) {
	db := New()
	keys := []string{"", "a\x00b", "a\r\nb"}
	for i, k := range keys {
		db.Set(k, NewString([]byte{byte(i)}))
	}
	for i, k := range keys {
		obj, ok := db.Get(k)
		if !ok || obj.Str[0] != byte(i) {
			t.Errorf("key %q: got %+v, %v", k, obj, ok)
		}
	}
}

func TestDB_SetExpire(t *testing.T) {
	db := NewWithClock(&fakeClock{})
	if db.SetExpire("nope", 1000) {
		t.Error("SetExpire on missing key = true, want false")
	}
	if _, ok := db.ExpireAt("nope"); ok {
		t.Error("SetExpire on missing key left an expiry behind")
	}

	db.Set("k", NewString([]byte("v")))
	if _, ok := db.ExpireAt("k"); ok {
		t.Error("new key has an expiry")
	}
	if !db.SetExpire("k", 1000) {
		t.Fatal("SetExpire on existing key = false")
	}
	if at, ok := db.ExpireAt("k"); !ok || at != 1000 {
		t.Errorf("ExpireAt = %d, %v; want 1000, true", at, ok)
	}
	db.SetExpire("k", 2000)
	if at, _ := db.ExpireAt("k"); at != 2000 {
		t.Errorf("ExpireAt after update = %d, want 2000", at)
	}
}

func TestDB_SetDiscardsExpire(t *testing.T) {
	db := NewWithClock(&fakeClock{})
	db.Set("k", NewString([]byte("old")))
	db.SetExpire("k", 1000)
	db.Set("k", NewString([]byte("new")))
	if _, ok := db.ExpireAt("k"); ok {
		t.Error("Set kept the TTL, want it discarded")
	}
}

func TestDB_ReplaceKeepsExpire(t *testing.T) {
	db := NewWithClock(&fakeClock{})
	db.Set("k", NewString([]byte("old")))
	db.SetExpire("k", 1000)
	db.Replace("k", NewString([]byte("new")))
	if obj, _ := db.Get("k"); string(obj.Str) != "new" {
		t.Errorf("Replace did not store the value: %q", obj.Str)
	}
	if at, ok := db.ExpireAt("k"); !ok || at != 1000 {
		t.Errorf("ExpireAt after Replace = %d, %v; want 1000, true", at, ok)
	}
}

func TestDB_DeleteDiscardsExpire(t *testing.T) {
	db := NewWithClock(&fakeClock{})
	db.Set("k", NewString([]byte("v")))
	db.SetExpire("k", 1000)
	db.Delete("k")
	if _, ok := db.ExpireAt("k"); ok {
		t.Error("Delete left the expiry behind")
	}
	// 같은 이름으로 다시 만든 키가 옛 TTL을 물려받으면 안 된다.
	db.Set("k", NewString([]byte("v2")))
	if _, ok := db.ExpireAt("k"); ok {
		t.Error("re-created key inherited the old TTL")
	}
}

func TestDB_Persist(t *testing.T) {
	db := NewWithClock(&fakeClock{})
	db.Set("k", NewString([]byte("v")))
	if db.Persist("k") {
		t.Error("Persist on key without TTL = true, want false")
	}
	db.SetExpire("k", 1000)
	if !db.Persist("k") {
		t.Error("Persist on key with TTL = false, want true")
	}
	if _, ok := db.ExpireAt("k"); ok {
		t.Error("Persist left the expiry behind")
	}
	if !db.Exists("k") {
		t.Error("Persist removed the key")
	}
}

func TestDB_LazyExpiry(t *testing.T) {
	// 만료 시각 1000ms. 1000ms까지는 살아 있고 1001ms부터 사라진다(Redis와 동일).
	tests := []struct {
		name string
		call func(db *DB) bool // 만료된 키를 "있다"고 보면 true
	}{
		{"Get", func(db *DB) bool { _, ok := db.Get("k"); return ok }},
		{"Exists", func(db *DB) bool { return db.Exists("k") }},
		{"Delete", func(db *DB) bool { return db.Delete("k") }},
		{"SetExpire", func(db *DB) bool { return db.SetExpire("k", 5000) }},
		{"ExpireAt", func(db *DB) bool { _, ok := db.ExpireAt("k"); return ok }},
		{"Persist", func(db *DB) bool { return db.Persist("k") }},
	}
	for _, tt := range tests {
		t.Run(tt.name+" at the expiry millisecond", func(t *testing.T) {
			clock := &fakeClock{now: 0}
			db := NewWithClock(clock)
			db.Set("k", NewString([]byte("v")))
			db.SetExpire("k", 1000)
			clock.now = 1000
			if !tt.call(db) {
				t.Error("key already gone at its expiry millisecond")
			}
		})
		t.Run(tt.name+" after expiry", func(t *testing.T) {
			clock := &fakeClock{now: 0}
			db := NewWithClock(clock)
			db.Set("k", NewString([]byte("v")))
			db.SetExpire("k", 1000)
			clock.now = 1001
			if tt.call(db) {
				t.Error("expired key still visible")
			}
			if db.Len() != 0 {
				t.Errorf("Len = %d, want the expired key removed", db.Len())
			}
		})
	}
}

func TestDB_ExpiredKeyDoesNotLeakTTLToRecreatedKey(t *testing.T) {
	for _, recreate := range []string{"Set", "Replace"} {
		t.Run(recreate, func(t *testing.T) {
			clock := &fakeClock{now: 0}
			db := NewWithClock(clock)
			db.Set("k", NewString([]byte("old")))
			db.SetExpire("k", 1000)
			clock.now = 2000
			if recreate == "Set" {
				db.Set("k", NewString([]byte("new")))
			} else {
				db.Replace("k", NewString([]byte("new")))
			}
			if at, ok := db.ExpireAt("k"); ok {
				t.Errorf("recreated key inherited TTL %d", at)
			}
			if obj, ok := db.Get("k"); !ok || string(obj.Str) != "new" {
				t.Errorf("Get = %v, %v; want the new value", obj, ok)
			}
		})
	}
}

func TestDB_ActiveExpireCycle(t *testing.T) {
	newDB := func(clock *fakeClock, expired, live, persistent int) *DB {
		db := NewWithClock(clock)
		add := func(prefix string, n int, at int64) {
			for i := 0; i < n; i++ {
				k := fmt.Sprintf("%s%d", prefix, i)
				db.Set(k, NewString([]byte("v")))
				if at != 0 {
					db.SetExpire(k, at)
				}
			}
		}
		add("expired", expired, 1000)
		add("live", live, 9000)
		add("persistent", persistent, 0)
		return db
	}

	t.Run("removes expired keys nobody accessed", func(t *testing.T) {
		db := newDB(&fakeClock{now: 2000}, 1000, 0, 0)
		if got := db.ActiveExpireCycle(time.Hour); got != 1000 {
			t.Errorf("deleted = %d, want 1000", got)
		}
		if db.Len() != 0 || len(db.expires) != 0 {
			t.Errorf("Len = %d, expires = %d; want both 0", db.Len(), len(db.expires))
		}
	})
	t.Run("keeps live and persistent keys", func(t *testing.T) {
		db := newDB(&fakeClock{now: 2000}, 300, 50, 50)
		db.ActiveExpireCycle(time.Hour)
		for i := 0; i < 50; i++ {
			for _, prefix := range []string{"live", "persistent"} {
				if k := fmt.Sprintf("%s%d", prefix, i); !db.Exists(k) {
					t.Errorf("key %q was removed", k)
				}
			}
		}
	})
	t.Run("nothing expired", func(t *testing.T) {
		db := newDB(&fakeClock{now: 500}, 0, 100, 0)
		if got := db.ActiveExpireCycle(time.Hour); got != 0 {
			t.Errorf("deleted = %d, want 0", got)
		}
		if db.Len() != 100 {
			t.Errorf("Len = %d, want 100", db.Len())
		}
	})
	t.Run("key is alive during its expiry millisecond", func(t *testing.T) {
		db := newDB(&fakeClock{now: 1000}, 10, 0, 0)
		if got := db.ActiveExpireCycle(time.Hour); got != 0 {
			t.Errorf("deleted = %d, want 0", got)
		}
	})
	t.Run("empty db", func(t *testing.T) {
		if got := NewWithClock(&fakeClock{}).ActiveExpireCycle(time.Hour); got != 0 {
			t.Errorf("deleted = %d, want 0", got)
		}
	})
	// 만료 비율이 25% 이하이면 한 번만 샘플링하므로 일부가 남을 수 있다. 여러 번 돌리면 모두 사라진다.
	t.Run("sparse expired keys are removed over repeated cycles", func(t *testing.T) {
		db := newDB(&fakeClock{now: 2000}, 20, 2000, 0)
		for i := 0; i < 10000 && len(db.expires) > 2000; i++ {
			db.ActiveExpireCycle(time.Hour)
		}
		if len(db.expires) != 2000 {
			t.Errorf("expires = %d, want only the 2000 live keys", len(db.expires))
		}
	})
}

// 시간 예산: 예산이 지나면 만료 키가 남아 있어도 멈추고 다음 cycle이 이어받는다.
func TestDB_ActiveExpireCycle_Budget(t *testing.T) {
	const n = 100_000
	newExpired := func() *DB {
		db := NewWithClock(&fakeClock{now: 2000})
		obj := NewString([]byte("v")) // 테스트 메모리를 아끼려고 모든 키가 같은 객체를 공유한다
		for i := 0; i < n; i++ {
			k := fmt.Sprintf("k%d", i)
			db.Set(k, obj)
			db.SetExpire(k, 1000)
		}
		return db
	}

	t.Run("zero budget runs exactly one pass", func(t *testing.T) {
		db := newExpired()
		got := db.ActiveExpireCycle(0)
		if got == 0 || got > activeExpireSamples {
			t.Errorf("deleted = %d, want between 1 and %d (one pass)", got, activeExpireSamples)
		}
		if db.Len() != n-got {
			t.Errorf("Len = %d, want %d", db.Len(), n-got)
		}
	})
	t.Run("repeated budgeted cycles clear everything", func(t *testing.T) {
		db := newExpired()
		cycles := 0
		for db.Len() > 0 {
			cycles++
			if cycles > n {
				t.Fatalf("not finished after %d cycles, Len = %d", cycles, db.Len())
			}
			db.ActiveExpireCycle(time.Microsecond)
		}
		if len(db.expires) != 0 {
			t.Errorf("expires = %d, want 0", len(db.expires))
		}
	})
}

// Phase 3-8 검증: 만료 키 100만 개일 때 한 cycle이 예산을 크게 넘기지 않는다.
// 명령은 executor에서 직렬 실행되므로 명령이 기다리는 최대 시간은 한 cycle의 길이다.
func TestDB_ActiveExpireCycle_MillionKeysLatency(t *testing.T) {
	if testing.Short() {
		t.Skip("builds 1M keys")
	}
	const (
		n      = 1_000_000
		budget = 25 * time.Millisecond
	)
	db := NewWithClock(&fakeClock{now: 2000})
	obj := NewString([]byte("v"))
	for i := 0; i < n; i++ {
		k := fmt.Sprintf("k%d", i)
		db.Set(k, obj)
		db.SetExpire(k, 1000)
	}

	var worst time.Duration
	var cycles int
	for db.Len() > 0 {
		start := time.Now()
		db.ActiveExpireCycle(budget)
		if d := time.Since(start); d > worst {
			worst = d
		}
		cycles++
	}
	t.Logf("%d keys: %d cycles, worst cycle %v (budget %v)", n, cycles, worst, budget)
	if cycles < 2 {
		t.Errorf("cleared in %d cycle, budget never kicked in", cycles)
	}
	// 예산 + 한 pass(20개) + 스케줄링/GC 여유. race detector가 켜져도 넉넉한 값이다.
	if worst > budget+50*time.Millisecond {
		t.Errorf("worst cycle %v exceeds budget %v by too much", worst, budget)
	}
}

func TestDB_Dirty(t *testing.T) {
	clock := &fakeClock{now: 0}
	db := NewWithClock(clock)
	obj := NewString([]byte("v"))
	tests := []struct {
		name  string
		do    func()
		dirty bool
	}{
		{"Set", func() { db.Set("k", obj) }, true},
		{"Replace", func() { db.Replace("k", obj) }, true},
		{"SetExpire on existing key", func() { db.SetExpire("k", 5000) }, true},
		{"SetExpire on missing key", func() { db.SetExpire("nope", 5000) }, false},
		{"Persist with TTL", func() { db.Persist("k") }, true},
		{"Persist without TTL", func() { db.Persist("k") }, false},
		{"MarkDirty", func() { db.MarkDirty() }, true},
		{"reads", func() { db.Get("k"); db.Exists("k"); db.ExpireAt("k"); db.Len() }, false},
		{"Delete missing key", func() { db.Delete("nope") }, false},
		{"Delete existing key", func() { db.Delete("k") }, true},
	}
	for _, tt := range tests {
		before := db.Dirty()
		tt.do()
		if got := db.Dirty() != before; got != tt.dirty {
			t.Errorf("%s: dirty changed = %v, want %v", tt.name, got, tt.dirty)
		}
	}
}

// 만료는 사용자가 한 변경이 아니므로 dirty에 잡히지 않는다.
func TestDB_ExpiryIsNotDirty(t *testing.T) {
	clock := &fakeClock{now: 0}
	db := NewWithClock(clock)
	db.Set("a", NewString([]byte("v")))
	db.SetExpire("a", 1000)
	db.Set("b", NewString([]byte("v")))
	db.SetExpire("b", 1000)
	clock.now = 2000

	before := db.Dirty()
	db.Get("a")             // lazy expiry
	db.ActiveExpireCycle(0) // active expiry
	if db.Len() != 0 {
		t.Fatalf("Len = %d, want both keys expired", db.Len())
	}
	if db.Dirty() != before {
		t.Errorf("expiry changed dirty by %d, want 0", db.Dirty()-before)
	}
}
