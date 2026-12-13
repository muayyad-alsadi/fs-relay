"""text_replace PATH OLD_FILE NEW_FILE check|apply

Replace the bytes of OLD_FILE with the bytes of NEW_FILE in PATH. The
text never passes through YAML, Jinja2, or a regexp, so nothing in it
is special. Prints "changed" or "ok". Done (ok) means the new text is
in PATH, or, for an empty NEW_FILE (a delete), the old text is not.
Fails when the old text is empty, or not in PATH exactly once.
"""
import os
import shutil
import sys
import tempfile


def read(path):
    with open(path, "rb") as f:
        return f.read()


def write(path, data):
    target = os.path.realpath(path)
    fd, tmp = tempfile.mkstemp(dir=os.path.dirname(target))
    replaced = False
    try:
        with os.fdopen(fd, "wb") as f:
            f.write(data)
        shutil.copymode(target, tmp)
        os.replace(tmp, target)
        replaced = True
    finally:
        if not replaced and os.path.exists(tmp):
            os.unlink(tmp)


def main(path, old_file, new_file, mode):
    target = os.path.realpath(path)
    text, old, new = read(target), read(old_file), read(new_file)
    if not old:
        sys.exit(f"{path}: the old text ({old_file}) is empty")
    done = new in text if new else old not in text
    if done:
        print("ok")
        return
    count = text.count(old)
    if count != 1:
        sys.exit(f"{path}: the old text ({old_file}) is there {count} times; it must be there once")
    if mode == "apply":
        write(target, text.replace(old, new))
    print("changed")


if __name__ == "__main__":
    if len(sys.argv) != 5 or sys.argv[4] not in ("check", "apply"):
        sys.exit(__doc__)
    main(*sys.argv[1:])
