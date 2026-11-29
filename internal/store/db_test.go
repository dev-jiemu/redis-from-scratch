package store

import "testing"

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
	db := New()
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
	db := New()
	db.Set("k", NewString([]byte("old")))
	db.SetExpire("k", 1000)
	db.Set("k", NewString([]byte("new")))
	if _, ok := db.ExpireAt("k"); ok {
		t.Error("Set kept the TTL, want it discarded")
	}
}

func TestDB_ReplaceKeepsExpire(t *testing.T) {
	db := New()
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
	db := New()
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
	db := New()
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
