"""ap_hack: make Ansible start fast, for ap.py.

Import it after bootstrap() in ap.py: it imports Ansible, so it needs
ANSIBLE_CONFIG and a Python that can import Ansible. Take the Ansible
names from here, not from ansible: then the patches are in place before
Ansible is imported.

A bare ap.py run takes about 0.8 s, not 1.3 s. Imports of Ansible take
most of the time, and nothing here can skip them. It skips these costs:

- YAML that Ansible parses on each run (its config, routing table, and
  plugin docs) is kept in $XDG_CACHE_HOME/ap/, one file for each Ansible
  version. Only files in the Ansible install are kept. AP_NO_CACHE=1
  turns the cache off.
- Imports of Ansible compile Python text: about 70 @dataclass classes
  each write and compile their methods, and Jinja compiles the default
  of each config setting. The compiled code is kept in the same cache,
  but only while Ansible is imported: the text of a play is never kept.
- Ansible asks the package metadata for the Jinja version at import;
  ap_hack gives jinja2.__version__ instead.
- The garbage collector is off while Ansible is imported.
- Imports of Ansible run `ip link` and `ldconfig -p`; ap_hack gives the
  answers without them.
- At the end, ap_hack runs the atexit hooks, then exits at once. Python
  does not free each object first.
"""

import gc

gc.disable()  # imports make many objects and no garbage: skip the scans

import atexit  # noqa: E402
import hashlib  # noqa: E402
import marshal  # noqa: E402
import os  # noqa: E402
import pickle  # noqa: E402
import sys  # noqa: E402
import tempfile  # noqa: E402


class ParseCache:
    """Keep parsed YAML of the Ansible install between runs.

    Each entry holds a stamp of its source (mtime and size, or a hash of
    the text). A changed source is parsed again. The file name holds the
    Ansible and Python versions, so an upgrade starts a new cache.
    """

    def __init__(self):
        import ansible
        from ansible.release import __version__
        self.pkg = os.path.dirname(ansible.__file__) + os.sep
        root = (os.environ.get('XDG_CACHE_HOME')
                or os.path.expanduser('~/.cache'))
        py = '%d%d' % sys.version_info[:2]
        name = f'ansible-{__version__}-py{py}-v2.pickle'  # v2: new scope
        self.path = os.path.join(root, 'ap', name)
        self.pid = os.getpid()
        self.dirty = False
        try:
            with open(self.path, 'rb') as f:
                self.data = pickle.load(f)
        except Exception:
            self.data = {}

    def get(self, key, stamp, parse):
        hit = self.data.get(key)
        if hit is not None and hit[0] == stamp:
            return hit[1]
        value = parse()
        self.data[key] = (stamp, value)
        self.dirty = True
        return value

    def owns(self, path):
        return bool(path) and os.fsdecode(path).startswith(self.pkg)

    def save(self):
        # forked workers share this object: only the parent writes
        if not self.dirty or os.getpid() != self.pid:
            return
        self.dirty = False
        tmp = None
        try:
            os.makedirs(os.path.dirname(self.path), exist_ok=True)
            fd, tmp = tempfile.mkstemp(dir=os.path.dirname(self.path))
            with os.fdopen(fd, 'wb') as f:
                pickle.dump(self.data, f, pickle.HIGHEST_PROTOCOL)
            os.replace(tmp, self.path)
        except Exception as e:
            print(f'ap: cache not saved: {e}', file=sys.stderr)
            if tmp:
                try:
                    os.unlink(tmp)
                except OSError:
                    pass  # os.replace() moved it, or it is gone


def _stamp(path):
    st = os.stat(path)
    return st.st_mtime_ns, st.st_size


def cache_compiled_code(cache):
    """Keep the code that imports compile from text; the text is the key.

    Call it before Ansible is imported: its modules define the classes.
    """
    import dataclasses
    import importlib.metadata

    from jinja2 import environment

    def code(source, filename):
        raw = source.encode('utf-8', 'surrogatepass')
        key = ('code', filename, hashlib.blake2b(raw).hexdigest())
        return marshal.loads(cache.get(key, None, lambda: marshal.dumps(
            compile(source, filename, 'exec', dont_inherit=True))))

    def dataclass_exec(source, globals=None, locals=None):
        if isinstance(source, str):
            source = code(source, '<string>')
        return exec(source, globals, locals)

    def jinja_compile(source, filename, mode='exec', *args, **kwargs):
        if mode != 'exec' or args or kwargs or not isinstance(source, str):
            return compile(source, filename, mode, *args, **kwargs)
        return code(source, filename)

    version = importlib.metadata.version

    def fast_version(name):
        if name == 'jinja2':
            import jinja2
            known = getattr(jinja2, '__version__', None)
            if known:
                return known
        return version(name)

    # the two modules call the builtins by name: a module global wins
    dataclasses.exec = dataclass_exec
    environment.compile = jinja_compile
    importlib.metadata.version = fast_version

    def stop():
        """Compile as usual again: from now on, text can come from a play."""
        del dataclasses.exec
        del environment.compile

    return stop


def cache_early(cache):
    """Patch the parses that run while ansible.constants is imported."""
    from ansible.config import manager
    from ansible.utils.collection_loader import _collection_finder as finder

    meta = finder._meta_yml_to_dict  # Ansible lets tools replace this

    def meta_yml_to_dict(data, content_id):
        # keep only the routing table of the Ansible install
        if content_id[0] != 'ansible.builtin':
            return meta(data, content_id)
        raw = data if isinstance(data, bytes) else data.encode()
        key = ('meta', hashlib.blake2b(raw).hexdigest())
        return cache.get(key, None, lambda: meta(data, content_id))

    read = manager.ConfigManager._read_config_yaml_file

    def read_config(self, yml_file):
        if not cache.owns(yml_file):
            return read(self, yml_file)
        path = os.fsdecode(yml_file)
        return cache.get(('config', path), _stamp(path),
                         lambda: read(self, yml_file))

    finder._meta_yml_to_dict = meta_yml_to_dict
    manager.ConfigManager._read_config_yaml_file = read_config


def cache_plugin_docs(cache):
    """Keep the config options that each plugin declares in its docs."""
    from ansible import constants as C
    from ansible.plugins import loader

    load = loader.PluginLoader._load_config_defs
    fragments = []  # stamps of the doc fragments that docs merge in

    def fragments_stamp():
        if not fragments:
            top = os.path.join(cache.pkg, 'plugins', 'doc_fragments')
            fragments.append(tuple(sorted(
                (e.name, e.stat().st_mtime_ns, e.stat().st_size)
                for e in os.scandir(top) if e.is_file())))
        return fragments[0]

    def load_config_defs(self, name, module, path):
        if not (self.class_name and cache.owns(path)):
            return load(self, name, module, path)
        kind = loader.get_plugin_class(self.class_name)
        if (kind not in C.CONFIGURABLE_PLUGINS
                or C.config.has_configuration_definition(kind, name)):
            return None

        def parse():
            load(self, name, module, path)
            return C.config._plugins.get(kind, {}).get(name)

        stamp = (_stamp(path), fragments_stamp())
        defs = cache.get(('defs', kind, name, path), stamp, parse)
        if defs is not None and not C.config.has_configuration_definition(
                kind, name):
            C.config.initialize_plugin_configuration_definitions(
                kind, name, defs)
        return None

    loader.PluginLoader._load_config_defs = load_config_defs


def skip_host_probes():
    """Imports of Ansible start two probes of the host; answer them here.

    - uuid.getnode() runs `ip link` to read a MAC address. Ansible uses
      it only as a seed for unique ids, so a random node (what uuid uses
      when no MAC is found) is as good.
    - ctypes.util.find_library('c') runs `ldconfig -p`. On glibc the
      answer is libc.so.6.
    """
    import ctypes.util
    import uuid
    if uuid._node is None:
        uuid._node = int.from_bytes(os.urandom(6)) | (1 << 40)
    if not hasattr(os, 'confstr'):
        return
    try:
        glibc = os.confstr('CS_GNU_LIBC_VERSION')
    except (ValueError, OSError):
        glibc = None
    if not glibc:
        return
    find = ctypes.util.find_library
    ctypes.util.find_library = (
        lambda name: 'libc.so.6' if name == 'c' else find(name))


skip_host_probes()
CACHE = None if os.environ.get('AP_NO_CACHE') else ParseCache()
if CACHE:
    stop_code_cache = cache_compiled_code(CACHE)
    cache_early(CACHE)

# the Ansible names for ap.py: imported after the patches above
from ansible._internal._errors import _error_utils  # noqa: E402
from ansible.cli.playbook import PlaybookCLI  # noqa: E402
from ansible.parsing.dataloader import DataLoader  # noqa: E402
from ansible.playbook import Playbook  # noqa: E402

if CACHE:
    stop_code_cache()  # keep the text of plays out of the cache
    cache_plugin_docs(CACHE)
gc.enable()
gc.freeze()  # keep the imported objects out of later scans


def fast_exit(main, *args):
    """Run main(*args), then exit as sys.exit() does, but fast.

    Python does not free each object before it exits.
    """
    try:
        main(*args)
        code = 0
    except SystemExit as e:
        code = e.code
    if CACHE:
        CACHE.save()
    if code is None:
        code = 0
    elif not isinstance(code, int):
        print(code, file=sys.stderr)
        code = 1
    atexit._run_exitfuncs()  # Ansible removes its temp folders here
    for stream in (sys.stdout, sys.stderr):
        try:
            stream.flush()
        except Exception:
            pass  # a closed pipe: `ap ... | head`
    os._exit(code)


__all__ = [
    'DataLoader', 'Playbook', 'PlaybookCLI', '_error_utils', 'fast_exit',
]
