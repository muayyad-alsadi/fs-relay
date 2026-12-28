package client

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"fs-relay/internal/wire"

	"github.com/coder/websocket"
)

// ErrRefused marks a terminal server refusal during websocket reconnect.
var ErrRefused = errors.New("ws: refused")

// RefusalError wraps a terminal authentication or namespace refusal from the server.
type RefusalError struct {
	Err error
}

func (e *RefusalError) Error() string {
	if e != nil && e.Err != nil {
		return e.Err.Error()
	}
	return ErrRefused.Error()
}

func (e *RefusalError) Unwrap() error {
	return e.Err
}

func (e *RefusalError) Is(target error) bool {
	return target == ErrRefused
}

// Socket is one websocket to /ws/<namespace>. Calls overlap; the id matches each reply.
type Socket struct {
	conn      *websocket.Conn
	endpoint  string
	url       string
	ns        string
	token     string
	cancel    context.CancelFunc
	closed    atomic.Bool
	mu        sync.Mutex
	wmu       sync.Mutex
	next      uint64
	waiters   map[uint64]chan wire.Reply
	evicts    *evictQueue
	rel       chan struct{}
	dead      chan struct{}
	stopped   chan struct{}
	joined    chan struct{}
	joinOnce  sync.Once
	id        string
	onSession atomic.Pointer[func(string)]
	err       atomic.Pointer[error]
}

// Dial opens the websocket. Close stops the reader.
func Dial(ctx context.Context, baseURL, ns, token string) (*Socket, error) {
	if err := wire.CheckNS(ns); err != nil {
		return nil, err
	}
	if err := wire.CheckToken(token); err != nil {
		return nil, err
	}
	endpoint, err := wsEndpoint(baseURL, ns)
	if err != nil {
		return nil, err
	}
	conn, err := dialConn(ctx, endpoint, token)
	if err != nil {
		return nil, err
	}
	serveCtx, cancel := context.WithCancel(context.Background())
	s := &Socket{
		conn:     conn,
		endpoint: endpoint,
		url:      baseURL,
		ns:       ns,
		token:    token,
		cancel:   cancel,
		waiters:  map[uint64]chan wire.Reply{},
		evicts:   newEvictQueue(maxPendingEvicts),
		dead:     make(chan struct{}),
		stopped:  make(chan struct{}),
		joined:   make(chan struct{}),
	}
	go s.serve(serveCtx)
	return s.waitHello(ctx)
}

// waitHello blocks until the server has attached this socket. The hello is sent
// after attach, and an eviction published before attach is not replayed.
func (s *Socket) waitHello(ctx context.Context) (*Socket, error) {
	select {
	case <-s.joined:
		return s, nil
	case <-ctx.Done():
		_ = s.Close()
		return nil, ctx.Err()
	case <-s.stopped:
		select {
		case <-s.joined:
			return s, nil
		default:
			return nil, s.sessionErr()
		}
	}
}

func (s *Socket) markJoined() {
	s.joinOnce.Do(func() { close(s.joined) })
}

func (s *Socket) sessionErr() error {
	if err := s.Err(); err != nil {
		return err
	}
	return errors.New("ws: no session")
}

func (s *Socket) noteFail(err error) {
	if err == nil {
		err = errors.New("ws: no session")
	}
	s.err.CompareAndSwap(nil, &err)
}

// Events receives cache evictions pushed on this socket.
// Releases returns the current release broadcast. A release closes it and
// installs a new one, so every waiter wakes and the reader never blocks.
func (s *Socket) Releases() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.rel == nil {
		s.rel = make(chan struct{})
	}
	return s.rel
}

func (s *Socket) notifyRelease() {
	s.mu.Lock()
	ch := s.rel
	s.rel = make(chan struct{})
	s.mu.Unlock()
	if ch != nil {
		close(ch)
	}
}

func (s *Socket) Events() <-chan wire.Change {
	return s.evicts.out
}

// Close closes the socket and waits for the reader to finish.
func (s *Socket) Close() error {
	s.closed.Store(true)
	if s.cancel != nil {
		s.cancel()
	}
	s.kill()
	conn := s.takeConn()
	var err error
	if conn != nil {
		err = conn.Close(websocket.StatusNormalClosure, "")
	}
	<-s.stopped
	return err
}

// Done returns a channel that closes when the socket loop exits.
func (s *Socket) Done() <-chan struct{} {
	return s.stopped
}

// Err returns the terminal error that ended the socket, if any.
func (s *Socket) Err() error {
	if p := s.err.Load(); p != nil {
		return *p
	}
	return nil
}

// Call sends one method and waits for its reply. A filesystem failure is *wire.Error.
func (s *Socket) Call(ctx context.Context, method string, p wire.Params) (wire.Result, error) {
	if p.Namespace == "" {
		p.Namespace = s.ns
	}
	if p.Client == "" {
		p.Client = s.session()
	}
	id, ch, dead, err := s.begin()
	if err != nil {
		return wire.Result{}, err
	}
	defer s.end(id)
	body, err := wire.MarshalCall(id, method, p)
	if err != nil {
		return wire.Result{}, err
	}
	if err := s.send(ctx, body); err != nil {
		return wire.Result{}, fmt.Errorf("ws %s: %w", method, err)
	}
	return s.wait(ctx, method, ch, dead)
}

func wsEndpoint(base, ns string) (string, error) {
	u, err := url.Parse(base)
	if err != nil {
		return "", fmt.Errorf("url: %w", err)
	}
	switch u.Scheme {
	case "http":
		u.Scheme = "ws"
	case "https":
		u.Scheme = "wss"
	default:
		return "", fmt.Errorf("url scheme %q", u.Scheme)
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/ws/" + url.PathEscape(ns)
	return u.String(), nil
}

func (s *Socket) setSession(id string) {
	s.mu.Lock()
	s.id = id
	s.mu.Unlock()
}

// ID returns the server-signed client ID assigned on hello.
func (s *Socket) ID() string {
	return s.session()
}

// SetOnSession registers a callback invoked with the new client ID on reconnect.
func (s *Socket) SetOnSession(fn func(string)) {
	if fn == nil {
		s.onSession.Store(nil)
		return
	}
	s.onSession.Store(&fn)
}

func (s *Socket) session() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.id
}

// endpointWithID keeps the mount's client id across a reconnect, so its
// locks stay its own.
func (s *Socket) endpointWithID() string {
	id := s.session()
	if id == "" {
		return s.endpoint
	}
	return s.endpoint + "?client=" + url.QueryEscape(id)
}

func (s *Socket) begin() (uint64, <-chan wire.Reply, <-chan struct{}, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.Err(); err != nil {
		return 0, nil, nil, err
	}
	s.next++
	ch := make(chan wire.Reply, 2)
	s.waiters[s.next] = ch
	return s.next, ch, s.dead, nil
}

func (s *Socket) end(id uint64) {
	s.mu.Lock()
	delete(s.waiters, id)
	s.mu.Unlock()
}

func (s *Socket) send(ctx context.Context, b []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	conn := s.current()
	if conn == nil {
		return errors.New("connection lost")
	}
	done := make(chan error, 1)
	go func() {
		s.wmu.Lock()
		defer s.wmu.Unlock()
		if err := ctx.Err(); err != nil {
			done <- err
			return
		}
		writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), wire.Stall)
		defer cancel()
		done <- conn.Write(writeCtx, websocket.MessageBinary, b)
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Socket) wait(ctx context.Context, method string, ch <-chan wire.Reply, dead <-chan struct{}) (wire.Result, error) {
	for {
		rp, err := nextReply(ctx, method, ch, dead)
		if err != nil {
			return wire.Result{}, err
		}
		res, err, more := finish(rp)
		if !more {
			return res, err
		}
	}
}

// nextReply prefers a reply already queued. The socket closes as soon as the
// server has written the result, so dead and the reply are ready together and
// a plain select would drop the result.
func nextReply(ctx context.Context, method string, ch <-chan wire.Reply, dead <-chan struct{}) (wire.Reply, error) {
	select {
	case rp := <-ch:
		return rp, nil
	case <-ctx.Done():
		return queuedOr(ch, ctx.Err())
	case <-dead:
		return queuedOr(ch, fmt.Errorf("ws %s: connection lost", method))
	}
}

func queuedOr(ch <-chan wire.Reply, err error) (wire.Reply, error) {
	select {
	case rp := <-ch:
		return rp, nil
	default:
		return wire.Reply{}, err
	}
}

func finish(rp wire.Reply) (wire.Result, error, bool) {
	if rp.Fault != "" {
		return wire.Result{}, errors.New(rp.Fault), false
	}
	if rp.Err != nil {
		return wire.Result{}, rp.Err, false
	}
	if rp.Result != nil {
		return *rp.Result, nil, false
	}
	return wire.Result{}, errors.New("empty reply"), false
}

func (s *Socket) serve(ctx context.Context) {
	defer close(s.stopped)
	defer s.cancel()
	s.evicts.start(ctx)
	defer s.evicts.close()
	drops := 0
	everEstablished := false
	for !s.closed.Load() {
		if err := s.ensureConn(ctx, &drops); err != nil {
			s.handleDialError(err)
			return
		}
		established, alive, err := s.runSession(ctx, everEstablished)
		if s.closed.Load() {
			return
		}
		if !established && !everEstablished {
			s.noteFail(err)
			return
		}
		if established {
			logLost(s.url)
			everEstablished = true
		}
		s.kill()
		drops = nextDrops(drops, established, alive)
	}
}

func (s *Socket) ensureConn(ctx context.Context, drops *int) error {
	if s.current() != nil {
		return nil
	}
	conn, next, err := s.dialWithRetry(ctx, *drops)
	*drops = next
	if err != nil {
		return err
	}
	if !s.setConn(conn) {
		return context.Canceled
	}
	return nil
}

func (s *Socket) dialWithRetry(ctx context.Context, drops int) (*websocket.Conn, int, error) {
	for !s.closed.Load() {
		if drops > 0 && !waitRejoin(ctx) {
			return nil, drops, ctx.Err()
		}
		if s.closed.Load() {
			return nil, drops, context.Canceled
		}
		conn, err := dialConn(ctx, s.endpointWithID(), s.token)
		if err == nil {
			return conn, drops, nil
		}
		if Refused(err) || Missing(err) {
			return nil, drops, &RefusalError{Err: err}
		}
		if ctx.Err() != nil {
			return nil, drops, ctx.Err()
		}
		drops = nextDrops(drops, false, 0)
	}
	return nil, drops, context.Canceled
}

func (s *Socket) handleDialError(err error) {
	if s.closed.Load() {
		return
	}
	s.noteFail(err)
	s.kill()
}

func (s *Socket) runSession(ctx context.Context, again bool) (bool, time.Duration, error) {
	started := time.Now()
	established, err := s.loop(ctx, again)
	s.dropConn()
	return established, time.Since(started), err
}

func dialConn(ctx context.Context, endpoint, token string) (*websocket.Conn, error) {
	conn, resp, err := websocket.Dial(ctx, endpoint, &websocket.DialOptions{
		CompressionMode: websocket.CompressionDisabled,
		HTTPHeader: http.Header{
			wire.TokenHeader: {wire.TokenScheme + " " + token},
		},
	})
	if err != nil {
		return nil, dialErr(endpoint, resp, err)
	}
	conn.SetReadLimit(wire.MaxReply)
	return conn, nil
}

func dialErr(endpoint string, resp *http.Response, err error) error {
	if resp == nil || resp.Body == nil {
		return fmt.Errorf("dial %s: %w", endpoint, err)
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone {
		return statusErr("dial", resp.StatusCode, raw)
	}
	return fmt.Errorf("dial %s: %w", endpoint, err)
}

func (s *Socket) loop(ctx context.Context, again bool) (bool, error) {
	named := false
	for {
		rp, err := s.readReply(ctx)
		if err != nil {
			return named, err
		}
		if named, err = s.handle(rp, named, again); err != nil {
			return named, err
		}
	}
}

// readReply reads and decodes one message from the current connection.
func (s *Socket) readReply(ctx context.Context) (wire.Reply, error) {
	conn := s.current()
	if conn == nil {
		return wire.Reply{}, errors.New("connection lost")
	}
	readCtx, cancel := context.WithTimeout(ctx, wire.Stall)
	defer cancel()
	_, data, err := conn.Read(readCtx)
	if err != nil {
		return wire.Reply{}, err
	}
	return wire.DecodeReply(data)
}

// handle routes one message. named reports whether the session id arrived.
func (s *Socket) handle(rp wire.Reply, named, again bool) (bool, error) {
	if id, ok := sessionID(rp); ok {
		return true, s.named(id, named, again)
	}
	switch {
	case rp.Release != "":
		s.notifyRelease()
	case rp.Evict != nil:
		s.evicts.push(*rp.Evict)
	default:
		s.deliver(rp)
	}
	return named, nil
}

// named records the session id. On the first id of a session it marks the
// socket joined. After a reconnect it hands the mount a resync, because
// events sent while the socket was down may be lost.
func (s *Socket) named(id string, already, again bool) error {
	s.setSession(id)
	if already {
		return nil
	}
	s.markJoined()
	noteSession(s.url, id, again)
	if again {
		if fp := s.onSession.Load(); fp != nil && *fp != nil {
			(*fp)(id)
		}
		s.evicts.push(wire.Change{})
	}
	return nil
}

func noteSession(url, id string, again bool) {
	if again {
		logReconnected(url, id)
		return
	}
	logConnected(url, id)
}

func sessionID(rp wire.Reply) (string, bool) {
	if rp.Client == "" || rp.ID != 0 || rp.Evict != nil || rp.Result != nil || rp.Err != nil {
		return "", false
	}
	if rp.Fault != "" || rp.Release != "" {
		return "", false
	}
	return rp.Client, true
}

func (s *Socket) deliver(rp wire.Reply) {
	s.mu.Lock()
	ch := s.waiters[rp.ID]
	s.mu.Unlock()
	if ch == nil {
		return
	}
	select {
	case ch <- rp:
	default:
	}
}

func (s *Socket) current() *websocket.Conn {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.conn
}

func (s *Socket) setConn(conn *websocket.Conn) bool {
	s.mu.Lock()
	if s.closed.Load() {
		s.mu.Unlock()
		_ = conn.Close(websocket.StatusNormalClosure, "")
		return false
	}
	s.conn = conn
	s.mu.Unlock()
	return true
}

func (s *Socket) takeConn() *websocket.Conn {
	s.mu.Lock()
	defer s.mu.Unlock()
	conn := s.conn
	s.conn = nil
	return conn
}

func (s *Socket) dropConn() {
	conn := s.takeConn()
	if conn != nil {
		_ = conn.Close(websocket.StatusGoingAway, "")
	}
}

func (s *Socket) kill() {
	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case <-s.dead:
	default:
		close(s.dead)
	}
	s.dead = make(chan struct{})
}
