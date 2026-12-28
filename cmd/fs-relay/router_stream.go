package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"syscall"
	"time"

	"fs-relay/internal/wire"

	"github.com/coder/websocket"
)

type routerFlow struct {
	pool     *routerPool
	backend  *routerBackend
	ckey     string
	signedID string
	resID    uint64
	gen      uint64
	rejoin   bool
	closed   bool
}

func (rt *router) openFlow(ckey, cid string) (*routerFlow, int, error) {
	if cid != "" && clientSigned(rt.cfg.backendToken, cid) {
		b, exists, healthy := rt.pool.lookupReconnect(cid)
		if exists && healthy {
			return &routerFlow{pool: rt.pool, backend: b, ckey: ckey, signedID: cid, rejoin: true}, 0, nil
		}
		if exists {
			return nil, http.StatusServiceUnavailable, fmt.Errorf("session backend temporarily unavailable")
		}
		if len(rt.pool.backends) > 1 {
			return nil, http.StatusGone, fmt.Errorf("session expired; remount required")
		}
	}
	resID, err := rt.pool.reserveHalfFlow(ckey)
	if err != nil {
		return nil, http.StatusTooManyRequests, err
	}
	b := rt.pool.pick()
	if b == nil {
		rt.pool.closeFlow("", resID, 0)
		return nil, http.StatusBadGateway, fmt.Errorf("no healthy backends")
	}
	return &routerFlow{pool: rt.pool, backend: b, ckey: ckey, resID: resID}, 0, nil
}

func (f *routerFlow) activate() bool {
	if !f.rejoin {
		return true
	}
	gen, ok := f.pool.activateReconnect(f.signedID)
	if !ok {
		return false
	}
	f.gen = gen
	f.rejoin = false
	return true
}

func (f *routerFlow) bind(signedID string) bool {
	if f.resID == 0 {
		return true
	}
	if signedID == "" {
		return false
	}
	gen, ok := f.pool.bindHalfFlow(f.resID, signedID, f.ckey, f.backend)
	if !ok {
		return false
	}
	f.signedID = signedID
	f.gen = gen
	f.resID = 0
	return true
}

func (f *routerFlow) Close() {
	if f == nil || f.closed {
		return
	}
	f.closed = true
	if f.rejoin {
		return
	}
	f.pool.closeFlow(f.signedID, f.resID, f.gen)
}

func (rt *router) serveRouterJoin(w http.ResponseWriter, r *http.Request, ns, client string, body []byte) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	flow, code, err := rt.openFlow(clientIP(r), client)
	if err != nil {
		http.Error(w, err.Error(), code)
		return
	}
	defer flow.Close()
	req, err := rt.newBackendFSRequest(r.Context(), flow.backend, ns, body)
	if err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	resp, err := rt.client.Do(req)
	if err != nil {
		rt.markBackendErr(r.Context(), flow.backend)
		http.Error(w, "backend unavailable", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		copyHTTPResponse(w, resp)
		return
	}
	if !flow.activate() {
		http.Error(w, "session expired; remount required", http.StatusGone)
		return
	}
	pumpJoinStream(w, flusher, resp.Body, flow)
}

func bindJoinFrame(frame []byte, flow *routerFlow) bool {
	p, err := wire.DecodePub(frame)
	if err != nil || p.Client == "" {
		return true
	}
	return flow.bind(p.Client)
}

func pumpJoinStream(w http.ResponseWriter, flusher http.Flusher, body io.Reader, flow *routerFlow) {
	w.Header().Set("Content-Type", wire.ContentType)
	w.WriteHeader(http.StatusOK)
	for {
		frame, err := wire.ReadFrame(body)
		if err != nil {
			return
		}
		if flow.resID != 0 && !bindJoinFrame(frame, flow) {
			return
		}
		if err := wire.WriteFrame(w, frame); err != nil {
			return
		}
		flusher.Flush()
	}
}

func (rt *router) serveWS(w http.ResponseWriter, r *http.Request) {
	ns := r.PathValue("ns")
	if err := wire.CheckNS(ns); err != nil {
		http.Error(w, "bad namespace", http.StatusBadRequest)
		return
	}
	flow, code, err := rt.openFlow(clientIP(r), r.URL.Query().Get("client"))
	if err != nil {
		http.Error(w, err.Error(), code)
		return
	}
	defer flow.Close()
	upConn, hello, signedID, status, err := rt.dialUpstreamWS(r.Context(), flow.backend, ns, flow.signedID)
	if err != nil {
		rt.writeUpstreamWSErr(w, r.Context(), flow.backend, status, err)
		return
	}
	defer upConn.Close(websocket.StatusNormalClosure, "")
	if !flow.activate() {
		http.Error(w, "session expired; remount required", http.StatusGone)
		return
	}
	if flow.resID != 0 && !flow.bind(signedID) {
		http.Error(w, "half-flow reservation expired", http.StatusRequestTimeout)
		return
	}
	clientConn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true,
		CompressionMode:    websocket.CompressionDisabled,
	})
	if err != nil {
		return
	}
	defer clientConn.Close(websocket.StatusNormalClosure, "")
	clientConn.SetReadLimit(wire.MaxBody)
	bridgeWS(r.Context(), clientConn, upConn, hello, ns)
}

func (rt *router) writeUpstreamWSErr(w http.ResponseWriter, ctx context.Context, b *routerBackend, status int, err error) {
	log.Printf("fs-relay router: upstream ws: %v", err)
	if status == 0 {
		rt.markBackendErr(ctx, b)
		http.Error(w, "backend unavailable", http.StatusBadGateway)
		return
	}
	http.Error(w, http.StatusText(status), status)
}

func (rt *router) dialUpstreamWS(ctx context.Context, b *routerBackend, ns, rejoinID string) (*websocket.Conn, []byte, string, int, error) {
	upURL := wsBackendURL(b.url, ns, rejoinID)
	hdr := http.Header{wire.TokenHeader: {wire.TokenScheme + " " + rt.cfg.backendToken}}
	dctx, cancel := context.WithTimeout(ctx, rt.cfg.backendTimeout)
	defer cancel()
	upConn, resp, err := websocket.Dial(dctx, upURL, &websocket.DialOptions{
		HTTPHeader:      hdr,
		CompressionMode: websocket.CompressionDisabled,
	})
	if err != nil {
		if resp != nil {
			return nil, nil, "", resp.StatusCode, fmt.Errorf("upstream status %d", resp.StatusCode)
		}
		return nil, nil, "", 0, err
	}
	upConn.SetReadLimit(wire.MaxBody)
	_, hello, err := upConn.Read(dctx)
	if err != nil {
		upConn.Close(websocket.StatusAbnormalClosure, "")
		return nil, nil, "", 0, err
	}
	var signedID string
	if rp, perr := wire.DecodeReply(hello); perr == nil && rp.Client != "" {
		signedID = rp.Client
	}
	return upConn, hello, signedID, http.StatusSwitchingProtocols, nil
}

func wsBackendURL(base *url.URL, ns, rejoinID string) string {
	u := *base
	if u.Scheme == "https" {
		u.Scheme = "wss"
	} else {
		u.Scheme = "ws"
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/ws/" + url.PathEscape(ns)
	if rejoinID != "" {
		u.RawQuery = "client=" + url.QueryEscape(rejoinID)
	}
	return u.String()
}

func bridgeWS(parent context.Context, clientConn, upConn *websocket.Conn, hello []byte, ns string) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	wr := &wsWriter{conn: clientConn}
	if err := wr.send(ctx, hello); err != nil {
		return
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer cancel()
		for {
			_, msg, err := upConn.Read(ctx)
			if err != nil || wr.send(ctx, msg) != nil {
				return
			}
		}
	}()
	pumpWSClient(ctx, clientConn, upConn, wr, ns)
	cancel()
	_ = upConn.Close(websocket.StatusNormalClosure, "")
	_ = clientConn.Close(websocket.StatusNormalClosure, "")
	wg.Wait()
}

func pumpWSClient(ctx context.Context, clientConn, upConn *websocket.Conn, wr *wsWriter, ns string) {
	for {
		_, data, err := clientConn.Read(ctx)
		if err != nil {
			return
		}
		req, err := wire.DecodeRequestBuffer(data)
		if err != nil || req.ID == 0 || req.Params.Namespace != ns {
			return
		}
		if !allowReadOnly(req) {
			b, berr := wsBody(req.ID, wire.Result{}, syscall.EROFS)
			if berr != nil || wr.send(ctx, b) != nil {
				return
			}
			continue
		}
		if err := upConn.Write(ctx, websocket.MessageBinary, data); err != nil {
			return
		}
	}
}

func (rt *router) serveRaw(w http.ResponseWriter, r *http.Request) {
	ns := r.PathValue("ns")
	if err := wire.CheckNS(ns); err != nil {
		http.Error(w, "bad namespace", http.StatusBadRequest)
		return
	}
	if r.Header.Get("Upgrade") != wire.RawProtocol {
		http.Error(w, "upgrade", http.StatusBadRequest)
		return
	}
	b, cid, ok := rt.resolveRawBackend(w, r)
	if !ok {
		return
	}
	upConn, min, max, err := rt.dialUpstreamRaw(r.Context(), b, ns)
	if err != nil {
		rt.markBackendErr(r.Context(), b)
		http.Error(w, "backend unavailable", http.StatusBadGateway)
		return
	}
	defer upConn.Close()
	if cid != "" {
		rt.pool.markFlowRawPaired(cid)
	}
	clientConn, ok := hijackRouterRaw(w, min, max)
	if !ok {
		return
	}
	defer clientConn.Close()
	rt.raw.add(clientConn)
	defer rt.raw.remove(clientConn)
	proxyRawLoop(clientConn, upConn, max)
}

func (rt *router) resolveRawBackend(w http.ResponseWriter, r *http.Request) (*routerBackend, string, bool) {
	cid := r.Header.Get(routerClientHdr)
	if cid == "" {
		if len(rt.pool.backends) == 1 {
			return rt.pool.backends[0], "", true
		}
		http.Error(w, "raw upgrade requires Fsr-Client", http.StatusNotImplemented)
		return nil, "", false
	}
	if !clientSigned(rt.cfg.backendToken, cid) {
		http.Error(w, "bad client", http.StatusBadRequest)
		return nil, "", false
	}
	b, ok := rt.pool.matchFlow(cid)
	if !ok {
		http.Error(w, "flow expired or unknown", http.StatusConflict)
		return nil, "", false
	}
	return b, cid, true
}

func (rt *router) dialUpstreamRaw(ctx context.Context, b *routerBackend, ns string) (net.Conn, int, int, error) {
	conn, err := rt.dialBackendSocket(ctx, b.url)
	if err != nil {
		return nil, 0, 0, err
	}
	min, max, err := rt.handshakeUpstreamRaw(ctx, conn, b.url, ns)
	if err != nil {
		conn.Close()
		return nil, 0, 0, err
	}
	return conn, min, max, nil
}

func (rt *router) dialBackendSocket(ctx context.Context, u *url.URL) (net.Conn, error) {
	d := &net.Dialer{Timeout: rt.cfg.backendTimeout}
	addr := dialHostPort(u)
	if u.Scheme == "https" {
		td := &tls.Dialer{
			NetDialer: d,
			Config:    &tls.Config{ServerName: u.Hostname()},
		}
		return td.DialContext(ctx, "tcp", addr)
	}
	return d.DialContext(ctx, "tcp", addr)
}

func (rt *router) handshakeUpstreamRaw(ctx context.Context, conn net.Conn, u *url.URL, ns string) (int, int, error) {
	target := joinBackendURL(u, "/raw/"+url.PathEscape(ns))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return 0, 0, err
	}
	req.Header.Set(wire.TokenHeader, wire.TokenScheme+" "+rt.cfg.backendToken)
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", wire.RawProtocol)
	if err := conn.SetDeadline(time.Now().Add(rt.cfg.backendTimeout)); err != nil {
		return 0, 0, err
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Unix(1, 0)) })
	defer stop()
	if err := req.Write(conn); err != nil {
		return 0, 0, err
	}
	min, max, err := readUpstreamRawSwitch(conn)
	if err != nil {
		return 0, 0, err
	}
	if !stop() || ctx.Err() != nil {
		return 0, 0, ctx.Err()
	}
	if err := conn.SetDeadline(time.Time{}); err != nil {
		return 0, 0, err
	}
	return min, max, nil
}

func dialHostPort(u *url.URL) string {
	if u.Port() != "" {
		return u.Host
	}
	if u.Scheme == "https" {
		return net.JoinHostPort(u.Hostname(), "443")
	}
	return net.JoinHostPort(u.Hostname(), "80")
}

func readUpstreamRawSwitch(c net.Conn) (int, int, error) {
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		return 0, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusSwitchingProtocols || br.Buffered() != 0 {
		return 0, 0, fmt.Errorf("raw upgrade status %d", resp.StatusCode)
	}
	var min, max int
	if _, err := fmt.Sscan(resp.Header.Get("Fsr-Raw-Min"), &min); err != nil || min <= 0 {
		return 0, 0, fmt.Errorf("bad Fsr-Raw-Min")
	}
	if _, err := fmt.Sscan(resp.Header.Get("Fsr-Raw-Max"), &max); err != nil || max <= 0 {
		return 0, 0, fmt.Errorf("bad Fsr-Raw-Max")
	}
	return min, max, nil
}

func hijackRouterRaw(w http.ResponseWriter, min, max int) (net.Conn, bool) {
	hj, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return nil, false
	}
	conn, brw, err := hj.Hijack()
	if err != nil {
		return nil, false
	}
	if brw.Reader.Buffered() != 0 || conn.SetDeadline(time.Time{}) != nil {
		conn.Close()
		return nil, false
	}
	_, err = fmt.Fprintf(conn, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: %s\r\nFsr-Raw-Min: %d\r\nFsr-Raw-Max: %d\r\n\r\n",
		wire.RawProtocol, min, max)
	if err != nil {
		conn.Close()
		return nil, false
	}
	return conn, true
}

func proxyRawLoop(clientConn, upConn net.Conn, max int) {
	var reqBuf [wire.RawReqLen]byte
	var repBuf [wire.RawRepLen]byte
	for {
		if _, err := io.ReadFull(clientConn, reqBuf[:]); err != nil {
			return
		}
		req, err := wire.ParseRawRequest(reqBuf[:])
		if err != nil || int(req.Length) > max {
			return
		}
		if req.Op == wire.RawWrite {
			if !rejectRawWrite(clientConn, req.Length, repBuf[:]) {
				return
			}
			continue
		}
		if !forwardRawRead(clientConn, upConn, reqBuf[:], repBuf[:]) {
			return
		}
	}
}

func rejectRawWrite(clientConn net.Conn, length uint32, repBuf []byte) bool {
	if _, err := io.CopyN(io.Discard, clientConn, int64(length)); err != nil {
		return false
	}
	if err := wire.PutRawReply(repBuf, wire.RawReply{
		Errno: wire.ErrnoToWire(syscall.EROFS),
	}); err != nil {
		return false
	}
	_, err := clientConn.Write(repBuf)
	return err == nil
}

func forwardRawRead(clientConn, upConn net.Conn, reqBuf, repBuf []byte) bool {
	if _, err := upConn.Write(reqBuf); err != nil {
		return false
	}
	if _, err := io.ReadFull(upConn, repBuf); err != nil {
		return false
	}
	rep, err := wire.ParseRawReply(repBuf)
	if err != nil {
		return false
	}
	if _, err := clientConn.Write(repBuf); err != nil {
		return false
	}
	if rep.Length == 0 {
		return true
	}
	_, err = io.CopyN(clientConn, upConn, int64(rep.Length))
	return err == nil
}
