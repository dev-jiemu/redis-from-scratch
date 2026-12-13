package persist

import (
	"errors"
	"fmt"
	"log"
	"os"
	"time"

	"redis-from-scratch/internal/protocol"
)

// SyncPolicy decides when the AOF is fsynced (Redis appendfsync).
type SyncPolicy int

const (
	// SyncEverySec fsyncs from a background goroutine once per second, so a
	// machine crash loses about a second of commands. It is the zero value
	// because it is the Redis default.
	SyncEverySec SyncPolicy = iota
	// SyncAlways fsyncs after every Append, before the dispatcher replies.
	SyncAlways
	// SyncNo never fsyncs while running and leaves flushing to the OS.
	SyncNo
)

// ParseSyncPolicy converts the -appendfsync flag value to a SyncPolicy.
func ParseSyncPolicy(s string) (SyncPolicy, error) {
	switch s {
	case "always":
		return SyncAlways, nil
	case "everysec":
		return SyncEverySec, nil
	case "no":
		return SyncNo, nil
	}
	return 0, fmt.Errorf("invalid appendfsync %q (want always, everysec or no)", s)
}

// AOF is an append-only file of write commands, each stored as the RESP array
// a client would send (Redis appendonly.aof). Replaying the file in order
// rebuilds the dataset.
//
// Append and Close must be called from one goroutine only: the dispatcher
// calls Append from the single executor goroutine. With SyncEverySec a
// background goroutine also calls fsync, which is safe to run concurrently
// with write on an *os.File; Close waits for that goroutine before closing the
// file.
type AOF struct {
	f      *os.File
	buf    []byte // reused to encode one command
	policy SyncPolicy
	sync   func() error  // f.Sync; replaceable in tests
	stop   chan struct{} // closes to stop the everysec goroutine
	done   chan struct{} // closed when the everysec goroutine has exited
}

// OpenAOF opens path for appending, creating it if needed.
func OpenAOF(path string, policy SyncPolicy) (*AOF, error) {
	return openAOF(path, policy, time.Second)
}

func openAOF(path string, policy SyncPolicy, interval time.Duration) (*AOF, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, fmt.Errorf("open aof: %w", err)
	}
	a := &AOF{f: f, policy: policy, sync: f.Sync}
	if policy == SyncEverySec {
		a.stop = make(chan struct{})
		a.done = make(chan struct{})
		go a.syncLoop(interval)
	}
	return a, nil
}

func (a *AOF) syncLoop(interval time.Duration) {
	defer close(a.done)
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-t.C:
			if err := a.sync(); err != nil {
				log.Printf("aof: fsync: %v", err)
			}
		case <-a.stop:
			return
		}
	}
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
	if a.policy == SyncAlways {
		if err := a.sync(); err != nil {
			return fmt.Errorf("fsync aof: %w", err)
		}
	}
	return nil
}

// Close stops the background fsync, flushes to disk whatever the policy, and
// closes the file.
func (a *AOF) Close() error {
	if a.stop != nil {
		close(a.stop)
		<-a.done
	}
	syncErr := a.sync()
	return errors.Join(syncErr, a.f.Close())
}

// Load replays the commands in the file at path by calling apply for each one
// in order, and returns how many it applied. A missing file is not an error:
// it means there is nothing to restore.
//
// If the file ends in the middle of a command (the process or machine died
// during an append), that partial command is not applied: Load truncates the
// file to the end of the last complete command so later appends start on a
// command boundary, and returns the number of bytes it cut off. This is Redis
// aof-load-truncated yes.
//
// Damage that is not a cut-off tail (garbage bytes, a complete value that is
// not a command) stops the load with an error after the commands before it
// were applied, and the file is left untouched.
//
// The whole file is read into memory first.
func Load(path string, apply func(args [][]byte)) (n int, truncated int64, err error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0, 0, nil
	}
	if err != nil {
		return 0, 0, fmt.Errorf("read aof: %w", err)
	}

	var offset int
	for offset < len(data) {
		v, consumed, err := protocol.Parse(data[offset:])
		if errors.Is(err, protocol.ErrIncomplete) {
			// The whole file is in memory, so nothing more can arrive: this
			// is the cut-off tail.
			if err := os.Truncate(path, int64(offset)); err != nil {
				return n, 0, fmt.Errorf("truncate aof at byte %d: %w", offset, err)
			}
			return n, int64(len(data) - offset), nil
		}
		if err != nil {
			return n, 0, fmt.Errorf("aof command %d at byte %d: %w", n+1, offset, err)
		}
		args, ok := commandArgs(v)
		if !ok {
			return n, 0, fmt.Errorf("aof command %d at byte %d: not an array of bulk strings", n+1, offset)
		}
		apply(args)
		n++
		offset += consumed
	}
	return n, 0, nil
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
