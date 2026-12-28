package wire

import (
	"encoding/binary"
	"errors"
	"testing"

	flatbuffers "github.com/google/flatbuffers/go"
)

func patchVectorLen(t *testing.T, buf []byte, vecOff int, fakeLen uint32) []byte {
	t.Helper()
	out := append([]byte(nil), buf...)
	binary.LittleEndian.PutUint32(out[vecOff:], fakeLen)
	return out
}

func findFirstUint32(t *testing.T, buf []byte, want uint32) int {
	t.Helper()
	for i := 0; i+4 <= len(buf); i += 4 {
		if binary.LittleEndian.Uint32(buf[i:]) == want {
			return i
		}
	}
	t.Fatalf("vector length %d not found in buffer", want)
	return -1
}

const fakeVecCount = 11

func makeRequestInodes(t *testing.T, n int) []byte {
	t.Helper()
	inodes := make([]uint64, n)
	for i := range inodes {
		inodes[i] = uint64(i + 1000)
	}
	b, err := MarshalRequest(Reads, Params{Namespace: "demo", Inodes: inodes})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func makeReplyInodes(t *testing.T, n int) []byte {
	t.Helper()
	inodes := make([]uint64, n)
	for i := range inodes {
		inodes[i] = uint64(i + 1000)
	}
	b, err := MarshalReply(1, Result{Inodes: inodes})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func makeReplyWithEntries(t *testing.T) []byte {
	t.Helper()
	entries := make([]Dirent, fakeVecCount)
	for i := range entries {
		entries[i] = Dirent{Name: "a", Attr: Attr{Ino: uint64(i + 1000)}}
	}
	b, err := MarshalReply(1, Result{Entries: entries})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func makeReplyWithBlobs(t *testing.T) []byte {
	t.Helper()
	blobs := make([]Blob, fakeVecCount)
	for i := range blobs {
		blobs[i] = Blob{Inode: uint64(i + 1000), Data: []byte("x")}
	}
	b, err := MarshalReply(1, Result{Blobs: blobs})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func makeReplyWithListings(t *testing.T) []byte {
	t.Helper()
	listings := make([]Listing, fakeVecCount)
	for i := range listings {
		listings[i] = Listing{Inode: uint64(i + 1000)}
	}
	b, err := MarshalReply(1, Result{Listings: listings})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestDecodeVectorLengthBounds(t *testing.T) {
	reqSmall := makeRequestInodes(t, fakeVecCount)
	reqHuge := patchVectorLen(t, reqSmall, findFirstUint32(t, reqSmall, fakeVecCount), 0x10000000)
	repSmall := makeReplyInodes(t, fakeVecCount)
	repHuge := patchVectorLen(t, repSmall, findFirstUint32(t, repSmall, fakeVecCount), 0x10000000)
	entSmall := makeReplyWithEntries(t)
	entHuge := patchVectorLen(t, entSmall, findFirstUint32(t, entSmall, fakeVecCount), 0x10000000)
	blobSmall := makeReplyWithBlobs(t)
	blobHuge := patchVectorLen(t, blobSmall, findFirstUint32(t, blobSmall, fakeVecCount), 0x10000000)
	listSmall := makeReplyWithListings(t)
	listHuge := patchVectorLen(t, listSmall, findFirstUint32(t, listSmall, fakeVecCount), 0x10000000)

	cases := []struct {
		name string
		fn   func() error
		ok   bool
	}{
		{"request inodes at limit", func() error {
			_, err := DecodeRequestBuffer(makeRequestInodes(t, MaxReadBatch))
			return err
		}, true},
		{"request inodes over limit", func() error {
			_, err := DecodeRequestBuffer(makeRequestInodes(t, MaxReadBatch+1))
			return err
		}, false},
		{"request huge inodes vector", func() error {
			_, err := DecodeRequestBuffer(reqHuge)
			return err
		}, false},
		{"reply inodes at limit", func() error {
			_, err := DecodeReply(makeReplyInodes(t, MaxReadBatch))
			return err
		}, true},
		{"reply inodes over limit", func() error {
			_, err := DecodeReply(makeReplyInodes(t, MaxReadBatch+1))
			return err
		}, false},
		{"reply huge inodes vector", func() error {
			_, err := DecodeReply(repHuge)
			return err
		}, false},
		{"response huge inodes vector", func() error {
			_, err := DecodeResponse(repHuge)
			return err
		}, false},
		{"reply huge entries vector", func() error {
			_, err := DecodeReply(entHuge)
			return err
		}, false},
		{"reply huge blobs vector", func() error {
			_, err := DecodeReply(blobHuge)
			return err
		}, false},
		{"reply huge listings vector", func() error {
			_, err := DecodeReply(listHuge)
			return err
		}, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.fn()
			if tc.ok && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !tc.ok && !errors.Is(err, ErrParams) {
				t.Fatalf("got %v, want ErrParams", err)
			}
		})
	}
}

func TestDecodeRequestInodesRoundTrip(t *testing.T) {
	b := flatbuffers.NewBuilder(64)
	FbParamsStartInodesVector(b, 2)
	b.PrependUint64(42)
	b.PrependUint64(7)
	vec := b.EndVector(2)
	FbParamsStart(b)
	FbParamsAddInodes(b, vec)
	p := FbParamsEnd(b)
	FbEnvelopeStart(b)
	FbEnvelopeAddParams(b, p)
	b.FinishWithFileIdentifier(FbEnvelopeEnd(b), []byte(fbID))
	req, err := DecodeRequestBuffer(b.FinishedBytes())
	if err != nil {
		t.Fatal(err)
	}
	if len(req.Params.Inodes) != 2 || req.Params.Inodes[0] != 7 || req.Params.Inodes[1] != 42 {
		t.Fatalf("got inodes %v", req.Params.Inodes)
	}
}

func TestCompareSemverPrereleaseNumeric(t *testing.T) {
	cases := []struct {
		cur, latest string
		want        int
	}{
		{"v1.0.0-rc.2", "v1.0.0-rc.10", -1},
		{"v1.0.0-rc.10", "v1.0.0-rc.2", 1},
		{"v1.0.0-rc.2", "v1.0.0", -1},
		{"v1.0.0", "v1.0.0-rc.2", 1},
		{"v1.0.0-1", "v1.0.0-alpha", -1},
		{"v1.0.0-1+build", "v1.0.0-2", -1},
		{"v1.0.0-2", "v1.0.0-1+build", 1},
		{"v1.0.0-rc.1+build", "v1.0.0-rc.1", 0},
	}
	for _, tc := range cases {
		if got := CompareSemver(tc.cur, tc.latest); got != tc.want {
			t.Errorf("CompareSemver(%q, %q) = %d, want %d", tc.cur, tc.latest, got, tc.want)
		}
	}
}
