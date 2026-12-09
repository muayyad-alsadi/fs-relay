package main

import (
	"testing"
	"time"

	"fs-relay/internal/wire"
)

// On Linux the platform step adds nothing: the options are the shared ones.
func TestMountOptionsLinux(t *testing.T) {
	got := mountOptions(true, true, "demo")
	checks := []struct {
		name string
		ok   bool
	}{
		{"no extra mount options", len(got.MountOptions.Options) == 0},
		{"allow other", got.AllowOther},
		{"debug", got.Debug},
		{"locks", got.EnableLocks},
		{"xattrs off", got.DisableXAttrs},
		{"max write", got.MaxWrite == wire.MaxWrite},
		{"names", got.FsName == "fs-relay" && got.Name == "fs-relay"},
		{"attr timeout", got.AttrTimeout != nil && *got.AttrTimeout == time.Second},
		{"entry timeout", got.EntryTimeout != nil && *got.EntryTimeout == time.Second},
		{"negative timeout", got.NegativeTimeout != nil && *got.NegativeTimeout == 500*time.Millisecond},
		{"root inode", got.RootStableAttr != nil && got.RootStableAttr.Ino == 1},
	}
	for _, c := range checks {
		if !c.ok {
			t.Errorf("mountOptions: %s differs", c.name)
		}
	}
}
