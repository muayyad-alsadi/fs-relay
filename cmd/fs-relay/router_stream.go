package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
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

func (rt *router) serveRouterJoin(w http.ResponseWriter, r *http.Request, ns string, body []byte) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	ckey := clientIP(r)
	if err := rt.pool.reserveHalfFlow(ckey); err != nil {
		http.Error(w, err.Error(), http.StatusTooManyRequests)
		return
	}
	b := rt.pool.pick()
	if b == nil {
		rt.pool.endFlow("", ckey)
		http.Error(w, "no healthy backends", http.StatusBadGateway)
		return
	}
	resp, err := rt.openUpstreamJoin(r.Context(), b, ns, body)
	if err != nil {
		rt.pool.markDown(b)
		rt.pool.endFlow("", ckey)
		http.Error(w, "backend unavailable", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		rt.pool.endFlow("", ckey)
		copyHTTPResponse(w, resp)
		return
	}
	rt.pumpJoinStream(w, flusher, resp.Body, b, ckey)
}

func (rt *router) openUpstreamJoin(ctx context.Context, b *routerBackend, ns string, body []byte) (*http.Response, error) {
	req, err := rt.newBackendFSRequest(ctx, b, ns, body)
	if err != nil {
		return nil, err
	}
	tr := rt.transport.Clone()
	tr.ResponseHeaderTimeout = 0
	return (&http.Client{Transport: tr}).Do(req)
}

func (rt *router) pumpJoinStream(w http.ResponseWriter, flusher http.Flusher, body io.Reader, b *routerBackend, ckey string) {
	w.Header().Set("Content-Type", wire.ContentType)
	w.WriteHeader(http.StatusOK)
	var signedID string
	defer func() { rt.pool.endFlow(signedID, ckey) }()
	for {
		frame, err := wire.ReadFrame(body)
		if err != nil {
			return
		}
		if signedID == "" {
			if p, perr := wire.DecodePub(frame); perr == nil && p.Client != "" {
				signedID = p.Client
				rt.pool.bindHalfFlow(signedID, ckey, b)
			}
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
	ckey := clientIP(r)
	if err := rt.pool.reserveHalfFlow(ckey); err != nil {
		http.Error(w, err.Error(), http.StatusTooManyRequests)
		return
	}
	b := rt.pool.pick()
	if b == nil {
		rt.pool.endFlow("", ckey)
		http.Error(w, "no healthy backends", http.StatusBadGateway)
		return
	}
	upConn, hello, signedID, status, err := rt.dialUpstreamWS(r.Context(), b, ns)
	if err != nil {
		if status == 0 {
			rt.pool.markDown(b)
			status = http.StatusBadGateway
		}
		rt.pool.endFlow("", ckey)
		http.Error(w, err.Error(), status)
		return
	}
	defer upConn.Close(websocket.StatusNormalClosure, "")
	if signedID != "" {
		rt.pool.bindHalfFlow(signedID, ckey, b)
		defer rt.pool.endFlow(signedID, ckey)
	} else {
		rt.pool.endFlow("", ckey)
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

func (rt *router) dialUpstreamWS(ctx context.Context, b *routerBackend, ns string) (*websocket.Conn, []byte, string, int, error) {
	upURL := wsBackendURL(b.url, ns)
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

func wsBackendURL(base *url.URL, ns string) string {
	u := *base
	if u.Scheme == "https" {
		u.Scheme = "wss"
	} else {
		u.Scheme = "ws"
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/ws/" + url.PathEscape(ns)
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
	b, ok := rt.resolveRawBackend(w, r)
	if !ok {
		return
	}
	upConn, min, max, err := rt.dialUpstreamRaw(r.Context(), b, ns)
	if err != nil {
		rt.pool.markDown(b)
		http.Error(w, "backend unavailable", http.StatusBadGateway)
		return
	}
	defer upConn.Close()
	clientConn, ok := hijackRouterRaw(w, min, max)
	if !ok {
		return
	}
	defer clientConn.Close()
	rt.raw.add(clientConn)
	defer rt.raw.remove(clientConn)
	proxyRawLoop(clientConn, upConn)
}

func (rt *router) resolveRawBackend(w http.ResponseWriter, r *http.Request) (*routerBackend, bool) {
	cid := r.Header.Get(routerClientHdr)
	if cid == "" {
		if len(rt.pool.backends) == 1 {
			return rt.pool.backends[0], true
		}
		http.Error(w, "raw upgrade requires Fsr-Client", http.StatusNotImplemented)
		return nil, false
	}
	if !clientSigned(rt.cfg.backendToken, cid) {
		http.Error(w, "bad client", http.StatusBadRequest)
		return nil, false
	}
	b, ok := rt.pool.matchFlow(cid)
	if !ok {
		http.Error(w, "flow expired or unknown", http.StatusConflict)
		return nil, false
	}
	return b, true
}

func (rt *router) dialUpstreamRaw(ctx context.Context, b *routerBackend, ns string) (net.Conn, int, int, error) {
	target := joinBackendURL(b.url, "/raw/"+url.PathEscape(ns))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, 0, 0, err
	}
	req.Header.Set(wire.TokenHeader, wire.TokenScheme+" "+rt.cfg.backendToken)
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", wire.RawProtocol)
	d := net.Dialer{Timeout: rt.cfg.backendTimeout}
	conn, err := d.DialContext(ctx, "tcp", dialHostPort(b.url))
	if err != nil {
		return nil, 0, 0, err
	}
	if err := req.Write(conn); err != nil {
		conn.Close()
		return nil, 0, 0, err
	}
	min, max, err := readUpstreamRawSwitch(conn)
	if err != nil {
		conn.Close()
		return nil, 0, 0, err
	}
	return conn, min, max, nil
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

func proxyRawLoop(clientConn, upConn net.Conn) {
	var reqBuf [wire.RawReqLen]byte
	var repBuf [wire.RawRepLen]byte
	for {
		if _, err := io.ReadFull(clientConn, reqBuf[:]); err != nil {
			return
		}
		req, err := wire.ParseRawRequest(reqBuf[:])
		if err != nil {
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
