package wire

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	flatbuffers "github.com/google/flatbuffers/go"
)

func TestGoldenReaddir(t *testing.T) {
	b, err := MarshalRequest(Readdir, Params{Namespace: "mydir", Inode: 1})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(b, []byte("FSR1")) {
		t.Fatal("missing file identifier")
	}
	req, err := DecodeRequest(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	if req.Method != Readdir || req.Params.Namespace != "mydir" || req.Params.Inode != 1 {
		t.Fatalf("decoded %+v", req)
	}
}

func TestResultAndError(t *testing.T) {
	ok, err := MarshalResult(Result{Data: []byte{0x00, 0xff}})
	if err != nil {
		t.Fatal(err)
	}
	res, err := DecodeResponse(ok)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(res.Data, []byte{0x00, 0xff}) {
		t.Fatalf("data %x", res.Data)
	}
	fail, err := MarshalCallError(Error{Code: 2, Message: "no such file or directory"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = DecodeResponse(fail)
	var got *Error
	if !errors.As(err, &got) || got.Code != 2 {
		t.Fatalf("err %#v", err)
	}
}

func TestCallID(t *testing.T) {
	if _, err := MarshalCall(0, Mkdir, Params{Namespace: "demo"}); err == nil {
		t.Fatal("id 0 accepted")
	}
	b, err := MarshalCall(7, Mkdir, Params{Namespace: "demo", Name: "a"})
	if err != nil {
		t.Fatal(err)
	}
	req, err := DecodeRequest(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	if req.ID != 7 || req.Method != Mkdir || req.Params.Name != "a" {
		t.Fatalf("decoded %+v", req)
	}
	rel, err := MarshalRelease("lock-1")
	if err != nil {
		t.Fatal(err)
	}
	rp, err := DecodeReply(rel)
	if err != nil {
		t.Fatal(err)
	}
	if rp.ID != 0 || rp.Release != "lock-1" || rp.Result != nil || rp.Err != nil {
		t.Fatalf("release %+v", rp)
	}
	ok, err := MarshalReply(7, Result{Written: 3})
	if err != nil {
		t.Fatal(err)
	}
	rp, err = DecodeReply(ok)
	if err != nil {
		t.Fatal(err)
	}
	if rp.ID != 7 || rp.Result == nil || rp.Result.Written != 3 {
		t.Fatalf("reply %+v", rp)
	}
}

func TestCheckToken(t *testing.T) {
	ok := []string{"testtoken", "long-enough", "Ab_12-cd", "AAAAAAAA"}
	short := []string{"", "short", "1234567"}
	bad := []string{"bad token", "bad+token", "bad/token", "has=equal", "has.dot.."}
	for _, token := range ok {
		if err := CheckToken(token); err != nil {
			t.Fatalf("%q: %v", token, err)
		}
	}
	for _, token := range short {
		if !errors.Is(CheckToken(token), ErrTokenShort) {
			t.Fatalf("%q: %v", token, CheckToken(token))
		}
	}
	for _, token := range bad {
		if !errors.Is(CheckToken(token), ErrTokenChars) {
			t.Fatalf("%q: %v", token, CheckToken(token))
		}
	}
}

func TestCheckNS(t *testing.T) {
	ok := []string{"a", "mydir", "A_b-1", strings.Repeat("a", MaxNamespace)}
	bad := []string{"", ".", "..", "a/b", "has space", strings.Repeat("a", MaxNamespace+1)}
	if MaxNamespace != 255 {
		t.Fatalf("MaxNamespace = %d, want 255", MaxNamespace)
	}
	for _, ns := range ok {
		if err := CheckNS(ns); err != nil {
			t.Fatalf("len %d: %v", len(ns), err)
		}
	}
	for _, ns := range bad {
		if err := CheckNS(ns); err == nil {
			t.Fatalf("len %d accepted", len(ns))
		}
	}
}

func TestCursorAndNextRoundTrip(t *testing.T) {
	reqBytes, err := MarshalRequest(Readdir, Params{Namespace: "demo", Inode: 2, Cursor: "cur-42"})
	if err != nil {
		t.Fatal(err)
	}
	req, err := DecodeRequest(bytes.NewReader(reqBytes))
	if err != nil {
		t.Fatal(err)
	}
	if req.Method != Readdir || req.Params.Inode != 2 || req.Params.Cursor != "cur-42" {
		t.Fatalf("decoded request %+v", req)
	}
	resBytes, err := MarshalResult(Result{
		Entries: []Dirent{{Name: "x", Attr: Attr{Ino: 9, Mode: 0o100644}}},
		Next:    "cur-43",
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err := DecodeResponse(resBytes)
	if err != nil {
		t.Fatal(err)
	}
	if res.Next != "cur-43" || len(res.Entries) != 1 || res.Entries[0].Name != "x" {
		t.Fatalf("decoded response %+v", res)
	}
}

func TestReaddirsRoundTrip(t *testing.T) {
	res := Result{Listings: []Listing{{
		Inode:   3,
		Entries: []Dirent{{Name: "a", Attr: Attr{Ino: 4, Mode: 0100644, Size: 2}}},
	}}}
	b, err := MarshalResult(res)
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeResponse(b)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Listings) != 1 || got.Listings[0].Inode != 3 || got.Listings[0].Entries[0].Name != "a" || got.Listings[0].Entries[0].Ino != 4 {
		t.Fatalf("listings %+v", got.Listings)
	}
}

func TestCopyFileRangeRoundTrip(t *testing.T) {
	p := Params{Namespace: "demo", Inode: 4, Fh: 0, Offset: 0, Size: 0, FhOut: 9, OffsetOut: 0}
	b, err := MarshalRequest(CopyFileRange, p)
	if err != nil {
		t.Fatal(err)
	}
	req, err := DecodeRequest(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	got := req.Params
	if req.Method != CopyFileRange || got.Inode != 4 || got.Fh != 0 || got.Offset != 0 || got.Size != 0 || got.FhOut != 9 || got.OffsetOut != 0 {
		t.Fatalf("decoded %+v", got)
	}
}

func TestClientAndReleaseRoundTrip(t *testing.T) {
	b, err := MarshalRequest(Join, Params{Namespace: "demo", Client: "01a18f33-1f73-7000-b869-6772b604713a"})
	if err != nil {
		t.Fatal(err)
	}
	req, err := DecodeRequest(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	if req.Params.Client != "01a18f33-1f73-7000-b869-6772b604713a" {
		t.Fatalf("client %q", req.Params.Client)
	}
	p, err := MarshalPub(Pub{Release: "lock-1"})
	if err != nil {
		t.Fatal(err)
	}
	pub, err := DecodePub(p)
	if err != nil {
		t.Fatal(err)
	}
	if pub.Release != "lock-1" {
		t.Fatalf("release %q", pub.Release)
	}
	hello, err := MarshalPub(Pub{Client: "01a18f33-1f73-7000-b869-6772b604713a"})
	if err != nil {
		t.Fatal(err)
	}
	rp, err := DecodeReply(hello)
	if err != nil {
		t.Fatal(err)
	}
	if rp.Client != "01a18f33-1f73-7000-b869-6772b604713a" || rp.ID != 0 {
		t.Fatalf("hello %+v", rp)
	}
}

func TestLockRoundTrip(t *testing.T) {
	b, err := MarshalRequest(Setlkw, Params{
		Namespace: "demo", Inode: 2, Fh: 3, Owner: 42, Pid: 7,
		Lock: LockWrite, Offset: 0x40000000, Size: 1, Flags: FlagFlock,
	})
	if err != nil {
		t.Fatal(err)
	}
	req, err := DecodeRequest(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	p := req.Params
	if req.Method != Setlkw || p.Owner != 42 || p.Pid != 7 || p.Lock != LockWrite {
		t.Fatalf("decoded %+v", req)
	}
	if p.Offset != 0x40000000 || p.Size != 1 || p.Flags != FlagFlock {
		t.Fatalf("range %+v", p)
	}
}

func TestLockResult(t *testing.T) {
	want := Lock{Type: LockUnlock, Start: 5, End: 9, Pid: 11}
	b, err := MarshalResult(Result{Lock: &want})
	if err != nil {
		t.Fatal(err)
	}
	res, err := DecodeResponse(b)
	if err != nil {
		t.Fatal(err)
	}
	if res.Lock == nil || *res.Lock != want {
		t.Fatalf("lock %+v", res.Lock)
	}
	zero, err := MarshalResult(Result{Lock: &Lock{}})
	if err != nil {
		t.Fatal(err)
	}
	res, err = DecodeResponse(zero)
	if err != nil {
		t.Fatal(err)
	}
	if res.Lock == nil || *res.Lock != (Lock{}) {
		t.Fatalf("zero lock %+v", res.Lock)
	}
}

// TestGoldenUnchanged proves a lookup and a read message are the same bytes
// they were before resolve added its fields, and pins the resolve encodings
// so a swapped field slot fails.
func TestGoldenUnchanged(t *testing.T) {
	attr := &Attr{Ino: 7, Mode: 0o100644, Size: 12, Nlink: 1, Uid: 1000, Gid: 1000, Atime: 1, Mtime: 2, Ctime: 3}
	tests := []struct {
		name string
		make func() ([]byte, error)
		want string
	}{
		{"lookup request", func() ([]byte, error) {
			return MarshalRequest(Lookup, Params{Namespace: "demo", Inode: 1, Name: "dir"})
		}, "140000004653523100000a000c000000080004000a0000002000000004000000060000006c6f6f6b757000000c00140010000800000004000c0000001000000001000000000000000c00000003000000646972000400000064656d6f00000000"},
		{"read request", func() ([]byte, error) {
			return MarshalRequest(Read, Params{Namespace: "demo", Fh: 3, Offset: 4096, Size: 8192})
		}, "18000000465352310000000000000a000c000000080004000a00000030000000040000000400000072656164000000001c0020001c000000000000000000140000000000000000000c0004001c000000002000000000000000100000000000000300000000000000040000000400000064656d6f00000000"},
		{"lookup result", func() ([]byte, error) { return MarshalResult(Result{Attr: attr}) },
			"14000000465352310c000a0000000000000004000c0000000c000000000006000a000400060000001c0000000000160044003c0038002c0028002400200014000c0004001600000003000000000000000200000000000000010000000000000000000000e8030000e8030000010000000c0000000000000000000000a48100000700000000000000"},
		{"read result", func() ([]byte, error) { return MarshalResult(Result{Data: []byte("hello")}) },
			"0800000046535231f8ffffff100000000c00080000000000000004000c000000040000000500000068656c6c6f000000"},
		{"resolve request", func() ([]byte, error) {
			return MarshalRequest(Resolve, Params{Namespace: "demo", Paths: []string{"foo/bar", "baz"}, WithParents: true})
		}, "140000004653523100000a000c000000080004000a0000005000000004000000070000007265736f6c76650000003a0010000c00000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000080007003a0000000000000108000000240000000200000010000000040000000300000062617a0007000000666f6f2f626172000400000064656d6f00000000"},
		{"resolve result", func() ([]byte, error) {
			return MarshalResult(Result{Paths: []string{"foo", "foo/bar"}, Inodes: []uint64{2, 3}, NotFound: []string{"baz"}})
		}, "14000000465352310c000a0000000000000004000c0000002400000000001e00100000000000000000000000000000000000000000000c00080004001e0000000c000000180000002800000001000000040000000300000062617a00020000000200000000000000030000000000000002000000140000000400000007000000666f6f2f6261720003000000666f6f00"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			b, err := tc.make()
			if err != nil {
				t.Fatal(err)
			}
			if got := hex.EncodeToString(b); got != tc.want {
				t.Fatalf("bytes changed:\n got %s\nwant %s", got, tc.want)
			}
		})
	}
}

func TestResolveRoundTrip(t *testing.T) {
	p := Params{Namespace: "demo", Paths: []string{"foo/bar", "baz"}, WithParents: true}
	b, err := MarshalRequest(Resolve, p)
	if err != nil {
		t.Fatal(err)
	}
	req, err := DecodeRequest(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	if req.Method != Resolve || !slices.Equal(req.Params.Paths, p.Paths) || !req.Params.WithParents {
		t.Fatalf("decoded %+v", req)
	}
	want := Result{Paths: []string{"foo", "foo/bar"}, Inodes: []uint64{2, 3}, NotFound: []string{"baz"}}
	rb, err := MarshalResult(want)
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeResponse(rb)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.Paths, want.Paths) || !slices.Equal(got.Inodes, want.Inodes) || !slices.Equal(got.NotFound, want.NotFound) {
		t.Fatalf("decoded %+v", got)
	}
}

// sharedPaths builds a request whose Paths vector has n offsets to one string
// of size bytes, the shape that makes a decoder copy n*size bytes.
func sharedPaths(t *testing.T, n, size int) []byte {
	t.Helper()
	b := flatbuffers.NewBuilder(size + 8*n)
	s := b.CreateString(strings.Repeat("a", size))
	FbParamsStartPathsVector(b, n)
	for range n {
		b.PrependUOffsetT(s)
	}
	vec := b.EndVector(n)
	FbParamsStart(b)
	FbParamsAddPaths(b, vec)
	params := FbParamsEnd(b)
	FbEnvelopeStart(b)
	FbEnvelopeAddParams(b, params)
	b.FinishWithFileIdentifier(FbEnvelopeEnd(b), []byte(fbID))
	return b.FinishedBytes()
}

func TestDecodePathVectorBounds(t *testing.T) {
	cases := []struct {
		name    string
		n, size int
		ok      bool
	}{
		{"few short", 3, 5, true},
		{"duplicates over distinct limit", MaxReads + 1, 1, true},
		{"at count limit", MaxPathVector, 1, true},
		{"over count limit", MaxPathVector + 1, 1, false},
		{"shared long string", 60000, 512 << 10, false},
		{"over total bytes", 2, MaxPathBytes, false},
		{"one path at byte limit", 1, MaxPathBytes, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req, err := DecodeRequestBuffer(sharedPaths(t, tc.n, tc.size))
			if tc.ok {
				if err != nil || len(req.Params.Paths) != tc.n {
					t.Fatalf("got %d paths, err %v", len(req.Params.Paths), err)
				}
				return
			}
			if !errors.Is(err, ErrParams) {
				t.Fatalf("err %v, want ErrParams", err)
			}
		})
	}
}

// A cut message must fail to decode with ErrParams, never panic. The
// FlatBuffers Go runtime does not check offsets (docs/limits.md, L1).
func TestDecodeCutMessage(t *testing.T) {
	entries := make([]Dirent, 200)
	for i := range entries {
		entries[i] = Dirent{Name: fmt.Sprintf("name-%04d", i), Attr: Attr{Ino: uint64(i + 2)}}
	}
	reply, err := MarshalReply(7, Result{Entries: entries})
	if err != nil {
		t.Fatal(err)
	}
	call, err := MarshalCall(7, Resolve, Params{Paths: []string{"a/b", "c/d/e"}})
	if err != nil {
		t.Fatal(err)
	}
	pub, err := MarshalPub(Pub{Client: "c", Evict: &Change{Parent: 1, Name: "x"}})
	if err != nil {
		t.Fatal(err)
	}
	decoders := []struct {
		name   string
		msg    []byte
		decode func([]byte) error
	}{
		{"reply", reply, func(b []byte) error { _, err := DecodeReply(b); return err }},
		{"response", reply, func(b []byte) error { _, err := DecodeResponse(b); return err }},
		{"request", call, func(b []byte) error { _, err := DecodeRequestBuffer(b); return err }},
		{"pub", pub, func(b []byte) error { _, err := DecodePub(b); return err }},
	}
	for _, tc := range decoders {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.decode(tc.msg); err != nil {
				t.Fatalf("whole message: %v", err)
			}
			for _, n := range []int{8, 16, len(tc.msg) / 2} {
				if err := tc.decode(tc.msg[:n]); !errors.Is(err, ErrParams) {
					t.Fatalf("cut at %d: %v, want ErrParams", n, err)
				}
			}
			// The last byte is padding: a message without it may decode.
			if err := tc.decode(tc.msg[:len(tc.msg)-1]); err != nil && !errors.Is(err, ErrParams) {
				t.Fatalf("padding cut: %v, want nil or ErrParams", err)
			}
		})
	}
}
