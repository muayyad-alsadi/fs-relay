package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"fs-relay/internal/client"
	"fs-relay/internal/wire"

	"github.com/hanwen/go-fuse/v2/fs"
)

var errUsage = errors.New("usage")

func main() {
	if err := run(); err != nil {
		if errors.Is(err, errUsage) {
			os.Exit(2)
		}
		fmt.Fprintf(os.Stderr, "fs-relay-bind: %v\n", err)
		os.Exit(1)
	}
}

// bindFlags holds the command line of fs-relay-bind.
type bindFlags struct {
	url, ns, token, tokenFile              string
	post, useWS, allowOther, useRaw, debug bool
	forceExisting, showVersion, doUpdate   bool
}

func newBindFlags() (*flag.FlagSet, *bindFlags) {
	flags := flag.NewFlagSet("fs-relay-bind", flag.ContinueOnError)
	f := &bindFlags{}
	flags.StringVar(&f.url, "url", "http://127.0.0.1:8080", "fs-relay base URL")
	flags.StringVar(&f.ns, "ns", "default", "namespace")
	flags.BoolVar(&f.post, "post", false, "send each operation as its own POST")
	flags.BoolVar(&f.useWS, "ws", false, "one connection for the mount (the default)")
	flags.BoolVar(&f.allowOther, "allow-other", false, "allow other users to access the mount")
	flags.BoolVar(&f.useRaw, "raw", true, "carry large reads and writes on a separate connection")
	flags.BoolVar(&f.debug, "debug", false, "enable FUSE debug logging")
	flags.BoolVar(&f.forceExisting, "force-existing-mnt", false, "mount over a non-empty directory")
	flags.StringVar(&f.token, "token", "", "secret printed by fs-relay")
	flags.StringVar(&f.tokenFile, "token-file", "", "read the secret from this file (mode 600)")
	flags.BoolVar(&f.showVersion, "version", false, "print the version and exit")
	flags.BoolVar(&f.doUpdate, "update", false, "upgrade fs-relay and fs-relay-bind to the latest release")
	flags.SetOutput(os.Stderr)
	flags.Usage = func() {}
	return flags, f
}

func run() error {
	flags, f := newBindFlags()
	if err := flags.Parse(os.Args[1:]); err != nil {
		return parseError(flags, err)
	}
	if done, err := dispatchBindCLI(flags, f.showVersion, f.doUpdate); done || err != nil {
		return err
	}
	mnt, err := checkMountArgs(flags, f)
	if err != nil {
		return err
	}
	tk, err := tokenFromFlags(setFlags(flags), f.token, f.tokenFile)
	if err != nil {
		return err
	}
	return mountAndWait(mnt, f, normalizeURL(f.url), tk)
}

// parseError prints the usage for a bad command line. -help is not an error.
func parseError(flags *flag.FlagSet, err error) error {
	if errors.Is(err, flag.ErrHelp) {
		fmt.Print(usageText(flags))
		return nil
	}
	fmt.Fprint(os.Stderr, usageText(flags))
	return errUsage
}

// checkMountArgs validates the mountpoint, the transport flags and the
// namespace, and returns the mountpoint.
func checkMountArgs(flags *flag.FlagSet, f *bindFlags) (string, error) {
	mnt, bad, err := mountArg(flags)
	if err != nil {
		if bad != "" {
			fmt.Fprintf(os.Stderr, "flags must come before the mountpoint: %s\n", bad)
		}
		fmt.Fprint(os.Stderr, usageText(flags))
		return "", err
	}
	if f.post && f.useWS {
		return "", fmt.Errorf("pass -post or -ws, not both")
	}
	if err := checkMountpoint(mnt, f.forceExisting); err != nil {
		return "", err
	}
	if err := wire.CheckNS(f.ns); err != nil {
		return "", fmt.Errorf("namespace: %w", err)
	}
	return mnt, nil
}

// setFlags returns the names of the flags given on the command line.
func setFlags(flags *flag.FlagSet) map[string]bool {
	set := map[string]bool{}
	flags.Visit(func(f *flag.Flag) { set[f.Name] = true })
	return set
}

// tokenFromFlags requires exactly one of -token and -token-file, with a
// value, and returns the secret.
func tokenFromFlags(set map[string]bool, token, tokenFile string) (string, error) {
	switch {
	case set["token"] && set["token-file"]:
		return "", fmt.Errorf("pass -token or -token-file, not both")
	case set["token"] && token == "":
		return "", fmt.Errorf("pass a value for -token, or use -token-file")
	case set["token-file"] && tokenFile == "":
		return "", fmt.Errorf("pass a path for -token-file")
	case !set["token"] && !set["token-file"]:
		return "", fmt.Errorf("pass -token or -token-file")
	}
	return resolveToken(token, tokenFile)
}

// transport returns how the mount talks to the server, and its name for the log.
func transport(post bool) (func(string, string, string) (caller, <-chan wire.Change, func(), error), string) {
	if post {
		return openHTTP, "HTTP POST"
	}
	return openSocket, "websocket"
}

// mountAndWait connects, mounts, and serves until the mount ends or a
// signal arrives.
func mountAndWait(mnt string, f *bindFlags, base, tk string) error {
	open, mode := transport(f.post)
	if err := preflight(); err != nil {
		return err
	}
	c, events, stop, err := open(base, f.ns, tk)
	if err != nil {
		return err
	}
	defer stop()
	k := newKernel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go k.loop(ctx, events)
	root := newRoot(c, k)
	defer attachRaw(root, base, f.ns, tk, c, f.useRaw)()
	server, err := fs.Mount(mnt, root, mountOptions(f.allowOther, f.debug, f.ns))
	if err != nil {
		return mountError(err)
	}
	afterMount(server)
	log.Printf("fs-relay-bind: mounted on %s, namespace %s, %s, %s", mnt, f.ns, mode, base)
	sigc := make(chan os.Signal, 2)
	signal.Notify(sigc, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigc)
	return waitMount(mnt, server, lazyUnmount, sigc, 2*time.Second)
}

func callerClientID(c caller) string {
	if ider, ok := c.(interface{ ID() string }); ok {
		return ider.ID()
	}
	return ""
}

func attachRaw(root *node, url, ns, token string, c caller, on bool) func() {
	if !on {
		return func() {}
	}
	raw, err := client.DialRawWithClient(context.Background(), url, ns, token, callerClientID(c))
	if client.Refused(err) {
		log.Fatalf("fs-relay-bind: %v", err)
	}
	if err != nil {
		log.Printf("fs-relay-bind: large transfers remain on the main connection: %v", err)
		return func() {}
	}
	if hook, ok := c.(interface{ SetOnSession(func(string)) }); ok {
		hook.SetOnSession(raw.ResetClient)
	}
	root.r = raw
	root.rawMin = raw.Min()
	root.spliceMax = spliceCeiling()
	return func() { _ = raw.Close() }
}

func mountOptions(allowOther, debug bool, ns string) *fs.Options {
	attr := time.Second
	neg := 500 * time.Millisecond
	opts := &fs.Options{
		AttrTimeout:     &attr,
		EntryTimeout:    &attr,
		NegativeTimeout: &neg,
		UID:             uint32(os.Getuid()),
		GID:             uint32(os.Getgid()),
	}
	opts.AllowOther = allowOther
	opts.Debug = debug
	opts.FsName = "fs-relay"
	opts.Name = "fs-relay"
	opts.DisableXAttrs = true
	opts.EnableLocks = true
	opts.MaxWrite = wire.MaxWrite
	opts.RootStableAttr = &fs.StableAttr{Ino: 1, Mode: syscall.S_IFDIR}
	platformOptions(opts, ns)
	return opts
}

func openHTTP(url, ns, token string) (caller, <-chan wire.Change, func(), error) {
	c := &client.Client{URL: url, NS: ns, Token: token}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		if err := c.Listen(ctx); err != nil {
			log.Fatalf("fs-relay-bind: %v", err)
		}
	}()
	return c, c.Events(), func() { cancel() }, nil
}

func openSocket(url, ns, token string) (caller, <-chan wire.Change, func(), error) {
	sock, err := client.Dial(context.Background(), url, ns, token)
	if err != nil {
		return nil, nil, nil, err
	}
	go watchSocketRefusal(sock, func(err error) {
		log.Fatalf("fs-relay-bind: %v", err)
	})
	return sock, sock.Events(), func() { _ = sock.Close() }, nil
}

func watchSocketRefusal(sock *client.Socket, onFatal func(error)) {
	<-sock.Done()
	if err := sock.Err(); errors.Is(err, client.ErrRefused) {
		onFatal(err)
	}
}
