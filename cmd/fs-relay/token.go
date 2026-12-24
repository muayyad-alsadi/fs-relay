package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"syscall"

	"fs-relay/internal/wire"
)

func chooseToken(given, file string) (string, error) {
	if given != "" && file != "" {
		return "", fmt.Errorf("pass -token or -token-file, not both")
	}
	if file != "" {
		return readTokenFile(file)
	}
	if given == "" {
		return printToken("token")
	}
	if err := wire.CheckToken(given); err != nil {
		return "", err
	}
	return given, nil
}

// printToken makes a token and shows it once, on standard error.
func printToken(name string) (string, error) {
	token, err := newToken()
	if err != nil {
		return "", err
	}
	fmt.Fprintf(os.Stderr, "fs-relay: %s %s\n", name, token)
	return token, nil
}

// tokenFlags is the pair -name and -name-file.
type tokenFlags struct {
	set         *flag.FlagSet
	name        string
	value, file *string
}

func newTokenFlags(set *flag.FlagSet, name, what string) tokenFlags {
	return tokenFlags{
		set:   set,
		name:  name,
		value: set.String(name, "", what+"; printed when omitted"),
		file:  set.String(name+"-file", "", "read the "+what+" from this file (mode 600)"),
	}
}

// passed reports whether the command line has the value and the file flag.
func (tf tokenFlags) passed() (value, file bool) {
	tf.set.Visit(func(f *flag.Flag) {
		value = value || f.Name == tf.name
		file = file || f.Name == tf.name+"-file"
	})
	return value, file
}

// token reads the pair, or makes a token when neither flag was passed.
func (tf tokenFlags) token() (string, error) {
	value, file := tf.passed()
	if err := checkTokenPair(value, file, *tf.value, *tf.file, "-"+tf.name, "-"+tf.name+"-file"); err != nil {
		return "", err
	}
	if !value && !file {
		return printToken(strings.ReplaceAll(tf.name, "-", " "))
	}
	return loadExplicitToken(*tf.value, *tf.file)
}

// hubFromFlags reads both tokens. The admin token stays empty with noUI.
func hubFromFlags(mount, admin tokenFlags, noUI bool) (*hub, error) {
	if value, file := admin.passed(); noUI && (value || file) {
		return nil, fmt.Errorf("-no-ui turns off the admin page; leave out -admin-token and -admin-token-file")
	}
	token, err := mount.token()
	if err != nil {
		return nil, err
	}
	h := newHub(token)
	if noUI {
		return h, nil
	}
	h.adminToken, err = admin.token()
	if err != nil {
		return nil, fmt.Errorf("admin token: %w", err)
	}
	if h.adminToken == token {
		return nil, fmt.Errorf("the admin token must differ from the mount token")
	}
	return h, nil
}

// readTokenFile reads a secret from a regular file only its user can read.
// The mode check is the point: a token in argv is visible in ps, while a
// mode-600 file is not.
func readTokenFile(path string) (string, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", fmt.Errorf("token file %s: %w", path, err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", fmt.Errorf("token file %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("token file %s is not a regular file", path)
	}
	if info.Mode().Perm()&0o077 != 0 {
		return "", fmt.Errorf("token file %s is readable by other users; chmod 600 %s", path, path)
	}
	b, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil {
		return "", fmt.Errorf("token file %s: %w", path, err)
	}
	if len(b) > 4096 {
		return "", fmt.Errorf("token file %s is too large", path)
	}
	token := strings.TrimSpace(string(b))
	if token == "" {
		return "", fmt.Errorf("token file %s is empty", path)
	}
	if err := wire.CheckToken(token); err != nil {
		return "", fmt.Errorf("token file %s: %w", path, err)
	}
	return token, nil
}

// newToken is HMAC-SHA256(key=UUIDv7, msg=pid), as hex.
func newToken() (string, error) {
	key, err := newID()
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte(strconv.Itoa(os.Getpid())))
	return hex.EncodeToString(mac.Sum(nil)), nil
}

func withToken(token string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			next.ServeHTTP(w, r)
			return
		}
		got, ok := bearer(r.Header.Get(wire.TokenHeader))
		if !ok {
			rejectToken(w, r, "missing token")
			return
		}
		if !hmac.Equal([]byte(got), []byte(token)) {
			rejectToken(w, r, "wrong token")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func bearer(v string) (string, bool) {
	rest, ok := strings.CutPrefix(v, wire.TokenScheme+" ")
	if !ok || rest == "" {
		return "", false
	}
	return rest, true
}

func rejectToken(w http.ResponseWriter, r *http.Request, why string) {
	log.Printf("fs-relay: %s from %s", why, clientIP(r))
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("WWW-Authenticate", wire.TokenScheme)
	w.WriteHeader(http.StatusUnauthorized)
	_ = json.NewEncoder(w).Encode(struct {
		Error wire.Error `json:"error"`
	}{Error: wire.Error{Code: http.StatusUnauthorized, Message: why}})
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
