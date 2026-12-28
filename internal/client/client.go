// Package client sends one relay call as one POST.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"

	"fs-relay/internal/wire"
)

// Client talks to one fs-relay server for one namespace.
type Client struct {
	URL   string
	NS    string
	Token string
	HTTP  *http.Client

	once   sync.Once
	evicts *evictQueue
	rel    chan struct{}
	mu     sync.Mutex
	id     string
}

func (c *Client) setID(id string) {
	if id == "" {
		return
	}
	c.mu.Lock()
	c.id = id
	c.mu.Unlock()
}

// ID returns the server-signed client ID learned from join.
func (c *Client) ID() string {
	return c.clientID()
}

func (c *Client) clientID() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.id
}

const maxPendingEvicts = 4096

// evictQueue decouples the network reader from the mount's notify loop.
// push never blocks, coalesces duplicate (Parent, Name) changes, and
// collapses to a single resync if pending changes exceed cap.
type evictQueue struct {
	mu      sync.Mutex
	cap     int
	resync  bool
	order   []wire.Change
	counts  map[wire.Change]int
	wake    chan struct{}
	done    chan struct{}
	started bool
	closed  bool
	out     chan wire.Change
	wg      sync.WaitGroup
}

func newEvictQueue(capN int) *evictQueue {
	if capN <= 0 {
		capN = maxPendingEvicts
	}
	return &evictQueue{
		cap:    capN,
		counts: map[wire.Change]int{},
		wake:   make(chan struct{}, 1),
		done:   make(chan struct{}),
		out:    make(chan wire.Change, 32),
	}
}

func (q *evictQueue) start(ctx context.Context) {
	q.mu.Lock()
	if q.started || q.closed {
		q.mu.Unlock()
		return
	}
	q.started = true
	q.wg.Add(1)
	q.mu.Unlock()
	go q.pump(ctx)
}

func (q *evictQueue) push(ch wire.Change) {
	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return
	}
	q.enqueueLocked(ch)
	q.mu.Unlock()
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

func (q *evictQueue) enqueueLocked(ch wire.Change) {
	if ch.IsResync() {
		q.collapseLocked()
		return
	}
	key := wire.Change{Parent: ch.Parent, Name: ch.Name}
	if q.counts[key] > 0 {
		q.counts[key]++
		return
	}
	if len(q.order) >= q.cap {
		q.collapseLocked()
		return
	}
	q.order = append(q.order, key)
	q.counts[key] = 1
}

func (q *evictQueue) collapseLocked() {
	q.resync = true
	q.order = nil
	clear(q.counts)
}

func (q *evictQueue) pop() (wire.Change, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.resync {
		q.resync = false
		return wire.Change{}, true
	}
	if len(q.order) == 0 {
		return wire.Change{}, false
	}
	ch := q.order[0]
	q.order = q.order[1:]
	if len(q.order) == 0 {
		q.order = nil
	}
	n := q.counts[ch]
	delete(q.counts, ch)
	if n > 1 {
		ch.Coalesced = true
	}
	return ch, true
}

func (q *evictQueue) pump(ctx context.Context) {
	defer q.wg.Done()
	for {
		ch, ok := q.pop()
		if !ok {
			select {
			case <-q.wake:
				continue
			case <-ctx.Done():
				return
			case <-q.done:
				return
			}
		}
		select {
		case q.out <- ch:
		case <-ctx.Done():
			return
		case <-q.done:
			return
		}
	}
}

func (q *evictQueue) close() {
	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return
	}
	q.closed = true
	close(q.done)
	q.mu.Unlock()
	q.wg.Wait()
}

// Events receives cache evictions from the join stream.
func (c *Client) Events() <-chan wire.Change {
	c.ensure()
	return c.evicts.out
}

func (c *Client) ensure() {
	c.once.Do(func() {
		c.evicts = newEvictQueue(maxPendingEvicts)
	})
}

// Releases returns the current release broadcast. A release closes it and
// installs a new one, so every waiter wakes and the reader never blocks.
func (c *Client) Releases() <-chan struct{} {
	c.mu.Lock()
	ch := c.ensureRelLocked()
	c.mu.Unlock()
	return ch
}

func (c *Client) notifyRelease() {
	next := make(chan struct{})
	c.mu.Lock()
	prev := c.rel
	c.rel = next
	c.mu.Unlock()
	if prev != nil {
		close(prev)
	}
}

func (c *Client) ensureRelLocked() chan struct{} {
	if c.rel == nil {
		c.rel = make(chan struct{})
	}
	return c.rel
}

// Call posts method and returns the result. A filesystem failure is *wire.Error.
func (c *Client) Call(ctx context.Context, method string, p wire.Params) (wire.Result, error) {
	if p.Namespace == "" {
		p.Namespace = c.NS
	}
	if p.Client == "" {
		p.Client = c.clientID()
	}
	body, err := wire.MarshalRequest(method, p)
	if err != nil {
		return wire.Result{}, err
	}
	endpoint := strings.TrimRight(c.URL, "/") + "/fs/" + url.PathEscape(p.Namespace)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return wire.Result{}, fmt.Errorf("request: %w", err)
	}
	req.Header.Set("Content-Type", wire.ContentType)
	authorize(req.Header, c.Token)
	resp, err := c.http().Do(req)
	if err != nil {
		return wire.Result{}, fmt.Errorf("post %s: %w", method, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, wire.MaxReply+1))
	if err != nil {
		return wire.Result{}, fmt.Errorf("read %s: %w", method, err)
	}
	if len(raw) > wire.MaxReply {
		return wire.Result{}, fmt.Errorf("read %s: reply over %d bytes", method, wire.MaxReply)
	}
	if resp.StatusCode != http.StatusOK {
		return wire.Result{}, statusErr("post "+method, resp.StatusCode, raw)
	}
	res, err := wire.DecodeResponse(raw)
	if err != nil {
		return wire.Result{}, err
	}
	return res, nil
}

func (c *Client) http() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return http.DefaultClient
}

func authorize(h http.Header, token string) {
	h.Set(wire.TokenHeader, wire.TokenScheme+" "+token)
}

// rejected is a token the server will keep refusing. Retrying does not change it.
type rejected struct{ Why string }

func (e *rejected) Error() string {
	return fmt.Sprintf("the server refused the token (%s). Stopping. If it restarted without -token, it printed a new one", e.Why)
}

// Refused reports a token rejection. Another try will get the same answer.
func Refused(err error) bool {
	var rej *rejected
	return errors.As(err, &rej)
}

// missing is a namespace the server does not have. Retrying does not change it.
type missing struct{ why string }

func (e *missing) Error() string { return e.why }

// Missing reports a missing namespace. Another try will get the same answer.
func Missing(err error) bool {
	var m *missing
	return errors.As(err, &m)
}

func statusErr(op string, status int, body []byte) error {
	if status == http.StatusUnauthorized {
		why := tokenWhy(body)
		if why == "" {
			why = "unauthorized"
		}
		return &rejected{Why: why}
	}
	if status == http.StatusNotFound || status == http.StatusGone {
		why := strings.TrimSpace(string(body))
		if why == "" {
			why = "namespace does not exist"
		}
		return &missing{why: why}
	}
	return fmt.Errorf("%s: http %d", op, status)
}

func tokenWhy(body []byte) string {
	var msg struct {
		Error wire.Error `json:"error"`
	}
	if json.Unmarshal(body, &msg) != nil || msg.Error.Message == "" {
		return ""
	}
	return msg.Error.Message
}
