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

type halfFlow struct {
	backend   *routerBackend
	clientKey string
	expiresAt time.Time
	active    bool
}

type routerPool struct {
	backends     []*routerBackend
	cooldown     time.Duration
	halfTTL      time.Duration
	maxHalfFlows int
	now          func() time.Time
	next         atomic.Uint64

	mu      sync.Mutex
	flows   map[string]*halfFlow
	pending map[string]int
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
		flows:        map[string]*halfFlow{},
		pending:      map[string]int{},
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

func (p *routerPool) pruneLocked(now time.Time) {
	for id, f := range p.flows {
		if f.active || !now.After(f.expiresAt) {
			continue
		}
		p.dropPendingLocked(f.clientKey)
		delete(p.flows, id)
	}
}

func (p *routerPool) dropPendingLocked(clientKey string) {
	n := p.pending[clientKey] - 1
	if n <= 0 {
		delete(p.pending, clientKey)
	} else {
		p.pending[clientKey] = n
	}
}

func (p *routerPool) reserveHalfFlow(clientKey string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pruneLocked(p.now())
	if p.pending[clientKey] >= p.maxHalfFlows {
		return errTooManyHalfFlows
	}
	p.pending[clientKey]++
	return nil
}

func (p *routerPool) bindHalfFlow(signedID, clientKey string, b *routerBackend) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	p.pruneLocked(now)
	if old, ok := p.flows[signedID]; ok && !old.active {
		p.dropPendingLocked(old.clientKey)
	}
	p.flows[signedID] = &halfFlow{
		backend:   b,
		clientKey: clientKey,
		expiresAt: now.Add(p.halfTTL),
	}
}

// matchFlow pairs a follow-up /raw request with its router-chosen backend and
// completes the half-flow slot when it is still pending.
func (p *routerPool) matchFlow(signedID string) (*routerBackend, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	p.pruneLocked(now)
	f, ok := p.flows[signedID]
	if !ok {
		return nil, false
	}
	if !f.active {
		if now.After(f.expiresAt) {
			p.dropPendingLocked(f.clientKey)
			delete(p.flows, signedID)
			return nil, false
		}
		f.active = true
		p.dropPendingLocked(f.clientKey)
	}
	return f.backend, true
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

// endFlow releases a bound flow by signedID, or cancels an unbound reservation
// by clientKey when signedID is empty.
func (p *routerPool) endFlow(signedID, clientKey string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if signedID == "" {
		p.dropPendingLocked(clientKey)
		return
	}
	f, ok := p.flows[signedID]
	if !ok {
		return
	}
	if !f.active {
		p.dropPendingLocked(f.clientKey)
	}
	delete(p.flows, signedID)
}
