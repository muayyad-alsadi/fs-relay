package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"fs-relay/internal/local"
)

var errUsage = errors.New("usage")

// main runs the fs-relay command and exits with a status code on error.
func main() {
	if done, err := dispatchCLI(os.Args[1:]); done {
		if err != nil {
			if errors.Is(err, errUsage) {
				os.Exit(2)
			}
			fmt.Fprintf(os.Stderr, "fs-relay: %v\n", err)
			os.Exit(1)
		}
		return
	}
	checkDone := startBackgroundCheck(os.Args[1:])
	if err := run(); err != nil {
		if errors.Is(err, errUsage) {
			os.Exit(2)
		}
		fmt.Fprintf(os.Stderr, "fs-relay: %v\n", err)
		os.Exit(1)
	}
	<-checkDone
}

// run parses command-line flags, prepares the data directory, and serves HTTP.
func run() error {
	flags := flag.NewFlagSet("fs-relay", flag.ContinueOnError)
	listen := flags.String("listen", "127.0.0.1:8080", "address to listen on")
	data := flags.String("data", "data", "directory that holds one folder per namespace")
	mountFlags := newTokenFlags(flags, "token", "shared secret")
	adminFlags := newTokenFlags(flags, "admin-token", "secret for the admin page")
	noUI := flags.Bool("no-ui", false, "turn off the admin page at /ui/")
	forceMulti := flags.Bool("force-multi-serve", false, "serve a data directory that another fs-relay is already using")
	showVersion := flags.Bool("version", false, "print the version and exit")
	flags.SetOutput(os.Stderr)
	flags.Usage = func() {}
	if err := flags.Parse(os.Args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Print(usageText(flags))
			return nil
		}
		fmt.Fprint(os.Stderr, usageText(flags))
		return errUsage
	}
	if *showVersion {
		fmt.Println(versionLine("fs-relay"))
		return nil
	}
	if err := checkNoArgs(flags.Args()); err != nil {
		fmt.Fprintf(os.Stderr, "%v\n\n%s", err, usageText(flags))
		return errUsage
	}

	hub, err := hubFromFlags(mountFlags, adminFlags, *noUI)
	if err != nil {
		return err
	}
	tree := local.New(*data)
	defer tree.Close()
	if err := tree.Prepare(); err != nil {
		return err
	}
	if !*forceMulti {
		if err := tree.Lock(); err != nil {
			return err
		}
	}
	abs, err := filepath.Abs(*data)
	if err != nil {
		return fmt.Errorf("data directory: %w", err)
	}
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		return fmt.Errorf("listen %s: %w", *listen, err)
	}
	log.Printf("fs-relay: data %s", abs)
	log.Printf("fs-relay: listening on %s", listenURL(ln.Addr(), defaultRouteIP))
	h, raw := handler(tree, hub)
	srv := &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 5 * time.Second,
	}
	srv.RegisterOnShutdown(raw.closeAll)
	sigc := make(chan os.Signal, 1)
	signal.Notify(sigc, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigc)
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	defer signal.Stop(sigc)
	select {
	case err := <-errc:
		if err == http.ErrServerClosed {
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
