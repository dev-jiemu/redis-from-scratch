package persist

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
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
	aof, err := OpenAOF(path)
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
		aof, err := OpenAOF(path)
		if err != nil {
			t.Fatal(err)
		}
		aof.Append(args("SET", k, "v"))
		aof.Close()
	}
	var got [][]string
	n, err := Load(path, func(a [][]byte) { got = append(got, toStrings(a)) })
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
	aof, _ := OpenAOF(path)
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
	n, err := Load(path, func(a [][]byte) { got = append(got, toStrings(a)) })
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
	if n, err := Load(filepath.Join(t.TempDir(), "nope.aof"), apply); n != 0 || err != nil {
		t.Errorf("missing file: Load = %d, %v; want 0, nil", n, err)
	}
	path := tempPath(t)
	os.WriteFile(path, nil, 0o644)
	if n, err := Load(path, apply); n != 0 || err != nil {
		t.Errorf("empty file: Load = %d, %v; want 0, nil", n, err)
	}
	if called {
		t.Error("apply was called")
	}
}

// 손상된 파일은 손상 앞의 명령까지 적용하고 에러를 낸다(말단 복구는 4-3).
func TestLoad_DamagedFileStopsWithError(t *testing.T) {
	good := "*3\r\n$3\r\nSET\r\n$1\r\na\r\n$1\r\n1\r\n"
	tests := []struct {
		name string
		tail string
	}{
		{"truncated command", "*3\r\n$3\r\nSET\r\n$1\r\nb\r\n$1\r"},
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
			n, err := Load(path, func([][]byte) { applied++ })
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
