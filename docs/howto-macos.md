# fs-relay on a Mac

A Mac can run the mount, `fs-relay-bind`, the server, `fs-relay`, or both. The mount shows one namespace from a server as a folder. The server shares a folder of the Mac with other machines. Steps 1 to 5 set up the mount. Step 6 sets up the server; it does not need macFUSE.

This page takes about ten minutes, plus two restarts on an Apple silicon Mac.

## 1. Install macFUSE

fs-relay needs macFUSE to mount a folder on macOS. This project does not bundle it, because its license does not allow that. Download the installer yourself from the official site, <https://macfuse.github.io/>.

Use macFUSE 5.5.0 or newer. Older versions mount fine, but file locks then stay on your Mac and other machines cannot see them.

On an Apple silicon Mac, allow the kernel extension once:

1. Shut the Mac down. Hold the power button until the startup options appear, and open Recovery.
2. Open Startup Security Utility, choose Reduced Security, and tick the box that allows user management of kernel extensions from identified developers.
3. Restart.
4. Open System Settings, then Privacy & Security. Allow the macFUSE system software. Restart again.

Check that the install worked. This file must exist:

```bash
ls /Library/Filesystems/macfuse.fs/Contents/Resources/mount_macfuse
```

## 2. Install fs-relay-bind and fs-relay

Download `fs-relay-macos-universal.zip` from the [releases page](https://github.com/muayyad-alsadi/fs-relay/releases). One file serves Apple silicon and Intel Macs. It holds the mount, `fs-relay-bind`, and the server, `fs-relay`.

```bash
ditto -x -k fs-relay-macos-universal.zip .
xattr -d com.apple.quarantine fs-relay-bind fs-relay
mkdir -p ~/.local/bin
mv fs-relay-bind fs-relay ~/.local/bin/
```

Installing in `~/.local/bin` lets you update later without `sudo`. Add that folder to your `PATH` if it is not there already.

The `xattr` line is needed because the program is not notarized by Apple. Without it, macOS refuses to run it.

## 3. Mount

Start the server first, on a Linux machine or on a Mac (step 6). Create the folder for the namespace before you start it; the server never creates one, and a mount of a missing namespace is refused. The server listens on `127.0.0.1:8080` by default, which only that machine can reach. For a Mac to connect, start it on an address the Mac can reach, for example:

```bash
mkdir -p data/demo
fs-relay -listen 0.0.0.0:8080 -data data
```

With no token flag, the server makes a random token and prints it when it starts, as `fs-relay: token <value>`. Copy the value. The Mac must use the same token.

The token is the only access control, and traffic is plain HTTP, with no TLS. Use it on a trusted network only, and choose a long random token.

Then, on the Mac:

```bash
install -d -m 700 ~/.config/fs-relay
(umask 077; pbpaste > ~/.config/fs-relay/token)
mkdir -p ~/fs-relay
fs-relay-bind -url http://192.0.2.10:8080 -ns demo -token-file ~/.config/fs-relay/token ~/fs-relay
```

The second line saves the token you copied into a file that only you can read. Put your Linux machine's address in place of `192.0.2.10`, and your namespace name in place of `demo`. To keep the same token across server restarts, save it on the server too and start it with `-token-file`. The folder must exist and be empty. `fs-relay-bind -h` lists every flag. The command stays in the foreground; press Ctrl-C to unmount.

## 4. Unmount

Ctrl-C in the terminal that runs the mount is enough. If files are still open and the folder stays busy, close them, or run:

```bash
diskutil unmount force ~/fs-relay
```

## 5. Update

```bash
fs-relay-bind update
```

The update finds where `fs-relay-bind` is installed from how you ran it. If you can write to that folder (for example `~/.local/bin`), it updates in place and needs no `sudo`. If you cannot (for example `/usr/local/bin`), it stops and tells you to run the same command again with `sudo`. It never runs `sudo` for you.

`fs-relay update` updates the server the same way. It also updates `fs-relay-bind` when that is in the same folder.

## 6. Run the server on a Mac

The server needs no macFUSE, no kernel extension, and no `sudo`. Make a folder for each namespace, then start it:

```bash
mkdir -p ~/fs-relay-data/demo
fs-relay -listen 0.0.0.0:8080 -data ~/fs-relay-data
```

- It prints two secrets: `token` for mounts, and `admin token` for the web page at `/ui/`. Pass `-no-ui` if you do not want the page.
- The first time it listens on a network address, macOS can ask whether to accept incoming connections. Allow it, or other machines cannot connect.
- A data folder under `~/Documents`, `~/Desktop`, or on an external disk needs Full Disk Access for the terminal or for `fs-relay` (System Settings, Privacy & Security). Without it, files there fail with a permission error.
- A Mac disk ignores letter case and the Unicode form of names by default: `Foo` and `foo` are one file. Linux mounts of this server see one file for each name that the disk stores. Two names that differ only in case cannot exist side by side, as on any Mac folder.
- The server stays in the foreground. To start it at login, use a `launchd` agent; this guide does not cover that.

## Messages you may see

- macFUSE is not installed: do step 1. If it is installed, restart and check that the helper file above exists.
- The mount fails and the message mentions the kernel extension: it is not approved yet. Repeat the Apple silicon steps in step 1.
- Locks on this mount are local to this Mac: your macFUSE is older than 5.5.0, or lock support is off. Update macFUSE to share locks with other machines.
- Only one kind of lock works (`fcntl` or `flock`), and the other fails with "operation not supported": macFUSE 5.5.0 and newer turn each kind on separately, and no warning is printed. Enable both in macFUSE's settings.

## What to know

- On macFUSE older than 5.5.0, locks are local to the Mac. Do not open the same SQLite database from a Mac mount and from another mount: its locking cannot protect it there.
- Changes made by another machine show up on the Mac within about one second.
- Extended attributes are not supported.
- Finder's metadata files (`._*` and `.DS_Store`) are refused, so they never reach the server.
- Spotlight can scan the share and make it slow. Put an empty file named `.metadata_never_index` at the share root to keep it off.
- A Mac server serves large reads with one memory copy. Linux uses a faster path that avoids the copy.
