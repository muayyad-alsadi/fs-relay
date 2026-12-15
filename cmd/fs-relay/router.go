package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"fs-relay/internal/wire"
)

const (
	wireAccessWriteOK uint32 = 0x2
	routerClientHdr          = "Fsr-Client"
)

type stringList []string

func (s *stringList) String() string { return strings.Join(*s, ",") }

func (s *stringList) Set(v string) error {
	*s = append(*s, v)
	return nil
}

type routerConfig struct {
	listen         string
	backends       []*url.URL
	clientToken    string
	backendToken   string
	healthCooldown time.Duration
	backendTimeout time.Duration
	halfFlowTTL    time.Duration
}

type router struct {
	cfg       routerConfig
	pool      *routerPool
	transport *http.Transport
	client    *http.Client
	raw       *rawSet
}

func newRouter(cfg routerConfig) *router {
	tr := &http.Transport{
		DialContext:           (&net.Dialer{Timeout: cfg.backendTimeout}).DialContext,
		TLSHandshakeTimeout:   cfg.backendTimeout,
		ResponseHeaderTimeout: cfg.backendTimeout,
		MaxIdleConns:          128,
		MaxIdleConnsPerHost:   32,
		IdleConnTimeout:       60 * time.Second,
	}
	return &router{
		cfg:       cfg,
		pool:      newRouterPool(cfg.backends, cfg.healthCooldown, cfg.halfFlowTTL),
		transport: tr,
		client:    &http.Client{Transport: tr},
		raw:       newRawSet(),
	}
}

func (rt *router) handler() http.Handler {
	protected := http.NewServeMux()
	protected.HandleFunc("GET /http/{ns}/{path...}", rt.serveHTTP)
	protected.HandleFunc("POST /fs/{ns}", rt.serveFS)
	protected.HandleFunc("GET /ws/{ns}", rt.serveWS)
	protected.HandleFunc("GET /raw/{ns}", rt.serveRaw)

	outer := http.NewServeMux()
	outer.HandleFunc("GET /{$}", serveRouterRoot)
	outer.HandleFunc("GET /healthz", rt.serveHealthz)
	outer.Handle("/", withToken(rt.cfg.clientToken, protected))
	return outer
}

func serveRouterRoot(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = io.WriteString(w, "fs-relay router (read-only)\n")
}

func (rt *router) serveHealthz(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	if !rt.pool.anyHealthy() {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = io.WriteString(w, "no healthy backends\n")
		return
	}
	_, _ = io.WriteString(w, "ok\n")
}

func allowReadOnly(req wire.Request) bool {
	switch req.Method {
	case wire.Lookup, wire.Resolve, wire.Getattr, wire.Statfs,
		wire.Read, wire.Reads, wire.Readdirs, wire.Flush, wire.Release,
		wire.Opendir, wire.Readdir, wire.Releasedir, wire.Readlink,
		wire.Join, wire.Getlk:
		return true
	case wire.Open:
		const mutFlags = wire.OpenAccMode | wire.OpenCreate | wire.OpenTrunc | wire.OpenAppend
		return req.Params.Flags&mutFlags == 0
	case wire.Access:
		return req.Params.Mask&wireAccessWriteOK == 0
	default:
		return false
	}
}

func (rt *router) markBackendErr(ctx context.Context, b *routerBackend) {
	if ctx.Err() != nil {
		return
	}
	rt.pool.markDown(b)
}

func (rt *router) serveHTTP(w http.ResponseWriter, r *http.Request) {
	cands := rt.pool.candidates()
	for _, b := range cands {
		resp, err := rt.doHTTPBackend(r, b)
		if err != nil {
			if r.Context().Err() != nil {
				return
			}
			rt.pool.markDown(b)
			continue
		}
		copyHTTPResponse(w, resp)
		return
	}
	http.Error(w, "no healthy backends", http.StatusBadGateway)
}

func (rt *router) doHTTPBackend(r *http.Request, b *routerBackend) (*http.Response, error) {
	target := joinBackendURL(b.url, r.URL.RequestURI())
	req, err := http.NewRequestWithContext(r.Context(), r.Method, target, nil)
	if err != nil {
		return nil, err
	}
	copyRequestHeaders(req.Header, r.Header)
	req.Header.Set(wire.TokenHeader, wire.TokenScheme+" "+rt.cfg.backendToken)
	b.inflight.Add(1)
	resp, err := rt.client.Do(req)
	b.inflight.Add(-1)
	return resp, err
}

func copyRequestHeaders(dst, src http.Header) {
	for _, k := range []string{"Range", "If-None-Match", "If-Modified-Since", "If-Range", "If-Match"} {
		if v := src.Get(k); v != "" {
			dst.Set(k, v)
		}
	}
}

func copyHTTPResponse(w http.ResponseWriter, resp *http.Response) {
	defer resp.Body.Close()
	for k, vals := range resp.Header {
		for _, v := range vals {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

func (rt *router) serveFS(w http.ResponseWriter, r *http.Request) {
	ns := r.PathValue("ns")
	if err := wire.CheckNS(ns); err != nil {
		http.Error(w, "bad namespace", http.StatusBadRequest)
		return
	}
	if !flatbufferType(r.Header.Get("Content-Type")) {
		http.Error(w, "content type", http.StatusBadRequest)
		return
	}
	body, req, ok := readRouterFSRequest(w, r, ns)
	if !ok {
		return
	}
	if !allowReadOnly(req) {
		writeCall(w, wire.Result{}, syscall.EROFS)
		return
	}
	if req.Method == wire.Join {
		rt.serveRouterJoin(w, r, ns, body)
		return
	}
	b := rt.pool.pickForClient(req.Params.Client)
	if b == nil {
		http.Error(w, "no healthy backends", http.StatusBadGateway)
		return
	}
	rt.forwardFS(w, r, b, ns, body)
}

func readRouterFSRequest(w http.ResponseWriter, r *http.Request, ns string) ([]byte, wire.Request, bool) {
	limited := http.MaxBytesReader(w, r.Body, wire.MaxBody)
	body, err := io.ReadAll(limited)
	if err != nil {
		http.Error(w, "bad body", http.StatusBadRequest)
		return nil, wire.Request{}, false
	}
	req, err := wire.DecodeRequestBuffer(body)
	if err != nil || req.Params.Namespace != ns {
		http.Error(w, "bad body", http.StatusBadRequest)
		return nil, wire.Request{}, false
	}
	return body, req, true
}

func (rt *router) newBackendFSRequest(ctx context.Context, b *routerBackend, ns string, body []byte) (*http.Request, error) {
	target := joinBackendURL(b.url, "/fs/"+url.PathEscape(ns))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", wire.ContentType)
	req.Header.Set(wire.TokenHeader, wire.TokenScheme+" "+rt.cfg.backendToken)
	return req, nil
}

func (rt *router) forwardFS(w http.ResponseWriter, r *http.Request, b *routerBackend, ns string, body []byte) {
	req, err := rt.newBackendFSRequest(r.Context(), b, ns, body)
	if err != nil {
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	resp, err := rt.client.Do(req)
	if err != nil {
		rt.markBackendErr(r.Context(), b)
		http.Error(w, "backend unavailable", http.StatusBadGateway)
		return
	}
	copyHTTPResponse(w, resp)
}

func joinBackendURL(base *url.URL, suffix string) string {
	return strings.TrimRight(base.String(), "/") + suffix
}

func runRouter(args []string) error {
	cfg, helpText, err := parseRouterFlags(args)
	if err != nil {
		if errors.Is(err, errUsage) {
			fmt.Fprint(os.Stderr, helpText)
			return errUsage
		}
		return err
	}
	if helpText != "" {
		fmt.Print(helpText)
		return nil
	}
	ln, err := net.Listen("tcp", cfg.listen)
	if err != nil {
		return fmt.Errorf("listen %s: %w", cfg.listen, err)
	}
	log.Printf("fs-relay router: listening on %s (%d backends)", listenURL(ln.Addr(), defaultRouteIP), len(cfg.backends))
	rt := newRouter(cfg)
	srv := &http.Server{
		Handler:           rt.handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	srv.RegisterOnShutdown(rt.raw.closeAll)
	return serveUntilSignal(srv, ln)
}

func serveUntilSignal(srv *http.Server, ln net.Listener) error {
	sigc := make(chan os.Signal, 1)
	signal.Notify(sigc, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigc)
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	select {
	case err := <-errc:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-sigc:
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		shut := srv.Shutdown(ctx)
		<-errc
		return shut
	}
}

func formatRouterHelp(fs *flag.FlagSet) string {
	var buf bytes.Buffer
	fmt.Fprintln(&buf, "fs-relay router distributes read-only traffic across fs-relay backends.")
	fmt.Fprintln(&buf, "\nUsage:\n  fs-relay router -backend <url> [-backend <url> ...] -token <secret> [flags]\n\nFlags:")
	fs.SetOutput(&buf)
	fs.PrintDefaults()
	fs.SetOutput(os.Stderr)
	return buf.String()
}

func parseRouterFlags(args []string) (routerConfig, string, error) {
	fs := flag.NewFlagSet("fs-relay router", flag.ContinueOnError)
	listen := fs.String("listen", "127.0.0.1:8080", "address to listen on")
	var rawBackends stringList
	fs.Var(&rawBackends, "backend", "backend fs-relay URL (repeatable)")
	given := fs.String("token", "", "shared secret for clients")
	file := fs.String("token-file", "", "read client secret from this file (mode 600)")
	bgiven := fs.String("backend-token", "", "shared secret for backends (defaults to client token)")
	bfile := fs.String("backend-token-file", "", "read backend secret from this file (mode 600)")
	cooldown := fs.Duration("health-cooldown", 5*time.Second, "cooldown before retrying a failed backend")
	timeout := fs.Duration("backend-timeout", 10*time.Second, "dial and response header timeout for backends")
	halfTTL := fs.Duration("half-flow-ttl", 5*time.Second, "continuation window for multi-step flows")
	fs.SetOutput(os.Stderr)
	fs.Usage = func() {}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return routerConfig{}, formatRouterHelp(fs), nil
		}
		return routerConfig{}, formatRouterHelp(fs), errUsage
	}
	if err := checkNoArgs(fs.Args()); err != nil {
		return routerConfig{}, fmt.Sprintf("%v\n\n%s", err, formatRouterHelp(fs)), errUsage
	}
	backends, err := parseBackendURLs(rawBackends)
	if err != nil {
		return routerConfig{}, "", err
	}
	if *cooldown <= 0 || *timeout <= 0 || *halfTTL <= 0 {
		return routerConfig{}, "", fmt.Errorf("durations must be positive")
	}
	clientTok, backendTok, err := resolveRouterTokens(fs, *given, *file, *bgiven, *bfile)
	if err != nil {
		return routerConfig{}, "", err
	}
	return routerConfig{
		listen:         *listen,
		backends:       backends,
		clientToken:    clientTok,
		backendToken:   backendTok,
		healthCooldown: *cooldown,
		backendTimeout: *timeout,
		halfFlowTTL:    *halfTTL,
	}, "", nil
}

func parseBackendURLs(raw []string) ([]*url.URL, error) {
	if len(raw) == 0 {
		return nil, fmt.Errorf("pass at least one -backend URL")
	}
	seen := map[string]struct{}{}
	out := make([]*url.URL, 0, len(raw))
	for _, s := range raw {
		u, err := parseOneBackendURL(s)
		if err != nil {
			return nil, err
		}
		key := u.String()
		if _, dup := seen[key]; dup {
			return nil, fmt.Errorf("duplicate -backend %q", s)
		}
		seen[key] = struct{}{}
		out = append(out, u)
	}
	return out, nil
}

func parseOneBackendURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.ForceQuery || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("invalid -backend URL %q", raw)
	}
	u.Path = strings.TrimRight(u.Path, "/")
	return u, nil
}

func resolveRouterTokens(fs *flag.FlagSet, given, file, bgiven, bfile string) (string, string, error) {
	var tokSet, fileSet, btokSet, bfileSet bool
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "token":
			tokSet = true
		case "token-file":
			fileSet = true
		case "backend-token":
			btokSet = true
		case "backend-token-file":
			bfileSet = true
		}
	})
	if err := checkTokenPair(tokSet, fileSet, given, file, "-token", "-token-file"); err != nil {
		return "", "", err
	}
	if err := checkTokenPair(btokSet, bfileSet, bgiven, bfile, "-backend-token", "-backend-token-file"); err != nil {
		return "", "", err
	}
	hasClient := tokSet || fileSet
	hasBackend := btokSet || bfileSet
	if !hasClient && !hasBackend {
		return "", "", fmt.Errorf("pass -token or -token-file (or -backend-token)")
	}
	clientTok, err := chooseToken(given, file)
	if err != nil {
		return "", "", err
	}
	if !hasBackend {
		return clientTok, clientTok, nil
	}
	backendTok, err := loadExplicitToken(bgiven, bfile)
	if err != nil {
		return "", "", err
	}
	return clientTok, backendTok, nil
}

func checkTokenPair(tokSet, fileSet bool, tok, file, tokFlag, fileFlag string) error {
	if tokSet && fileSet {
		return fmt.Errorf("pass %s or %s, not both", tokFlag, fileFlag)
	}
	if tokSet && tok == "" {
		return fmt.Errorf("pass a value for %s", tokFlag)
	}
	if fileSet && file == "" {
		return fmt.Errorf("pass a path for %s", fileFlag)
	}
	return nil
}

func loadExplicitToken(given, file string) (string, error) {
	if file != "" {
		return readTokenFile(file)
	}
	if err := wire.CheckToken(given); err != nil {
		return "", err
	}
	return given, nil
}
