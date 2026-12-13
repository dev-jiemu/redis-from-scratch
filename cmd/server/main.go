package main

import (
	"flag"
	"log"
	"net"
	"os"
	"os/signal"
	"syscall"

	"redis-from-scratch/internal/command"
	"redis-from-scratch/internal/network"
	"redis-from-scratch/internal/persist"
	"redis-from-scratch/internal/protocol"
	"redis-from-scratch/internal/store"
)

func main() {
	addr := flag.String("addr", ":6379", "listen address")
	aofPath := flag.String("aof", "", "append-only file path (empty disables persistence)")
	appendfsync := flag.String("appendfsync", "everysec", "AOF fsync policy: always, everysec or no")
	flag.Parse()

	policy, err := persist.ParseSyncPolicy(*appendfsync)
	if err != nil {
		log.Fatal(err)
	}

	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		log.Fatal(err)
	}
	dispatcher := command.New(store.New())
	var aof *persist.AOF
	if *aofPath != "" {
		aof = openAOF(dispatcher, *aofPath, policy)
	}
	srv := network.New(dispatcher)

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	closed := make(chan struct{})
	go func() {
		<-sig
		srv.Close()
		close(closed)
	}()

	log.Printf("listening on %s", ln.Addr())
	if err := srv.Serve(ln); err != nil {
		log.Fatal(err)
	}
	<-closed
	if aof != nil {
		if err := aof.Close(); err != nil {
			log.Printf("close aof: %v", err)
		}
	}
}

// openAOF replays the file into d, then makes d append new write commands to
// it. The logger is attached only after the replay so the replayed commands
// are not written back into the file.
func openAOF(d *command.Dispatcher, path string, policy persist.SyncPolicy) *persist.AOF {
	var failed int
	n, truncated, err := persist.Load(path, func(args [][]byte) {
		if d.Handle(args).Kind == protocol.Error {
			failed++
		}
	})
	if err != nil {
		log.Fatalf("load %s: %v", path, err)
	}
	log.Printf("aof: replayed %d commands from %s (%d error replies)", n, path, failed)
	if truncated > 0 {
		log.Printf("aof: %s ended in a partial command; truncated %d bytes", path, truncated)
	}

	aof, err := persist.OpenAOF(path, policy)
	if err != nil {
		log.Fatal(err)
	}
	d.SetLogger(aof)
	return aof
}
