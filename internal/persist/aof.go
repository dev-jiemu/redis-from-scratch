package persist

import (
	"errors"
	"fmt"
	"os"

	"redis-from-scratch/internal/protocol"
)

// AOF is an append-only file of write commands, each stored as the RESP array
// a client would send (Redis appendonly.aof). Replaying the file in order
// rebuilds the dataset.
//
// It is not safe for concurrent use: the dispatcher calls Append from the
// single executor goroutine only. Append does not fsync yet, so a crash of the
// machine (not just the process) can lose recent commands; fsync policies are
// task 4-2.
type AOF struct {
	f   *os.File
	buf []byte // reused to encode one command
}

// OpenAOF opens path for appending, creating it if needed.
func OpenAOF(path string) (*AOF, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, fmt.Errorf("open aof: %w", err)
	}
	return &AOF{f: f}, nil
}

// Append writes args as one RESP command with a single write call.
func (a *AOF) Append(args [][]byte) error {
	elems := make([]protocol.Value, len(args))
	for i, arg := range args {
		elems[i] = protocol.Value{Kind: protocol.BulkString, Str: arg}
	}
	a.buf = protocol.Append(a.buf[:0], protocol.Value{Kind: protocol.Array, Array: elems})
	if _, err := a.f.Write(a.buf); err != nil {
		return fmt.Errorf("write aof: %w", err)
	}
	return nil
}

// Close closes the file.
func (a *AOF) Close() error {
	return a.f.Close()
}

// Load replays the commands in the file at path by calling apply for each one
// in order, and returns how many it applied. A missing file is not an error:
// it means there is nothing to restore.
//
// The whole file is read into memory first. A truncated or corrupt file stops
// the load with an error after the commands before the damage were applied;
// repairing a cut-off tail is task 4-3.
func Load(path string, apply func(args [][]byte)) (int, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("read aof: %w", err)
	}

	var n, offset int
	for offset < len(data) {
		v, consumed, err := protocol.Parse(data[offset:])
		if err != nil {
			return n, fmt.Errorf("aof command %d at byte %d: %w", n+1, offset, err)
		}
		args, ok := commandArgs(v)
		if !ok {
			return n, fmt.Errorf("aof command %d at byte %d: not an array of bulk strings", n+1, offset)
		}
		apply(args)
		n++
		offset += consumed
	}
	return n, nil
}

// commandArgs converts a parsed RESP array of bulk strings into command args.
func commandArgs(v protocol.Value) ([][]byte, bool) {
	if v.Kind != protocol.Array || v.Null || len(v.Array) == 0 {
		return nil, false
	}
	args := make([][]byte, len(v.Array))
	for i, e := range v.Array {
		if e.Kind != protocol.BulkString || e.Null {
			return nil, false
		}
		args[i] = e.Str
	}
	return args, true
}
