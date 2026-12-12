# Ansible: find, edit, verify, and report with `ap`

The key words MUST, MUST NOT, SHOULD, SHOULD NOT, and MAY are used as in
RFC 2119 and RFC 8174.

**Use `ap` for file edits, also for one line in one file.** One call finds
the files, edits them, verifies the result, and reports what changed. A
second run of the same call reports `Changed 0`. So you can always run it
again, and the report tells you if the edit was already there.

**Next action:** preview with `.agents/ap.py --check --diff`, then apply
with `.agents/ap.py`. No setup is needed.

```bash
.agents/ap.py --check --diff <<'YML'
- lineinfile: {path: .env, regexp: '^PORT=', line: 'PORT=8080'}
YML
```

Contents:

1. [At a glance](#at-a-glance): one full example and the capabilities.
2. [Workflow](#workflow): the fewest calls for a task.
3. [Read the output](#read-the-output).
4. [Details](#details): for agents that do not know Ansible well.

## At a glance

### One call: find, edit, verify, report

```bash
.agents/ap.py --check --diff <<'YML'
- vars: {old: oldlib, new: newlib}
  block:
  # find: select the files by content
  - find: {paths: src, patterns: '*.py', recurse: true,
           contains: '\b{{ old }}\b', read_whole_file: true}
    register: found
  # edit: every match in every file found
  - replace: {path: '{{ item.path }}', regexp: '\b{{ old }}\b', replace: '{{ new }}'}
    loop: '{{ found.files }}'
    loop_control: {label: '{{ item.path }}'}
    register: edited
  # edit: one line, and one managed block
  - lineinfile: {path: requirements.txt, regexp: '^{{ old }}\b', line: '{{ new }}>=2.0'}
  - blockinfile:
      path: README.md
      marker: '<!-- {mark} ap: migration -->'
      insertafter: '^## Usage'
      block: |
        This project uses `{{ new }}`, not `{{ old }}`.
  # report: the files that changed
  - debug:
      msg: "edited: {{ edited.results | selectattr('changed') | map(attribute='item.path') | list }}"
  # verify: no file uses the old name
  - find: {paths: src, patterns: '*.py', recurse: true,
           contains: '\b{{ old }}\b', read_whole_file: true}
    register: left
  - assert:
      that: left.matched == 0 or ansible_check_mode
      fail_msg: "still uses {{ old }}: {{ left.files | map(attribute='path') | list }}"
      quiet: true
YML
```

The preview prints a diff for each file, and `> edited: ['src/a.py',
'src/pkg/c.py']`. Then run the same batch without `--check --diff`. A
third run prints `Changed 0`.

### Capabilities

- **Edit:** `lineinfile` (one line; `search_string` for literal text,
  `regexp` with `backrefs`, `insertbefore: BOF`), `blockinfile` (a
  managed block; one block per loop item; `block: ""` removes it),
  `replace` (regex, every match; `after` and `before` limit it; no
  `replace:` deletes), `copy content:` (a whole file), `template`
  (Jinja2), `ini_file`, `xml` (edit, count, read), JSON and YAML
  (`slurp`, merge, `copy`).
- **Guard a write:** `validate: 'cmd %s'` on `lineinfile`, `blockinfile`,
  `replace`, `copy`, and `template`. The file changes only if `cmd`
  passes on the new content.
- **Select:** `find` (by name glob or regex, content, age, size, type,
  depth, `limit`; relative paths), `stat` (exists, type, checksum),
  `query('fileglob', 'src/*.py')`.
- **Read in a task:** `lookup('file', p)`, `lookup('pipe', cmd)`,
  `slurp`, and filters such as `regex_findall`, `from_json`,
  `from_yaml`.
- **Flow:** `loop`, `when`, `register`, `block` with `vars`, `rescue`
  and `always`, `include_tasks: file.yml`, `tags` with
  `.agents/ap.py --tags x`.
- **Report:** `debug: {msg: ...}` prints one value. `register` and
  filters (`selectattr`, `map`, `list`, `length`) shape it.
- **Verify:** `assert` with `that` and `fail_msg`. `failed_when` and
  `changed_when` on any task.
- **Run:** `command` with `argv` (no quoting) or `stdin`; `shell` for
  pipes. Both take `creates`, `removes`, `chdir`, and `check_mode:
  false` to run also in a preview. `until`, `retries`, and `delay`
  repeat a task until it passes.
- **Files:** `file` (folder, link, delete, mode), `copy src:`, `stat`.
- **Fetch and extract:** `uri` (call an API, check the status, read the
  JSON, wait until a server answers), `get_url` (download with a
  checksum), `unarchive` (extract a local file or a URL in one task),
  `archive` (pack), `git` (clone at a version), `fetch` (pull a file
  from a remote host).
- **Safety:** `--check` changes nothing. `--diff` shows each change.
  `diff: false` hides the diff of one task (secrets, large files).
- **Values from the shell:** `.agents/ap.py -e old=oldlib -e new=newlib`.
- **Help:** `ansible-doc -s lineinfile` lists the arguments.
  `ansible-doc lineinfile | sed -n '/^EXAMPLES/,$p'` shows the examples.

## Workflow

Do a task in two calls: one preview, one apply. Put the find, the edits,
the report, and the checks in one batch.

1. **Locate.** Ripwire and `find` answer different questions. Ripwire
   finds code by what it does: which file, type, or function handles a
   task, also when no name says so. `find` selects files by name, size,
   age, or a text pattern. Ask ripwire first, as `AGENTS.md` requires.
   Then put the files that it names, or a `find` with the pattern, in
   the batch.
2. **Preview.** `.agents/ap.py --check --diff <<'YML'`. Nothing changes
   on disk. Read the diff and the `debug` report. Fix the batch and
   preview again until the diff is correct.
3. **Apply.** Send the same batch without `--check --diff`. The totals
   MUST match the preview.
4. **Verify in the batch.** End the batch with `assert`. Then you do not
   need a call to read the files back.
5. **Check the repo.** After you edit Go code, run `just lint` and the
   other steps in `AGENTS.md`. You MAY put them in the batch as the last
   task: `- command: {cmd: just lint}`.

Rules that keep calls few:

- You SHOULD NOT call `ap` once per file. Loop in one batch.
- You SHOULD NOT read a file to check an edit. `assert` does it.
- You SHOULD NOT search in a separate call. `find` with `register` feeds
  the next task.
- If a batch fails halfway, fix it and send it again. The done tasks
  report `ok`. To undo, use `git checkout -- <file>`.

## Read the output

```text
# t1                          one heading per task; its name if it has one
Changed 2, ok 0               counts; each loop item counts one
--- before: src/a.py          with --diff: the change
+++ after: src/a.py
-import oldlib
+import newlib
# t2 bump version
Changed 0, ok 0, failed 1
> rc 257: Path nope.txt does not exist !     details only on errors
# t3
Changed 0, ok 1
> warn: Skipped 'src' path due to this access issue: ...
# t4
Changed 0, ok 1
> edited: ['src/a.py']        the value of a debug task
# done (check mode)
Changed 2, ok 2, failed 1     totals
```

| Line | Meaning |
|---|---|
| `Changed N` | N edits were made (in check mode: would be made) |
| `ok N` | already correct, or a task that only reads |
| `failed N` | the batch stops after this task |
| `skipped N` | `when` was false, the loop was empty, or check mode |
| `> warn: ...` | read it: a warning often means the task did nothing |
| `> ...` after `debug` | the value that you asked for |

| Exit status | Meaning |
|---|---|
| 0 | all tasks passed (a failure caught by `rescue` also gives 0) |
| 2 | a task failed; read the `>` lines |
| 4 | the input did not parse, or a module name is wrong |

On status 4, Ansible prints the line and the column in `<stdin>`, with the
source lines around it.

`Changed 0` where you expected a change means that nothing matched.
`replace`, `find`, and `lineinfile` with `backrefs: true` do not fail when
nothing matches. Add an `assert`, or read the `--diff`.

## Details

This part is for agents that do not know Ansible well.

### How `ap` runs

```bash
.agents/ap.py <<'YML'
- lineinfile: {path: .env, regexp: '^PORT=', line: 'PORT=8080'}
YML
```

- Give a list of tasks. `ap` adds a play on `localhost`, with no fact
  gathering. A full playbook with `hosts:` also works.
  `.agents/ap.py site.yml` runs a playbook file.
- Relative paths start at the current folder. To work on another repo,
  `cd` there and call `ap.py` by its path:
  `cd ../other && /path/to/.agents/ap.py <<'YML'`.
- You MUST quote the heredoc tag: `<<'YML'`. Without the quotes, the
  shell changes `$var` and backticks before Ansible reads them.
- Put `ansible-playbook` flags before the heredoc:
  `.agents/ap.py --check --diff`, `.agents/ap.py -e version=1.3.0`,
  `.agents/ap.py --tags report`.
- `ap.py` needs no setup. It finds `ansible.cfg` next to itself. If its
  Python cannot import Ansible (a pipx or venv install), it restarts
  with the Python of `ansible-playbook`.
- `ap` writes no temp files and never asks for input.

### A task

```yaml
- name: set the port          # optional; it shows in the report
  lineinfile:                 # the module
    path: .env                # the module arguments
    regexp: '^PORT='
    line: 'PORT={{ port }}'   # {{ }} is Jinja2: a variable or an expression
  vars: {port: 8080}          # variables for this task
  when: port != 80            # run only if true
  register: r                 # keep the result as r for the next tasks
```

The short form `- module: {arg: value, arg: value}` is the same. Use it
for short tasks. It saves tokens.

| Keyword | Does |
|---|---|
| `register: r` | keeps the result: `r.changed`, `r.rc`, `r.stdout`, `r.files` |
| `loop: '{{ list }}'` | runs the task for each `item` |
| `loop_control: {label: '{{ item.path }}'}` | names the item in errors |
| `when: expr` | runs the task only if `expr` is true |
| `block:` with `vars:` | groups tasks; the vars apply to all of them |
| `rescue:`, `always:` | run on a failure in the block, and always |
| `changed_when`, `failed_when` | set the result from an expression |
| `check_mode: false` | runs the task also in `--check` |
| `diff: false` | hides the diff of this task |
| `tags: [x]` | with `.agents/ap.py --tags x`, run only these tasks |

After `register` with a `loop`, the results are in `r.results`, one per
item. Each has `item`, `changed`, and the module result.

### Edit lines: `lineinfile`

`lineinfile` makes sure that one line is present or absent. With
`regexp`, it replaces the last line that matches.

```yaml
# set a key: replace the line, or add it at the end
- lineinfile: {path: .env, regexp: '^PORT=', line: 'PORT=8080'}

# uncomment and set
- lineinfile: {path: .env, regexp: '^#?DEBUG=', line: 'DEBUG=0'}

# add a line after an anchor (only when it is not there yet)
- lineinfile: {path: .env, line: 'LOG=info', insertafter: '^NAME='}

# add an import as the first line of the import block
- lineinfile: {path: main.go, insertafter: '^import \(', line: "\t\"os\""}

# remove every line that matches
- lineinfile: {path: .env, regexp: '^NAME=', state: absent}

# change part of a line and keep the rest (\1 is the indent)
- lineinfile:
    path: main.go
    regexp: '^(\s*)fmt\.Println\("v1"\)'
    line: '\1fmt.Println("v2")'
    backrefs: true

# add a line to a file, and make the file if it is missing
- lineinfile: {path: .gitignore, line: '/dist/', create: true}

# find literal text, with no regex escaping
- lineinfile: {path: app.conf, search_string: 'http://127.0.0.1/x', line: 'url=http://localhost/x'}

# a group followed by a digit: write \g<1>, because \18 means group 18
- lineinfile: {path: app.conf, regexp: '^(port=)\d+$', line: '\g<1>8080', backrefs: true}

# add a line at the top of the file (BOF) or at the end (EOF)
- lineinfile: {path: app.conf, line: '# managed by ap', insertbefore: BOF}

# keep the file valid: the edit is written only if the command passes
- lineinfile:
    path: config.json
    regexp: '^  "debug":'
    line: '  "debug": false,'
    validate: 'python3 -m json.tool %s'
```

- `search_string` is literal text. It is the simplest choice for paths,
  URLs, and text with `.`, `(`, `[`, or `*`. It cannot use `backrefs`.
- With `regexp` and no match, the line is added at the end of the file,
  or at `insertafter`. With `backrefs: true` and no match, nothing
  changes.
- `insertafter` and `insertbefore` use the last match. Add
  `firstmatch: true` for the first match.
- For several lines, use `blockinfile`.

### Edit blocks: `blockinfile`

`blockinfile` keeps a block of lines between two marker lines. Run it
again with new text, and it replaces the block. With `state: absent`, it
removes the block and the markers.

```yaml
# Markdown: HTML comments as markers, before a heading
- blockinfile:
    path: README.md
    marker: '<!-- {mark} ap: install -->'
    insertbefore: '^## License'
    block: |
      ## Install

      Run `make`.

# Go, JS, or C: // markers, at the end of the file
- blockinfile:
    path: main.go
    marker: '// {mark} ap: helper'
    block: |
      func helper() int { return 1 }

# Makefile: keep the tab in the block (a quoted heredoc keeps tabs)
- blockinfile:
    path: Makefile
    marker: '# {mark} ap: lint'
    block: |
      lint:
      	go vet ./...

# remove a block (or set block: "")
- blockinfile: {path: main.go, marker: '// {mark} ap: helper', state: absent}

# a blank line before and after the block
- blockinfile:
    path: README.md
    marker: '<!-- {mark} ap: install -->'
    insertbefore: '^## License'
    prepend_newline: true
    append_newline: true
    block: |
      ## Install

# one block for each item: the item name is in the marker
- blockinfile:
    path: hosts.txt
    create: true
    marker: '# {mark} ap: {{ item.name }}'
    block: '{{ item.ip }} {{ item.name }}'
  loop: [{name: h1, ip: 10.0.0.1}, {name: h2, ip: 10.0.0.2}]
  loop_control: {label: '{{ item.name }}'}

# the block comes from a file; indent it to fit
- blockinfile:
    path: deploy.yml
    marker: '      # {mark} ap: env'
    insertafter: '^    env:'
    block: "{{ lookup('file', 'env.snippet') | indent(width=6, first=true) }}"
```

- The marker MUST contain `{mark}`. Ansible puts `BEGIN` and `END` there.
  Without it, the begin and end lines are the same, and the next run
  breaks the file.
- The default marker starts with `#`. That is wrong for Markdown, Go,
  JSON, and many other files. Use a comment of that file type.
- Give each block a unique name in its marker. Two blocks with the same
  marker overwrite each other.
- The markers stay in the file. If they must not stay, use `replace` or
  `copy`.
- `insertafter` and `insertbefore` match one line. For an anchor on
  several lines, start the regex with `(?m)` and use `\n`.

### Edit by regex: `replace`

`replace` changes every match of a Python regex in the file. It reads the
file as one string in multiline mode: `^` and `$` match at each line.

```yaml
# a word, not part of a longer word
- replace: {path: src/a.py, regexp: '\boldlib\b', replace: 'newlib'}

# with groups
- replace: {path: go.mod, regexp: '^(go) 1\.\d+$', replace: '\1 1.24'}

# only between two anchors
- replace:
    path: README.md
    after: '## Usage'
    before: '## Install'
    regexp: '^old text$'
    replace: 'new text'

# across lines: add a line after another, once only
- replace:
    path: v.toml
    regexp: '^(name = "x")$(?![\s\S]*^edition)'
    replace: '\1\nedition = "2024"'

# comment out one section: from [server] to [client]
- replace:
    path: srv.conf
    after: '(?m)^\[server\]$'
    before: '^\[client\]$'
    regexp: '^(?!#)(.+)$'
    replace: '# \1'

# delete lines: leave out replace
- replace: {path: app.conf, regexp: '^host=.*\n'}

# named groups
- replace:
    path: sshd_config
    regexp: '^(?P<key>ListenAddress\s+)(?P<host>\S+)$'
    replace: '\g<key>0.0.0.0'
```

- The new text MUST NOT match the regexp again. If it does, each run
  changes the file again: `old` to `older` to `olderer`. Anchor the regexp
  (`^...$`, `\b`), or add a negative lookahead `(?!...)`.
- `after` and `before` are joined into one regex. Put `(?m)` only at the
  start of `after`. In `before`, it fails: "global flags not at the
  start".
- `(?!#)` in the comment-out example keeps a second run from adding a
  second `#`.
- To add a line once, `lineinfile` is simpler than `replace`.
- Use single quotes in YAML for a regexp. In double quotes, YAML reads the
  backslashes first.

### Whole files and structured files

```yaml
# write a whole file; changed only when the content is different
- copy: {dest: config.txt, content: "a = 1\nb = 2\n", mode: '0644'}

# render a Jinja2 file (src is relative to the current folder)
- template: {src: nginx.j2, dest: site.conf}

# one key in an INI section (also setup.cfg, .editorconfig, simple TOML)
- community.general.ini_file:
    path: setup.cfg
    section: flake8
    option: max-line-length
    value: '120'

# XML by XPath (needs the Python lxml package)
- community.general.xml:
    path: pom.xml
    xpath: /x:project/x:version
    value: '2.0'
    namespaces: {x: 'http://maven.apache.org/POM/4.0.0'}

# JSON: read, merge, write back
- slurp: {src: package.json}
  register: p
- copy:
    dest: package.json
    content: "{{ (p.content | b64decode | from_json)
      | combine({'scripts': {'lint': 'eslint .'}}, recursive=true)
      | to_nice_json(indent=2) }}\n"
```

```yaml
# guard a whole-file write with a check of the new content
- copy:
    dest: data.json
    content: '{{ new_data | to_nice_json }}'
    validate: 'python3 -m json.tool %s'

# XML: count nodes, and read attributes
- community.general.xml: {path: c.xml, xpath: /cfg/site, count: true}
  register: n
- community.general.xml: {path: c.xml, xpath: '/cfg/site[@on="1"]', content: attribute}
  register: active
- debug: {msg: '{{ n.count }} sites; active: {{ active.matches | map(attribute="site.name") | list }}'}
```

For YAML, use `from_yaml` and `to_nice_yaml` in the same way. The
comments in the YAML file are lost.

### Find, then edit

```yaml
- find:
    paths: src
    patterns: '*.py'            # file name globs, a list is OK
    contains: '\boldlib\b'      # regex on the content
    read_whole_file: true       # search anywhere in the file
    recurse: true
  register: f
- replace: {path: '{{ item.path }}', regexp: '\boldlib\b', replace: 'newlib'}
  loop: '{{ f.files }}'
  loop_control: {label: '{{ item.path }}'}
```

```yaml
# skip a folder: excludes does not do it; filter the result
- find: {paths: src, patterns: '*.py', recurse: true}
  register: f
- debug:
    msg: "{{ f.files | rejectattr('path', 'search', '(^|/)vendor/') | map(attribute='path') | list }}"

# is the text anywhere? stop at the first file
- find: {paths: src, recurse: true, contains: 'TODO', read_whole_file: true, limit: 1}
  register: any_todo

# file names by regex; only folders; only one level
- find: {paths: ., patterns: ['^.*_test\.go$'], use_regex: true, recurse: true}
- find: {paths: ., file_type: directory, depth: 1}
```

- Without `read_whole_file: true`, `contains` matches only at the start
  of a line (`re.match`). With it, the regex can match anywhere.
- `excludes` matches file names only. It does not skip a folder. Filter
  the result with `rejectattr`, as above.
- `patterns` splits a string at commas. Give a regex with a comma as a
  list.
- `find` skips hidden files. Add `hidden: true` for `.env` and similar.
- `find` gives relative paths. `query('fileglob', ...)` gives absolute
  paths, which cost more tokens.
- A missing path is a warning, not a failure. Read the `> warn:` lines.
- Always set `loop_control.label`. Without it, the report names each item
  by all of its data.

### Report and verify

```yaml
# the files that a loop changed
- debug:
    msg: "{{ edited.results | selectattr('changed') | map(attribute='item.path') | list }}"

# how many files matched
- debug: {msg: '{{ f.matched }} files'}

# the lines that match, in each file found
- debug:
    msg: "{{ item.path }}: {{ lookup('file', item.path) | regex_findall('(?m)^.*newlib.*$') }}"
  loop: '{{ f.files }}'
  loop_control: {label: '{{ item.path }}'}

# a check that stops the batch with one clear line
- assert:
    that:
      - "'PORT=8080' in lookup('file', '.env')"
      - f.matched > 0
    fail_msg: the port is not set, or no file matched
    quiet: true
```

- `debug` prints only its value. A list of strings prints one line each.
  Print only what you need.
- `failed_when` reports the module message, such as `OK (17 bytes)`.
  When you want a clear reason, `register` the result and `assert` it
  with `fail_msg`.
- In `--check`, a later `lookup('file')` reads the file before the edit.
  Guard such an assert with `or ansible_check_mode`.
- Use `assert` with `fail_msg`. On a failure, the message is the whole
  report.

### Files and commands

```yaml
- file: {path: build/out, state: directory}
- file: {path: old.py, state: absent}
- file: {src: ../shared, dest: lib/shared, state: link}

- stat: {path: config.yml}
  register: s
- copy: {dest: config.yml, content: "port: 8080\n"}
  when: not s.stat.exists

# guard commands, so that a second run does nothing
- command: {cmd: npm ci, chdir: web, creates: web/node_modules}
- command: git rev-parse --short HEAD
  register: rev
  changed_when: false
  check_mode: false

# a command that may fail: read its rc in the next task
- shell: test -f README.md
  register: t
  failed_when: false
  changed_when: false

# argv: each argument as it is, no shell quoting
- command:
    argv: [python3, scripts/check.py, 'a name with spaces', '--mode="x"']
  changed_when: false

# stdin: give text to a command
- command: {cmd: python3 -m json.tool, stdin: '{"x": 1}'}
  register: j
  changed_when: false

# a variable in a shell command: quote it
- shell: 'wc -l {{ path | quote }} | cut -d" " -f1'
  register: lines
  changed_when: false

# wait until a server answers, then check a page
- uri: {url: 'http://127.0.0.1:8080/health'}
  register: up
  until: up.status == 200
  retries: 20
  delay: 1
  check_mode: false

# touch a file, but keep its times, so a second run does nothing
- file: {path: .keep, state: touch, modification_time: preserve, access_time: preserve}
```

- `command` and `shell` report `changed` on each run. Use `creates`,
  `removes`, or `changed_when`.
- In `--check`, `command` and `shell` are skipped. Add `check_mode: false`
  to a command that only reads.
- `file` does not make the parent folder of a link. Add a
  `state: directory` task before it.

### Fetch and extract

```yaml
- vars: {base: 'https://example.com/tool'}
  block:
  # call an API: check the status, read the JSON
  - uri: {url: '{{ base }}/release.json', return_content: true, status_code: [200]}
    register: rel
    check_mode: false               # a GET only reads; run it in a preview
  - debug: {msg: '{{ rel.json.tag_name }}'}

  # the target folders: modules do not make them
  - file: {path: '{{ item }}', state: directory}
    loop: [dl, vendor, out]
    check_mode: false

  # download one file; the checksum can be a value or a URL
  - get_url:
      url: '{{ base }}/tool.tar.gz'
      dest: dl/tool.tar.gz
      checksum: 'sha256:{{ base }}/sha256sums.txt'

  # download and extract in one task; skip when it is already there
  - unarchive:
      src: '{{ base }}/tool.zip'
      dest: '{{ playbook_dir }}/vendor'
      remote_src: true
      creates: vendor/pkg/a.txt

  # extract a file that is on disk
  - unarchive: {src: dl/tool.tar.gz, dest: '{{ playbook_dir }}/vendor', remote_src: true}

  # pack a folder
  - archive: {path: vendor/pkg, dest: out/pkg.tar.gz, format: gz}

  # clone a repo at a tag
  - git: {repo: 'https://example.com/lib.git', dest: deps/lib, version: v1.2.3}
```

- `uri` sends `GET` by default. Set `method`, `body`, `body_format: json`,
  and `headers` for other calls. `status_code` is a list of the statuses
  that pass.
- `uri` is skipped in `--check`. A `GET` only reads, so add
  `check_mode: false` to it. `get_url` reports in a preview what it would
  download.
- `get_url`, `unarchive`, and `archive` do not make the target folder.
  Make it first with `file: {state: directory}`.
- `unarchive` warns about a relative `dest`. Use
  `'{{ playbook_dir }}/dir'`: in `ap`, `playbook_dir` is the current
  folder.
- `unarchive` reads `src` from the current folder. Add `remote_src: true`
  for a URL, and for a file that an earlier task downloaded.
- Use `creates` on `unarchive` with a URL. Without it, each run downloads
  the archive again to compare it with the files on disk.
- `git` with `depth: 1` and a tag fails on the second run. Leave out
  `depth`, or add `update: false`. With `update: false`, a new `version`
  is not checked out.
- `fetch` pulls a file from a remote host. `ap` runs on `localhost`, so
  `copy: {src: a, dest: b}` does the same with less output.
- In a preview, a task that needs a file from an earlier download fails:
  `Source ... does not exist`. That is expected. Apply, or run the
  download with `check_mode: false`.

### Official examples

`ansible-doc <module>` shows all the arguments and an EXAMPLES section.
The same text is on
https://docs.ansible.com/projects/ansible-core/devel/collections/index_module.html.
The examples manage servers: `/etc` files, `owner`, `group`, `become`.
For edits in a repo:

- Keep the edit patterns: `regexp`, `search_string`, `insertafter`,
  `backrefs`, `after` and `before`, `validate`, markers, `loop`.
- Leave out `owner`, `group`, SELinux arguments, and `become`.
- Leave out `backup: true`. It leaves extra files in the repo; `git`
  keeps the old version.
- Use the module short name (`lineinfile`), as in this file. It costs
  fewer tokens than `ansible.builtin.lineinfile`.

## Traps

| Trap | Do this |
|---|---|
| An unquoted heredoc tag | `<<'YML'`, always |
| `key: a: b` in YAML | quote the value: `line: 'PORT: 1'` |
| A value that starts with `{{` | quote it: `path: '{{ item.path }}'` |
| `contains` without `read_whole_file` | it matches only at line start |
| `replace` matches its own output | anchor the regexp, or a lookahead |
| A `blockinfile` marker without `{mark}` | `marker: '# {mark} ap: name'` |
| `#` markers in Markdown or Go | use a comment of that file type |
| A `lineinfile` regexp with no match | it appends; or `backrefs: true` |
| `Changed 0` where you expected more | nothing matched; read `--diff` |
| A warning after `find` | the path is wrong; nothing was edited |
| A missing target folder | `file: {path: d, state: directory}` first |
| `uri` skipped in `--check` | `check_mode: false` on a `GET` |
| A preview fails after a download | expected; the file is not there yet |
| `git` with `depth` and a tag | leave out `depth`, or `update: false` |
| `failed 1` with exit status 0 | `rescue` caught the failure |
| `register: on` (or `yes`, `no`, `off`) | YAML reads a boolean; pick a word |
| `{{ x }}` in text to write, as it is | mark the value `!unsafe` |
| `\1` before a digit, as in `\18080` | write `\g<1>8080` |
| Escaping a path or a URL in a regexp | `search_string`: literal text |
| `find` `excludes: vendor` | it skips names only; `rejectattr` |
| `(?m)` in `before` of `replace` | put it only in `after` |
| `failed_when` with an unclear message | `register`, then `assert` |
| `become` or a password prompt | MUST NOT: `ap` cannot answer prompts |

## Subagents and harnesses

- One `ap` call is one Bash call. Put related edits in one batch.
- The output is short and stable. A subagent MAY return the `ap` output
  as its report, with one line that says what the batch did.
- When you brief a subagent, tell it to read this file. Give it the
  batch, or the files and the rule, and the `assert` that proves the
  result.
- MUST NOT use `--step`, `--ask-become-pass`, `become`, or `pause`.
- A long batch, such as one with `npm ci`, can pass the default Bash
  timeout. Set a longer timeout on the Bash call.

## Change the tool

| File | Holds |
|---|---|
| `.agents/ap.py` | the command: config, stdin, runs from the current folder |
| `.agents/ansible.cfg` | the Ansible settings for `ap` |
| `.agents/ansible_callback_plugins/agent_md.py` | the report format |

`ap.py` changes some internals of Ansible (`Playbook.load`, `DataLoader`),
as its comments explain. After you upgrade Ansible, run a batch that edits
a relative path. If the modules run in the wrong folder, relative paths
fail with "does not exist".
