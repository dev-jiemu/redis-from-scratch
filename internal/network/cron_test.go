package network

import (
	"net"
	"testing"
	"time"

	"redis-from-scratch/internal/protocol"
)

// cronHandler가 Handle과 Cron에서 같은 변수를 락 없이 건드린다. 두 호출이 서로 다른
// goroutine에서 실행되면 -race가 잡는다.
type cronHandler struct {
	shared int
	ticks  chan struct{}
	panics bool
}

func (h *cronHandler) Handle(args [][]byte) protocol.Value {
	h.shared++
	return bulk(string(args[0]))
}

func (h *cronHandler) Cron() {
	h.shared++
	select {
	case h.ticks <- struct{}{}:
	default:
	}
	if h.panics {
		panic("cron boom")
	}
}

func startCronServer(t *testing.T, h Handler, every time.Duration) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := newServerWithCron(h, defaultQueryLimit, every)
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ln) }()
	t.Cleanup(func() {
		srv.Close()
		if err := <-served; err != nil {
			t.Errorf("Serve returned %v, want nil after Close", err)
		}
	})
	return ln.Addr().String()
}

func waitTick(t *testing.T, h *cronHandler) {
	t.Helper()
	select {
	case <-h.ticks:
	case <-time.After(3 * time.Second):
		t.Fatal("Cron was not called")
	}
}

func TestServer_CronRunsPeriodicallyOnExecutor(t *testing.T) {
	h := &cronHandler{ticks: make(chan struct{}, 1)}
	addr := startCronServer(t, h, 5*time.Millisecond)
	conn := dial(t, addr)

	// 명령과 Cron이 번갈아 실행돼도 응답은 정상이다.
	for i := 0; i < 20; i++ {
		conn.Write(command("PING"))
		expectRead(t, conn, reply("PING"))
	}
	waitTick(t, h)
	waitTick(t, h)
}

func TestServer_CronPanicIsRecovered(t *testing.T) {
	h := &cronHandler{ticks: make(chan struct{}, 1), panics: true}
	addr := startCronServer(t, h, 5*time.Millisecond)

	waitTick(t, h)
	waitTick(t, h) // panic 뒤에도 executor가 살아 계속 호출한다
	conn := dial(t, addr)
	conn.Write(command("PING"))
	expectRead(t, conn, reply("PING"))
}

// Cron을 구현하지 않는 Handler는 ticker 없이 그대로 동작한다.
func TestServer_NoCronWithoutInterface(t *testing.T) {
	addr := startCronServer(t, echoHandler, time.Millisecond)
	conn := dial(t, addr)
	conn.Write(command("PING"))
	expectRead(t, conn, reply("PING"))
}
