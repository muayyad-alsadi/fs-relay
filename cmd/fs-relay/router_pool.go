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
	gen          uint64
	rawExpiresAt time.Time
	rawPending   bool
	streamOpen   bool
	graceUntil   time.Time
}

type backendRing struct {
	backends []*routerBackend
	cooldown time.Duration
	now      func() time.Time
	next     atomic.Uint64
}

func newBackendRing(urls []*url.URL, cooldown time.Duration) backendRing {
	bs := make([]*routerBackend, len(urls))
	for i, u := range urls {
		cp := *u
		bs[i] = &routerBackend{rawURL: cp.String(), url: &cp}
	}
	return backendRing{
		backends: bs,
		cooldown: cooldown,
		now:      time.Now,
	}
}

func (r *backendRing) markDown(b *routerBackend) {
	b.downUntilNano.Store(r.now().Add(r.cooldown).UnixNano())
}

func (r *backendRing) isHealthy(b *routerBackend, nowNano int64) bool {
	return nowNano >= b.downUntilNano.Load()
}

func (r *backendRing) anyHealthy() bool {
	nowNano := r.now().UnixNano()
	for _, b := range r.backends {
		if r.isHealthy(b, nowNano) {
			return true
		}
	}
	return false
}

// candidates returns healthy backends in round-robin order.
// When all backends are in cooldown, it fails open and returns all of them.
func (r *backendRing) candidates() []*routerBackend {
	n := len(r.backends)
	if n == 0 {
		return nil
	}
	start := int((r.next.Add(1) - 1) % uint64(n))
	nowNano := r.now().UnixNano()
	out := make([]*routerBackend, 0, n)
	for i := range n {
		b := r.backends[(start+i)%n]
		if r.isHealthy(b, nowNano) {
			out = append(out, b)
		}
	}
	if len(out) > 0 {
		return out
	}
	for i := range n {
		out = append(out, r.backends[(start+i)%n])
	}
	return out
}

func (r *backendRing) pick() *routerBackend {
	cands := r.candidates()
	if len(cands) == 0 {
		return nil
	}
	return cands[0]
}

type routerPool struct {
	backendRing
	halfTTL      time.Duration
	maxHalfFlows int

	mu           sync.Mutex
	nextResID    uint64
	nextGen      uint64
	reservations map[uint64]halfReservation
	flows        map[string]*halfFlow
}

func newRouterPool(urls []*url.URL, cooldown, halfTTL time.Duration) *routerPool {
	return &routerPool{
		backendRing:  newBackendRing(urls, cooldown),
		halfTTL:      halfTTL,
		maxHalfFlows: defaultMaxHalfFlows,
		reservations: map[uint64]halfReservation{},
		flows:        map[string]*halfFlow{},
	}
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
// Returns the stream ownership generation and false if the reservation expired.
func (p *routerPool) bindHalfFlow(resID uint64, signedID, clientKey string, b *routerBackend) (uint64, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	p.pruneLocked(now)
	if _, ok := p.reservations[resID]; !ok {
		return 0, false
	}
	delete(p.reservations, resID)
	p.nextGen++
	gen := p.nextGen
	p.flows[signedID] = &halfFlow{
		backend:      b,
		clientKey:    clientKey,
		gen:          gen,
		rawExpiresAt: now.Add(p.halfTTL),
		rawPending:   true,
		streamOpen:   true,
	}
	return gen, true
}

// lookupReconnect inspects an existing flow binding without transferring
// ownership. It reports whether the binding exists and whether its backend is
// currently healthy.
func (p *routerPool) lookupReconnect(signedID string) (b *routerBackend, exists, healthy bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	p.pruneLocked(now)
	f, ok := p.flows[signedID]
	if !ok {
		return nil, false, false
	}
	return f.backend, true, p.isHealthy(f.backend, now.UnixNano())
}

// activateReconnect transfers stream ownership to a replacement connection once
// the upstream has accepted it, returning the new ownership generation.
func (p *routerPool) activateReconnect(signedID string) (uint64, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	p.pruneLocked(now)
	f, ok := p.flows[signedID]
	if !ok {
		return 0, false
	}
	p.nextGen++
	f.gen = p.nextGen
	f.streamOpen = true
	return f.gen, true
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
// window when gen still matches the active stream owner; when signedID is empty
// it cancels the pending reservation instead.
func (p *routerPool) closeFlow(signedID string, resID, gen uint64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if resID != 0 {
		delete(p.reservations, resID)
	}
	if signedID == "" {
		return
	}
	f, ok := p.flows[signedID]
	if !ok || (gen != 0 && f.gen != gen) {
		return
	}
	f.streamOpen = false
	f.rawPending = false
	f.graceUntil = p.now().Add(p.halfTTL)
}
