package main

import (
	"errors"
	"net/url"
	"sync"
	"sync/atomic"
	"time"
)

const defaultMaxHalfFlows = 4

var errTooManyHalfFlows = errors.New("too many in-transit half-flows")

type routerBackend struct {
	rawURL        string
	url           *url.URL
	downUntilNano atomic.Int64
	inflight      atomic.Int64
}

type halfReservation struct {
	clientKey string
	expiresAt time.Time
}

type halfFlow struct {
	backend      *routerBackend
	clientKey    string
	rawExpiresAt time.Time
	rawPending   bool
	streamOpen   bool
	graceUntil   time.Time
}

type routerPool struct {
	backends     []*routerBackend
	cooldown     time.Duration
	halfTTL      time.Duration
	maxHalfFlows int
	now          func() time.Time
	next         atomic.Uint64

	mu           sync.Mutex
	nextResID    uint64
	reservations map[uint64]halfReservation
	flows        map[string]*halfFlow
}

func newRouterPool(urls []*url.URL, cooldown, halfTTL time.Duration) *routerPool {
	bs := make([]*routerBackend, len(urls))
	for i, u := range urls {
		cp := *u
		bs[i] = &routerBackend{rawURL: cp.String(), url: &cp}
	}
	return &routerPool{
		backends:     bs,
		cooldown:     cooldown,
		halfTTL:      halfTTL,
		maxHalfFlows: defaultMaxHalfFlows,
		now:          time.Now,
		reservations: map[uint64]halfReservation{},
		flows:        map[string]*halfFlow{},
	}
}

func (p *routerPool) markDown(b *routerBackend) {
	b.downUntilNano.Store(p.now().Add(p.cooldown).UnixNano())
}

func (p *routerPool) isHealthy(b *routerBackend, nowNano int64) bool {
	return nowNano >= b.downUntilNano.Load()
}

func (p *routerPool) anyHealthy() bool {
	nowNano := p.now().UnixNano()
	for _, b := range p.backends {
		if p.isHealthy(b, nowNano) {
			return true
		}
	}
	return false
}

// candidates returns healthy backends in round-robin order.
// When all backends are in cooldown, it fails open and returns all of them.
func (p *routerPool) candidates() []*routerBackend {
	n := len(p.backends)
	if n == 0 {
		return nil
	}
	start := int((p.next.Add(1) - 1) % uint64(n))
	nowNano := p.now().UnixNano()
	out := make([]*routerBackend, 0, n)
	for i := range n {
		b := p.backends[(start+i)%n]
		if p.isHealthy(b, nowNano) {
			out = append(out, b)
		}
	}
	if len(out) > 0 {
		return out
	}
	for i := range n {
		out = append(out, p.backends[(start+i)%n])
	}
	return out
}

func (p *routerPool) pick() *routerBackend {
	cands := p.candidates()
	if len(cands) == 0 {
		return nil
	}
	return cands[0]
}

func (p *routerPool) pruneReservationsLocked(now time.Time) {
	for id, res := range p.reservations {
		if now.After(res.expiresAt) {
			delete(p.reservations, id)
		}
	}
}

func (p *routerPool) pruneFlowsLocked(now time.Time) {
	for id, f := range p.flows {
		if f.rawPending && now.After(f.rawExpiresAt) {
			f.rawPending = false
		}
		if !f.streamOpen && now.After(f.graceUntil) {
			delete(p.flows, id)
		}
	}
}

func (p *routerPool) pruneLocked(now time.Time) {
	p.pruneReservationsLocked(now)
	p.pruneFlowsLocked(now)
}

func (p *routerPool) pendingCountLocked(clientKey string) int {
	n := 0
	for _, res := range p.reservations {
		if res.clientKey == clientKey {
			n++
		}
	}
	for _, f := range p.flows {
		if f.rawPending && f.clientKey == clientKey {
			n++
		}
	}
	return n
}

func (p *routerPool) reserveHalfFlow(clientKey string) (uint64, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	p.pruneLocked(now)
	if p.pendingCountLocked(clientKey) >= p.maxHalfFlows {
		return 0, errTooManyHalfFlows
	}
	p.nextResID++
	id := p.nextResID
	p.reservations[id] = halfReservation{
		clientKey: clientKey,
		expiresAt: now.Add(p.halfTTL),
	}
	return id, nil
}

// bindHalfFlow converts an unexpired reservation into a live flow binding.
// Returns false if the reservation already expired.
func (p *routerPool) bindHalfFlow(resID uint64, signedID, clientKey string, b *routerBackend) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	p.pruneLocked(now)
	if _, ok := p.reservations[resID]; !ok {
		return false
	}
	delete(p.reservations, resID)
	p.flows[signedID] = &halfFlow{
		backend:      b,
		clientKey:    clientKey,
		rawExpiresAt: now.Add(p.halfTTL),
		rawPending:   true,
		streamOpen:   true,
	}
	return true
}

// reconnectFlow returns the existing healthy backend for a client reconnecting
// within the short grace window, re-opening its stream binding.
func (p *routerPool) reconnectFlow(signedID string) (*routerBackend, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	p.pruneLocked(now)
	f, ok := p.flows[signedID]
	if !ok || !p.isHealthy(f.backend, now.UnixNano()) {
		return nil, false
	}
	f.streamOpen = true
	return f.backend, true
}

// matchFlow pairs a follow-up /raw request with its router-chosen backend.
// A pending half-flow completes and frees its budget slot when attached within
// the short continuation window.
func (p *routerPool) matchFlow(signedID string) (*routerBackend, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	p.pruneLocked(now)
	f, ok := p.flows[signedID]
	if !ok || !f.streamOpen {
		return nil, false
	}
	if f.rawPending {
		if now.After(f.rawExpiresAt) {
			f.rawPending = false
			return nil, false
		}
		f.rawPending = false
		return f.backend, true
	}
	// Already paired earlier while stream is open (e.g. additional pooled raw conns),
	// or expired before first raw attach: distinguish via zero vs non-zero rawExpiresAt.
	if !f.rawExpiresAt.IsZero() && now.After(f.rawExpiresAt) {
		return nil, false
	}
	return f.backend, true
}

func (p *routerPool) markFlowRawPaired(signedID string) {
	p.mu.Lock()
	if f, ok := p.flows[signedID]; ok {
		f.rawPending = false
		f.rawExpiresAt = time.Time{}
	}
	p.mu.Unlock()
}

func (p *routerPool) pickForClient(signedID string) *routerBackend {
	if signedID != "" {
		p.mu.Lock()
		p.pruneLocked(p.now())
		f, ok := p.flows[signedID]
		p.mu.Unlock()
		if ok {
			return f.backend
		}
	}
	return p.pick()
}

// closeFlow marks a bound stream closed and starts its short reconnect grace
// window; when signedID is empty it cancels the pending reservation instead.
func (p *routerPool) closeFlow(signedID string, resID uint64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if resID != 0 {
		delete(p.reservations, resID)
	}
	if signedID == "" {
		return
	}
	f, ok := p.flows[signedID]
	if !ok {
		return
	}
	f.streamOpen = false
	f.rawPending = false
	f.graceUntil = p.now().Add(p.halfTTL)
}
