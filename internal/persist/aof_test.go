package persist

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func tempPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "appendonly.aof")
}

func args(a ...string) [][]byte {
	out := make([][]byte, len(a))
	for i, s := range a {
		out[i] = []byte(s)
	}
	return out
}

func TestAOF_AppendWritesRESP(t *testing.T) {
	path := tempPath(t)
	aof, err := OpenAOF(path, SyncNo)
	if err != nil {
		t.Fatal(err)
	}
	if err := aof.Append(args("SET", "k", "v")); err != nil {
		t.Fatal(err)
	}
	if err := aof.Append(args("RPUSH", "l", "", "a b")); err != nil {
		t.Fatal(err)
	}
	if err := aof.Close(); err != nil {
		t.Fatal(err)
	}

	got, _ := os.ReadFile(path)
	want := "*3\r\n$3\r\nSET\r\n$1\r\nk\r\n$1\r\nv\r\n" +
		"*4\r\n$5\r\nRPUSH\r\n$1\r\nl\r\n$0\r\n\r\n$3\r\na b\r\n"
	if string(got) != want {
		t.Errorf("file = %q, want %q", got, want)
	}
}

// 다시 열면 기존 파일 뒤에 이어 붙인다.
func TestAOF_ReopenAppends(t *testing.T) {
	path := tempPath(t)
	for _, k := range []string{"a", "b"} {
		aof, err := OpenAOF(path, SyncNo)
		if err != nil {
			t.Fatal(err)
		}
		aof.Append(args("SET", k, "v"))
		aof.Close()
	}
	var got [][]string
	n, _, err := Load(path, func(a [][]byte) { got = append(got, toStrings(a)) })
	if err != nil || n != 2 {
		t.Fatalf("Load = %d, %v; want 2, nil", n, err)
	}
	want := [][]string{{"SET", "a", "v"}, {"SET", "b", "v"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("replayed %v, want %v", got, want)
	}
}

func toStrings(a [][]byte) []string {
	out := make([]string, len(a))
	for i, b := range a {
		out[i] = string(b)
	}
	return out
}

func TestLoad_RoundTripBinarySafe(t *testing.T) {
	path := tempPath(t)
	aof, _ := OpenAOF(path, SyncNo)
	cmds := [][]string{
		{"SET", "key\r\n", "va\x00lue\r\n$3\r\n"},
		{"SET", "empty", ""},
		{"MSET", "한글", "값", "k", strings.Repeat("x", 100_000)},
	}
	for _, c := range cmds {
		if err := aof.Append(args(c...)); err != nil {
			t.Fatal(err)
		}
	}
	aof.Close()

	var got [][]string
	n, _, err := Load(path, func(a [][]byte) { got = append(got, toStrings(a)) })
	if err != nil || n != len(cmds) {
		t.Fatalf("Load = %d, %v; want %d, nil", n, err, len(cmds))
	}
	if !reflect.DeepEqual(got, cmds) {
		t.Error("replayed commands differ from the appended ones")
	}
}

func TestLoad_MissingOrEmptyFile(t *testing.T) {
	called := false
	apply := func([][]byte) { called = true }
	if n, tr, err := Load(filepath.Join(t.TempDir(), "nope.aof"), apply); n != 0 || tr != 0 || err != nil {
		t.Errorf("missing file: Load = %d, %d, %v; want 0, 0, nil", n, tr, err)
	}
	path := tempPath(t)
	os.WriteFile(path, nil, 0o644)
	if n, tr, err := Load(path, apply); n != 0 || tr != 0 || err != nil {
		t.Errorf("empty file: Load = %d, %d, %v; want 0, 0, nil", n, tr, err)
	}
	if called {
		t.Error("apply was called")
	}
}

// 잘린 말단이 아닌 손상은 손상 앞의 명령까지 적용하고 에러를 내며 파일은 건드리지 않는다.
func TestLoad_DamagedFileStopsWithError(t *testing.T) {
	good := "*3\r\n$3\r\nSET\r\n$1\r\na\r\n$1\r\n1\r\n"
	tests := []struct {
		name string
		tail string
	}{
		{"garbage", "hello\r\n"},
		{"not an array", "+OK\r\n"},
		{"empty array", "*0\r\n"},
		{"null element", "*2\r\n$3\r\nGET\r\n$-1\r\n"},
		{"integer element", "*2\r\n$3\r\nGET\r\n:1\r\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := tempPath(t)
			os.WriteFile(path, []byte(good+tt.tail), 0o644)
			var applied int
			n, tr, err := Load(path, func([][]byte) { applied++ })
			if got, _ := os.ReadFile(path); string(got) != good+tt.tail || tr != 0 {
				t.Errorf("file modified or truncated = %d on a non-tail error", tr)
			}
			if err == nil {
				t.Fatal("Load returned nil error")
			}
			if n != 1 || applied != 1 {
				t.Errorf("n = %d, applied = %d; want the 1 good command applied", n, applied)
			}
			if !strings.Contains(err.Error(), "command 2") || !strings.Contains(err.Error(), "byte") {
				t.Errorf("error %q does not name the damaged command and offset", err)
			}
		})
	}
}

func TestParseSyncPolicy(t *testing.T) {
	for in, want := range map[string]SyncPolicy{"always": SyncAlways, "everysec": SyncEverySec, "no": SyncNo} {
		got, err := ParseSyncPolicy(in)
		if err != nil || got != want {
			t.Errorf("ParseSyncPolicy(%q) = %v, %v; want %v", in, got, err, want)
		}
	}
	for _, in := range []string{"", "always ", "EVERYSEC", "yes"} {
		if _, err := ParseSyncPolicy(in); err == nil {
			t.Errorf("ParseSyncPolicy(%q) succeeded, want error", in)
		}
	}
}

// countSyncs replaces the AOF's fsync with a counter.
func countSyncs(a *AOF) *atomic.Int32 {
	var n atomic.Int32
	a.sync = func() error { n.Add(1); return nil }
	return &n
}

func TestAOF_AlwaysSyncsEveryAppend(t *testing.T) {
	aof, err := OpenAOF(tempPath(t), SyncAlways)
	if err != nil {
		t.Fatal(err)
	}
	n := countSyncs(aof)
	for i := 0; i < 3; i++ {
		if err := aof.Append(args("SET", "k", "v")); err != nil {
			t.Fatal(err)
		}
	}
	if got := n.Load(); got != 3 {
		t.Errorf("syncs after 3 appends = %d, want 3", got)
	}
	aof.Close()
}

func TestAOF_AlwaysReportsSyncError(t *testing.T) {
	aof, err := OpenAOF(tempPath(t), SyncAlways)
	if err != nil {
		t.Fatal(err)
	}
	aof.sync = func() error { return errors.New("disk gone") }
	if err := aof.Append(args("SET", "k", "v")); err == nil || !strings.Contains(err.Error(), "disk gone") {
		t.Errorf("Append error = %v, want fsync failure", err)
	}
}

func TestAOF_NoNeverSyncsWhileRunning(t *testing.T) {
	aof, err := OpenAOF(tempPath(t), SyncNo)
	if err != nil {
		t.Fatal(err)
	}
	n := countSyncs(aof)
	aof.Append(args("SET", "k", "v"))
	if got := n.Load(); got != 0 {
		t.Errorf("syncs = %d, want 0 before Close", got)
	}
	aof.Close()
	if got := n.Load(); got != 1 {
		t.Errorf("syncs after Close = %d, want 1", got)
	}
}

func TestAOF_EverySecSyncsInBackgroundAndStopsOnClose(t *testing.T) {
	aof, err := openAOF(tempPath(t), SyncEverySec, 5*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if err := aof.Close(); err != nil { // real goroutine starts and stops cleanly
		t.Fatal(err)
	}

	// The loop reads a.sync on every tick, so build a fresh AOF with the
	// counter in place rather than mutating a running one.
	var n atomic.Int32
	aof = &AOF{policy: SyncEverySec, sync: func() error { n.Add(1); return nil },
		stop: make(chan struct{}), done: make(chan struct{})}
	f, err := os.CreateTemp(t.TempDir(), "aof")
	if err != nil {
		t.Fatal(err)
	}
	aof.f = f
	go aof.syncLoop(5 * time.Millisecond)

	deadline := time.After(2 * time.Second)
	for n.Load() < 2 {
		select {
		case <-deadline:
			t.Fatalf("background syncs = %d, want >= 2", n.Load())
		case <-time.After(time.Millisecond):
		}
	}
	aof.Close()
	select {
	case <-aof.done:
	default:
		t.Fatal("sync goroutine still running after Close")
	}
	after := n.Load()
	time.Sleep(20 * time.Millisecond)
	if n.Load() != after {
		t.Error("background sync continued after Close")
	}
}

// 파일을 어느 바이트에서 잘라도 완전한 명령까지만 적용하고, 잘린 말단은 파일에서 제거한다.
func TestLoad_TruncatedTailIsDroppedAtEveryCut(t *testing.T) {
	cmds := [][]string{
		{"SET", "a", "1"},
		{"RPUSH", "l", "", "x y"},
		{"SET", "bin", "\r\n$3\r\n"},
	}
	var full []byte
	var ends []int // end offset of each complete command
	src := tempPath(t)
	aof, _ := OpenAOF(src, SyncNo)
	for _, c := range cmds {
		if err := aof.Append(args(c...)); err != nil {
			t.Fatal(err)
		}
		data, _ := os.ReadFile(src)
		ends = append(ends, len(data))
		full = data
	}
	aof.Close()

	for cut := 0; cut <= len(full); cut++ {
		path := tempPath(t)
		os.WriteFile(path, full[:cut], 0o644)

		wantN, wantEnd := 0, 0
		for i, e := range ends {
			if e <= cut {
				wantN, wantEnd = i+1, e
			}
		}
		var got [][]string
		n, tr, err := Load(path, func(a [][]byte) { got = append(got, toStrings(a)) })
		if err != nil {
			t.Fatalf("cut %d: %v", cut, err)
		}
		if n != wantN || len(got) != wantN || (wantN > 0 && !reflect.DeepEqual(got, cmds[:wantN])) {
			t.Errorf("cut %d: applied %d (%v), want first %d commands", cut, n, got, wantN)
		}
		if tr != int64(cut-wantEnd) {
			t.Errorf("cut %d: truncated %d bytes, want %d", cut, tr, cut-wantEnd)
		}
		if data, _ := os.ReadFile(path); !reflect.DeepEqual(data, full[:wantEnd]) {
			t.Errorf("cut %d: file is %d bytes after load, want %d", cut, len(data), wantEnd)
		}
	}
}

// 말단을 잘라낸 뒤에는 새 명령이 명령 경계에서 이어 붙는다.
func TestLoad_AppendAfterTruncatedTailStaysReplayable(t *testing.T) {
	path := tempPath(t)
	good := "*3\r\n$3\r\nSET\r\n$1\r\na\r\n$1\r\n1\r\n"
	os.WriteFile(path, []byte(good+"*3\r\n$3\r\nSET\r\n$1\r\nb\r\n$1\r"), 0o644)
	if _, _, err := Load(path, func([][]byte) {}); err != nil {
		t.Fatal(err)
	}
	aof, _ := OpenAOF(path, SyncNo)
	aof.Append(args("SET", "c", "3"))
	aof.Close()

	var got [][]string
	n, tr, err := Load(path, func(a [][]byte) { got = append(got, toStrings(a)) })
	if err != nil || tr != 0 || n != 2 {
		t.Fatalf("reload = %d, %d, %v; want 2, 0, nil", n, tr, err)
	}
	if !reflect.DeepEqual(got, [][]string{{"SET", "a", "1"}, {"SET", "c", "3"}}) {
		t.Errorf("replayed %v", got)
	}
}
