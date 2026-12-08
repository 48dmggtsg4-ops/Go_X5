package server

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestGracefulFinishesActiveRequest(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	free := func() { once.Do(func() { close(release) }) }
	defer free()
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		<-release
		io.WriteString(w, "order ready")
	})}
	listener := newPipeListener()
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- Run(ctx, srv, listener, 2*time.Second) }()
	response := make(chan error, 1)
	client := &http.Client{
		Timeout:   3 * time.Second,
		Transport: &http.Transport{DialContext: listener.DialContext},
	}
	defer client.CloseIdleConnections()
	go func() {
		res, err := client.Get("http://orders.test/orders/slow")
		if err == nil {
			body, e := io.ReadAll(res.Body)
			res.Body.Close()
			err = e
			if err == nil && (res.StatusCode != 200 || strings.TrimSpace(string(body)) != "order ready") {
				err = errors.New("incomplete response")
			}
		}
		response <- err
	}()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("handler not started")
	}
	cancel()
	// Close закрывает listener.closed: ждём конкретное событие без Sleep.
	select {
	case <-listener.closed:
	case <-time.After(time.Second):
		t.Fatal("new connections are still accepted")
	}
	select {
	case err := <-done:
		t.Fatalf("returned before active request ended: %v", err)
	default:
	}
	free()
	select {
	case err := <-response:
		if err != nil {
			t.Fatalf("request interrupted: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("request stuck")
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("shutdown stuck")
	}
}

func TestDeadlineClosesConnection(t *testing.T) {
	entered, exited := make(chan struct{}), make(chan struct{})
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		<-r.Context().Done()
		close(exited)
	})}
	listener := newPipeListener()
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- Run(ctx, srv, listener, 30*time.Millisecond) }()
	response := make(chan error, 1)
	client := &http.Client{
		Timeout:   time.Second,
		Transport: &http.Transport{DialContext: listener.DialContext},
	}
	defer client.CloseIdleConnections()
	go func() {
		res, err := client.Get("http://orders.test/orders/slow")
		if res != nil {
			res.Body.Close()
		}
		response <- err
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("handler not started")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err=%v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("shutdown stuck")
	}
	select {
	case <-exited:
	case <-time.After(time.Second):
		t.Fatal("connection was not closed")
	}
	select {
	case err := <-response:
		if err == nil {
			t.Fatal("expected interrupted request")
		}
	case <-time.After(time.Second):
		t.Fatal("client stuck")
	}
}

func TestServeError(t *testing.T) {
	wantErr := errors.New("ошибка listener")
	listener := &failedListener{err: wantErr}
	srv := &http.Server{}
	done := make(chan error, 1)
	go func() { done <- Run(context.Background(), srv, listener, time.Second) }()
	select {
	case err := <-done:
		if !errors.Is(err, wantErr) {
			t.Fatalf("ошибка = %v, нужна %v", err, wantErr)
		}
	case <-time.After(time.Second):
		t.Fatal("Run не вернулся после ошибки Serve")
	}
}

func TestAlreadyCanceled(t *testing.T) {
	listener := newPipeListener()
	srv := &http.Server{}
	defer srv.Close()
	defer listener.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	done := make(chan error, 1)
	go func() { done <- Run(ctx, srv, listener, time.Second) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run не завершился с заранее отменённым контекстом")
	}
}

type failedListener struct {
	err error
}

func (l *failedListener) Accept() (net.Conn, error) { return nil, l.err }
func (l *failedListener) Close() error              { return nil }
func (l *failedListener) Addr() net.Addr            { return &net.TCPAddr{} }

// pipeListener соединяет настоящий HTTP-клиент и сервер без TCP-порта.
type pipeListener struct {
	connections chan net.Conn
	closed      chan struct{}
	once        sync.Once
}

func newPipeListener() *pipeListener {
	return &pipeListener{
		connections: make(chan net.Conn),
		closed:      make(chan struct{}),
	}
}

func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case <-l.closed:
		return nil, net.ErrClosed
	case conn := <-l.connections:
		return conn, nil
	}
}

func (l *pipeListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func (l *pipeListener) Addr() net.Addr {
	return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 8080}
}

func (l *pipeListener) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	serverConn, clientConn := net.Pipe()
	select {
	case <-ctx.Done():
		serverConn.Close()
		clientConn.Close()
		return nil, ctx.Err()
	case <-l.closed:
		serverConn.Close()
		clientConn.Close()
		return nil, net.ErrClosed
	case l.connections <- serverConn:
		return clientConn, nil
	}
}
