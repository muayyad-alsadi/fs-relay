// The admin page. Every link to a file or a directory comes from the server.
// File names go into the page as text only.
const $ = (id) => document.getElementById(id);
const REFRESH_MS = 10_000;
const TRANSPORTS = { ws: "WebSocket", join: "POST" };

let namespaces = [];
let listing = null;
let refreshTimer = 0;
let opening = 0;
let uploading = false;

class SignedOut extends Error {}

async function call(url, options) {
  const res = await fetch(url, options);
  if (res.status === 401) throw new SignedOut("Sign in again.");
  if (!res.ok) throw new Error((await res.text()).trim() || `The server answered ${res.status}.`);
  return res;
}

// guard runs one action and shows its failure.
async function guard(action) {
  try {
    await action();
  } catch (err) {
    if (err instanceof SignedOut) {
      showSignIn(err.message);
      return;
    }
    say(explain(err));
  }
}

function explain(err) {
  return err instanceof TypeError ? "The server does not answer." : err.message;
}

function say(text) {
  $("note").textContent = text;
}

function element(tag, text, className = "") {
  const el = document.createElement(tag);
  el.textContent = text;
  el.className = className;
  return el;
}

function link(text, href) {
  const a = element("a", text);
  a.href = href;
  return a;
}

// pageLink turns a list call into an address of this page, so that the back
// button and a bookmark work.
function pageLink(href) {
  return "#" + href.split("?")[1];
}

function showSignIn(text) {
  clearInterval(refreshTimer);
  $("admin").hidden = true;
  $("signin").hidden = false;
  $("signin-note").textContent = text;
  $("token").focus();
}

async function start() {
  await loadNamespaces();
  $("signin").hidden = true;
  $("admin").hidden = false;
  clearInterval(refreshTimer);
  refreshTimer = setInterval(() => document.hidden || guard(loadNamespaces), REFRESH_MS);
  await guard(openPage);
}

function currentNamespace() {
  return new URLSearchParams(location.hash.slice(1)).get("ns") || namespaces[0]?.name || "";
}

async function loadNamespaces() {
  namespaces = await (await call("/ui/api/namespaces")).json();
  const select = $("namespace");
  const names = namespaces.map((ns) => ns.name);
  if (names.join() !== [...select.options].map((o) => o.value).join()) {
    select.replaceChildren(...names.map((name) => new Option(name, name)));
  }
  select.value = currentNamespace();
  showMounts();
}

function showMounts() {
  const mounts = namespaces.find((ns) => ns.name === currentNamespace())?.clients ?? [];
  $("mounts-none").hidden = mounts.length > 0;
  $("mounts").replaceChildren(...mounts.map((m) => {
    const row = element("li", "");
    row.append(element("code", m.id), element("span", TRANSPORTS[m.transport], "tag"));
    return row;
  }));
}

// openPage shows the directory in the address. Only the newest call may
// change the page: a slower answer for another directory is dropped.
async function openPage() {
  const mine = ++opening;
  say("");
  $("up").disabled = true;
  if (namespaces.length === 0) {
    clearListing();
    say("There is no namespace yet. Create a directory inside the data directory on the server.");
    return;
  }
  // The address names the namespace from here on, so a new namespace that
  // sorts first does not change which one is open.
  if (!location.hash.slice(1)) history.replaceState(null, "", pageLink(namespaces[0].href));
  const query = location.hash.slice(1);
  $("namespace").value = currentNamespace();
  showMounts();
  clearListing();
  try {
    const page = await (await call("/ui/api/list?" + query)).json();
    if (mine === opening) showListing(page);
  } catch (err) {
    if (mine !== opening && !(err instanceof SignedOut)) return;
    showWayBack();
    throw err;
  }
}

// showWayBack links to the top of the namespace, for example when the
// directory in the address is gone.
function showWayBack() {
  const ns = namespaces.find((n) => n.name === currentNamespace());
  if (ns) $("crumbs").replaceChildren(link(ns.name, pageLink(ns.href)));
}

function allowUpload() {
  $("pick").disabled = uploading || !listing;
}

function clearListing() {
  listing = null;
  allowUpload();
  $("rows").replaceChildren();
  $("crumbs").replaceChildren();
  $("empty").hidden = true;
  $("more").hidden = true;
}

function showListing(page) {
  listing = page;
  allowUpload();
  $("rows").replaceChildren();
  $("up").disabled = page.crumbs.length < 2;
  $("crumbs").replaceChildren(...page.crumbs.map((c) => link(c.name, pageLink(c.href))));
  $("crumbs").lastElementChild.setAttribute("aria-current", "page");
  $("empty").hidden = page.items.length > 0;
  $("more").disabled = false;
  addRows(page);
}

function addRows(page) {
  $("rows").append(...page.items.map(row));
  $("more").hidden = !page.next;
}

function row(item) {
  const tr = document.createElement("tr");
  const name = element("td", "", item.kind);
  name.append(itemName(item));
  tr.append(name, element("td", item.kind === "file" ? size(item.size) : "", "num"), changed(item.mtime));
  return tr;
}

function itemName(item) {
  if (item.kind === "dir") return link(item.name + "/", pageLink(item.href));
  if (item.kind === "file") return link(item.name, item.href);
  return element("span", `${item.name} (${item.kind === "link" ? "link" : "special file"})`, "soft");
}

function changed(mtime) {
  const td = element("td", "", "time");
  const time = element("time", new Date(mtime).toLocaleString());
  time.dateTime = mtime;
  td.append(time);
  return td;
}

function size(bytes) {
  const units = ["B", "KiB", "MiB", "GiB", "TiB"];
  let i = 0;
  while (bytes >= 1024 && i < units.length - 1) {
    bytes /= 1024;
    i++;
  }
  return `${i ? bytes.toFixed(1) : bytes} ${units[i]}`;
}

async function showMore() {
  const from = listing;
  if (!from || from.loading) return;
  from.loading = true;
  $("more").disabled = true;
  try {
    const page = await (await call(from.next)).json();
    if (listing !== from) return;
    from.next = page.next;
    addRows(page);
  } finally {
    from.loading = false;
    if (listing === from) $("more").disabled = false;
  }
}

// upload asks before it sends, so a refused file does not cross the network.
async function upload(file) {
  const target = listing;
  const url = `${target.upload}&name=${encodeURIComponent(file.name)}`;
  const replace = await nameTaken(url);
  if (replace && !(await askReplace(file.name))) return;
  await send(replace ? url + "&replace=1" : url, file);
  if (listing === target) await openPage();
  say(`${file.name} is stored.`);
}

// nameTaken is false only when the server finds nothing. A link, a directory,
// or a file that the server may not read also takes the name.
async function nameTaken(url) {
  const res = await fetch(url, { method: "HEAD" });
  if (res.status === 401) throw new SignedOut("Sign in again.");
  if (res.status >= 500) throw new Error(`The server answered ${res.status}.`);
  return res.status !== 404;
}

function askReplace(name) {
  const dialog = $("replace");
  $("replace-text").textContent = `${name} is already in this directory. Replace it? You cannot undo this.`;
  dialog.returnValue = "no";
  dialog.showModal();
  return new Promise((done) => {
    dialog.addEventListener("close", () => done(dialog.returnValue === "yes"), { once: true });
  });
}

// send uses XMLHttpRequest because fetch does not report upload progress.
function send(url, file) {
  showProgress(file.name, 0);
  return new Promise((done, fail) => {
    const xhr = new XMLHttpRequest();
    xhr.open("PUT", url);
    xhr.upload.onprogress = (e) => showProgress(file.name, e.loaded / (e.total || 1));
    xhr.onerror = () => fail(new Error("The connection was lost. The file may be stored or not. Look in the directory before you try again."));
    xhr.onload = () => {
      if (xhr.status === 201) done();
      else if (xhr.status === 401) fail(new SignedOut("Sign in again."));
      else fail(new Error(xhr.responseText.trim()));
    };
    xhr.send(file);
  }).finally(() => { $("progress").hidden = true; });
}

function showProgress(name, part) {
  $("progress").hidden = false;
  $("progress-bar").value = part;
  $("progress-text").textContent = `${name}: ${Math.floor(part * 100)}%`;
}

async function signIn(event) {
  event.preventDefault();
  const res = await fetch("/ui/login", { method: "POST", body: JSON.stringify({ token: $("token").value.trim() }) });
  if (!res.ok) {
    $("signin-note").textContent = res.status === 401 ? "This is not the admin token." : "The server refused the request.";
    return;
  }
  $("token").value = "";
  await start();
}

$("signin-form").addEventListener("submit", (e) => signIn(e).catch((err) => {
  $("signin-note").textContent = explain(err);
}));
$("signout").addEventListener("click", () => guard(async () => {
  await call("/ui/logout", { method: "POST" });
  showSignIn("");
}));
$("namespace").addEventListener("change", (e) => {
  location.hash = pageLink(namespaces.find((ns) => ns.name === e.target.value).href);
});
$("up").addEventListener("click", () => { location.hash = pageLink(listing.crumbs.at(-2).href); });
$("more").addEventListener("click", () => guard(showMore));
$("pick").addEventListener("click", () => $("file").click());
$("file").addEventListener("change", (e) => {
  const [file] = e.target.files;
  if (!file || !listing) return;
  uploading = true;
  allowUpload();
  guard(() => upload(file)).finally(() => {
    e.target.value = "";
    uploading = false;
    allowUpload();
  });
});
window.addEventListener("hashchange", () => $("admin").hidden || guard(openPage));

start().catch((err) => showSignIn(err instanceof SignedOut ? "" : explain(err)));
