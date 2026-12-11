"use strict";
// vid2text app: a small single-page interface for the built-in local server.

// let element.append() skip null/false so optional parts can be written inline
const nativeAppend = Element.prototype.append;
Element.prototype.append = function (...a) { return nativeAppend.apply(this, a.filter((x) => x != null && x !== false)); };
const $ = (s, el = document) => el.querySelector(s);
const main = $("#main");
let info = null;          // /api/info
let pollTimer = null;     // per-view refresh
let leaveCheck = null;    // returns a message if the view has unsaved work

// ---------- helpers ----------
function h(tag, attrs = {}, ...kids) {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs || {})) {
    if (v === false || v == null) continue;
    if (k === "class") el.className = v;
    else if (k.startsWith("on")) el.addEventListener(k.slice(2), v);
    else if (k === "html") el.innerHTML = v;
    else el.setAttribute(k, v === true ? "" : v);
  }
  for (const c of kids.flat()) {
    if (c == null || c === false) continue;
    el.append(c instanceof Node ? c : document.createTextNode(String(c)));
  }
  return el;
}
function svg(tag, attrs = {}) {
  const el = document.createElementNS("http://www.w3.org/2000/svg", tag);
  for (const [k, v] of Object.entries(attrs)) el.setAttribute(k, v);
  return el;
}
async function api(path, opts = {}) {
  const o = { method: opts.method || (opts.body !== undefined ? "POST" : "GET"), headers: { "X-V2T": "1" } };
  if (opts.body !== undefined) { o.body = JSON.stringify(opts.body); o.headers["Content-Type"] = "application/json"; }
  const r = await fetch("/api/" + path, o);
  const ct = r.headers.get("Content-Type") || "";
  const data = ct.includes("json") ? await r.json() : await r.text();
  if (!r.ok) throw new Error((data && data.error) || data || r.statusText);
  return data;
}
function toast(msg, bad = false, ms = 3500) {
  const t = $("#toast");
  t.textContent = msg;
  t.className = "toast" + (bad ? " bad" : "");
  clearTimeout(toast.timer);
  toast.timer = setTimeout(() => t.classList.add("hidden"), bad ? Math.max(ms, 7000) : ms);
}
const enc = (id) => encodeURIComponent(id);
const fileURL = (id, rel) => `/api/runs/${enc(id)}/file/${rel.split("/").map(encodeURIComponent).join("/")}`;
const thumbURL = (id, rel, w = 400, bust = "") => `/api/runs/${enc(id)}/thumb/${rel.split("/").map(encodeURIComponent).join("/")}?w=${w}${bust ? "&v=" + bust : ""}`;
function ago(t) {
  const s = (Date.now() - new Date(t)) / 1000;
  if (!isFinite(s) || s < 0) return "";
  if (s < 60) return "just now";
  if (s < 3600) return Math.round(s / 60) + " min ago";
  if (s < 86400) return Math.round(s / 3600) + " h ago";
  return new Date(t).toLocaleDateString();
}
const statusStage = { "1-frames": "frames", "2-pages": "combine", "3-clean": "clean", "4-ocr": "ocr", "6-rebuilt": "rebuild", pdf: "pdf", proof: "proof", qa: "qa" };
const stageNames = { frames: "Reading the video", combine: "Building pages", clean: "Cleaning up", ocr: "Reading the text", pdf: "Making the searchable PDF", proof: "Making proof sheets", rebuild: "Rebuilding pages", qa: "Quality checks" };
function statusBadge(sum) {
  const st = sum.status || {};
  if (sum.running) return h("span", { class: "badge run" }, "working");
  if (st.state === "failed") return h("span", { class: "badge bad" }, "stopped");
  if (st.state === "stopped") return h("span", { class: "badge warn" }, "interrupted");
  if (st.state === "finished") return h("span", { class: "badge ok" }, "done");
  return h("span", { class: "badge" }, "not started");
}
function missingTools() {
  return info ? info.tools.filter((t) => t.Required && !t.Found) : [];
}

// ---------- app frame ----------
setInterval(() => fetch("/api/ping", { headers: { "X-V2T": "1" } }).catch(() => {}), 5000);
fetch("/api/ping", { headers: { "X-V2T": "1" } });
// tell the program when the window closes, so it can quit (a reload pings again)
window.addEventListener("pagehide", () => navigator.sendBeacon("/api/bye"));

async function refreshInfo() {
  try { info = await api("info"); } catch (e) { return; }
  const miss = missingTools();
  $("#setupLink").classList.toggle("attn", miss.length > 0);
  $("#setupLink").textContent = miss.length ? "Setup needed" : "Setup";
  const b = $("#busy");
  const jobs = (info.running || []).map((j) => j === "_setup" ? "setting up helpers" : j === "_models" ? "downloading model" : j);
  b.textContent = jobs.length ? "Working: " + jobs.join(", ") : "";
  b.classList.toggle("hidden", !jobs.length);
}
setInterval(refreshInfo, 4000);

window.addEventListener("beforeunload", (e) => {
  if (leaveCheck && leaveCheck()) { e.preventDefault(); e.returnValue = ""; }
});
let lastHash = location.hash;
window.addEventListener("hashchange", () => {
  if (leaveCheck) {
    const msg = leaveCheck();
    if (msg && !confirm(msg)) { history.replaceState(null, "", lastHash); return; }
  }
  lastHash = location.hash;
  route();
});

async function route() {
  clearInterval(pollTimer); pollTimer = null; leaveCheck = null;
  document.onkeydown = null;
  const parts = location.hash.replace(/^#\/?/, "").split("/").map(decodeURIComponent);
  if (!info) await refreshInfo();
  main.innerHTML = "";
  try {
    if (parts[0] === "p" && parts[2] === "edit") await viewEditor(parts[1], +parts[3]);
    else if (parts[0] === "p") await viewProject(parts[1], parts[2] || "pages");
    else if (parts[0] === "setup") await viewSetup();
    else if (parts[0] === "help") viewHelp();
    else if (parts[0] === "new") await viewHome(parts.slice(1).join("/"));
    else await viewHome();
  } catch (e) {
    main.append(h("div", { class: "card" }, h("h2", {}, "Something went wrong"), h("p", {}, e.message), h("a", { href: "#/" }, "Back to projects")));
  }
}

// ---------- drag and drop a video anywhere ----------
let dragDepth = 0;
const hasFiles = (e) => e.dataTransfer && [...e.dataTransfer.types].includes("Files");
document.addEventListener("dragenter", (e) => { if (!hasFiles(e)) return; dragDepth++; $("#dropHint").classList.remove("hidden"); });
document.addEventListener("dragleave", () => { if (--dragDepth <= 0) { dragDepth = 0; $("#dropHint").classList.add("hidden"); } });
document.addEventListener("dragover", (e) => { if (hasFiles(e)) e.preventDefault(); });
document.addEventListener("drop", (e) => {
  if (!hasFiles(e)) return;
  e.preventDefault(); dragDepth = 0; $("#dropHint").classList.add("hidden");
  const f = e.dataTransfer.files[0];
  if (f) uploadVideo(f);
});

function uploadVideo(file) {
  location.hash = "#/";
  setTimeout(() => {
    const box = $("#newBox");
    if (!box) return;
    box.innerHTML = "";
    const bar = h("div", { class: "progress" }, h("div"));
    const label = h("div", { class: "muted small" }, "Copying the video into the app…");
    box.append(h("h2", {}, file.name), bar, label);
    const x = new XMLHttpRequest();
    x.open("POST", "/api/upload?name=" + encodeURIComponent(file.name));
    x.setRequestHeader("X-V2T", "1");
    x.upload.onprogress = (e) => {
      if (e.lengthComputable) {
        bar.firstChild.style.width = (100 * e.loaded / e.total).toFixed(1) + "%";
        label.textContent = `Copying the video into the app… ${(e.loaded / 1e6).toFixed(0)} of ${(e.total / 1e6).toFixed(0)} MB`;
      }
    };
    x.onload = () => {
      let d = {};
      try { d = JSON.parse(x.responseText); } catch (_) {}
      if (x.status !== 200) { toast(d.error || "Upload failed", true); route(); return; }
      showNewOptions(d.path);
    };
    x.onerror = () => { toast("Upload failed", true); route(); };
    x.send(file);
  }, 50);
}

// ---------- home ----------
async function viewHome(prefill) {
  const miss = missingTools();
  if (miss.length) {
    main.append(h("div", { class: "card" },
      h("div", { class: "row spread" },
        h("div", {}, h("h2", {}, "One-time setup needed"),
          h("div", { class: "muted" }, "vid2text uses two free helper programs that are not installed yet: ",
            h("b", {}, miss.map((t) => t.Name).join(", ")), ".")),
        h("a", { class: "btn primary big", href: "#/setup" }, "Set up now"))));
  }
  const box = h("div", { class: "card", id: "newBox" });
  main.append(box);
  renderNewBox(box);

  const list = h("div", { class: "projects" });
  main.append(h("div", { class: "row spread" }, h("h2", {}, "Projects"), h("span", { class: "muted small" }, info ? "Kept in " + info.runs_dir : "")), list);
  async function load() {
    let runs = [];
    try { runs = (await api("runs")) || []; } catch (e) { return; }
    list.innerHTML = "";
    if (!runs.length) list.append(h("div", { class: "muted" }, "No projects yet. Choose a video above to start."));
    for (const r of runs) {
      const st = r.status || {};
      const th = h("div", { class: "th" });
      if (r.thumb) th.style.backgroundImage = `url("${thumbURL(r.id, r.thumb, 460)}")`;
      list.append(h("a", { class: "proj", href: "#/p/" + enc(r.id) }, th,
        h("div", { class: "meta" },
          h("div", { class: "name", title: r.name }, r.name),
          h("div", { class: "row spread small" },
            h("span", { class: "muted" }, r.pages ? r.pages + " pages" : "", " ", ago(r.modified)),
            statusBadge(r)),
          r.running && st.total ? h("div", { class: "muted small" }, (stageNames[statusStage[st.stage]] || st.stage) + ` ${st.done}/${st.total}`) : null)));
    }
  }
  await load();
  pollTimer = setInterval(load, 4000);
  if (prefill) showNewOptions(prefill);
}

function renderNewBox(box) {
  box.innerHTML = "";
  const choose = h("button", { class: "primary big", onclick: pick }, "Choose video…");
  const fileInput = h("input", { type: "file", accept: "video/*,.mkv,.mov,.mp4,.avi,.webm", class: "hidden", onchange: () => fileInput.files[0] && uploadVideo(fileInput.files[0]) });
  box.append(h("div", { class: "drop" },
    h("div", { class: "icon" }, "⬆"),
    h("h2", {}, "Start a new project"),
    h("p", { class: "muted" }, "Pick a screen recording of a document being scrolled, or drag the video into this window."),
    h("div", { class: "row", style: "justify-content:center" }, choose, fileInput)));
  async function pick() {
    choose.disabled = true;
    try {
      const r = await api("pick-video", { method: "POST" });
      if (r.path) showNewOptions(r.path);
    } catch (e) {
      fileInput.click(); // no system dialog: use the browser's
    } finally { choose.disabled = false; }
  }
}

function showNewOptions(path) {
  const box = $("#newBox");
  if (!box) return;
  box.innerHTML = "";
  const name = path.split(/[\\/]/).pop().replace(/\.[^.]+$/, "");
  const f = {
    name: h("input", { type: "text", value: name, style: "width:100%" }),
    paper: h("select", {}, h("option", { value: "auto" }, "Work it out from the page shape"), h("option", { value: "letter" }, "US Letter"), h("option", { value: "a4" }, "A4")),
    best: h("input", { type: "checkbox", checked: true }),
    color: h("input", { type: "checkbox" }),
    darken: h("input", { type: "checkbox", checked: true }),
    small: h("input", { type: "checkbox" }),
    cpu: cpuSelect(localStorage.getItem("cpu")),
    method: h("select", {}, h("option", { value: "auto" }, "Automatic (recommended)"), h("option", { value: "superres" }, "Always combine frames for sharper text"), h("option", { value: "stitch" }, "Always use the plain stitch")),
  };
  const start = h("button", { class: "primary big", onclick: go }, "Start");
  box.append(
    h("div", { class: "row spread" }, h("h2", {}, "New project"), h("button", { onclick: () => renderNewBox(box) }, "Cancel")),
    h("div", { class: "muted small", style: "margin-bottom:10px;word-break:break-all" }, path),
    h("label", { class: "field" }, h("span", {}, "Project name"), f.name),
    h("div", { class: "opts" },
      h("label", { class: "field" }, h("span", {}, "Paper size"), f.paper),
      h("label", { class: "field" }, h("span", {}, "Sharpening"), f.method),
      h("label", { class: "field" }, h("span", {}, "Computer use while working"), f.cpu),
      h("label", { class: "opt" }, f.best, h("div", {}, "Higher-accuracy text reading", h("div", { class: "muted small" }, info && !info.best_model ? "Downloads a 15 MB model the first time." : "Slower, makes fewer mistakes."))),
      h("label", { class: "opt" }, f.darken, h("div", {}, "Darken faint text", h("div", { class: "muted small" }, "Strengthens light or thin lines of print."))),
      h("label", { class: "opt" }, f.color, h("div", {}, "Keep colour", h("div", { class: "muted small" }, "For documents with colour photos or highlights."))),
      h("label", { class: "opt" }, f.small, h("div", {}, "Also make a smaller PDF", h("div", { class: "muted small" }, "Easier to email; slightly lower picture quality.")))),
    h("div", { class: "row", style: "margin-top:12px" }, start,
      missingTools().length ? h("span", { class: "tool-bad" }, "Finish the setup first.") : null));
  async function go() {
    start.disabled = true;
    try {
      const r = await api("runs", { body: { input: path, name: f.name.value.trim(), paper: f.paper.value, best: f.best.checked, color: f.color.checked, darken: f.darken.checked, small: f.small.checked, method: f.method.value, cpu: f.cpu.value, lang: "eng" } });
      localStorage.setItem("cpu", f.cpu.value);
      location.hash = "#/p/" + enc(r.id);
    } catch (e) { toast(e.message, true); start.disabled = false; }
  }
}

const cpuSelect = (v) => h("select", {}, [["light", "Light: leaves most of the computer free (slowest)"], ["balanced", "Balanced: about half the computer"], ["full", "Full speed: uses the whole computer"]].map(([k, t]) => h("option", { value: k, selected: (v || "balanced") === k }, t)));

// ---------- setup ----------
async function viewSetup() {
  await refreshInfo();
  const card = h("div", { class: "card" });
  main.append(card);
  const logBox = h("pre", { class: "log hidden" });
  const draw = () => {
    card.innerHTML = "";
    const miss = missingTools();
    const t = h("table", { class: "t" }, h("tr", {}, h("th", {}, "Program"), h("th", {}, "What for"), h("th", {}, "Status")));
    for (const x of info.tools) {
      t.append(h("tr", {}, h("td", {}, h("b", {}, x.Name)), h("td", {}, x.Why),
        h("td", {}, x.Found ? h("span", {}, h("span", { class: "tool-ok" }, "✓ found "), h("span", { class: "muted small" }, x.Path))
          : h("span", { class: x.Required ? "tool-bad" : "muted" }, x.Required ? "✗ missing" : "not installed (optional)"))));
    }
    t.append(h("tr", {}, h("td", {}, h("b", {}, "English model (best)")), h("td", {}, "higher-accuracy text reading"),
      h("td", {}, info.best_model ? h("span", { class: "tool-ok" }, "✓ downloaded") : h("button", { class: "sm", onclick: getModel }, "Download (15 MB)"))));
    const busy = (info.running || []).some((j) => j === "_setup" || j === "_models");
    const how = { windows: "Downloads ffmpeg (about 100 MB) and the Tesseract installer from GitHub and puts them in the tools folder next to vid2text. Windows may ask for permission to run the Tesseract installer.",
      darwin: "Installs ffmpeg and Tesseract with Homebrew (brew.sh). If you don't have Homebrew, install it first.",
      linux: "Install them with your package manager, e.g. sudo apt install ffmpeg tesseract-ocr" }[info.os] || "";
    card.append(h("h2", {}, "Helper programs"), t,
      h("div", { class: "row", style: "margin-top:14px" },
        miss.length ? h("button", { class: "primary big", disabled: busy, onclick: setup }, busy ? "Working…" : "Set up automatically") : h("span", { class: "tool-ok" }, "Everything needed is installed."),
        h("button", { onclick: async () => { await refreshInfo(); draw(); } }, "Check again")),
      miss.length ? h("p", { class: "muted small" }, how) : null,
      logBox,
      h("p", { class: "muted small" }, "Programs are looked for in the tools folder next to vid2text, in its tools\\tesseract and tools\\ffmpeg\\bin folders, in C:\\Program Files\\Tesseract-OCR, and on the system PATH."),
      h("p", { class: "muted small" }, `vid2text ${info.version} · projects in ${info.runs_dir} · models in ${info.model_dir}`));
  };
  async function setup() {
    try { await api("setup", { method: "POST" }); } catch (e) { toast(e.message, true); }
    await refreshInfo(); draw();
  }
  async function getModel() {
    try { await api("models", { method: "POST" }); } catch (e) { toast(e.message, true); }
    await refreshInfo(); draw();
  }
  draw();
  let wasBusy = false;
  pollTimer = setInterval(async () => {
    const lines = await api("syslog").catch(() => null);
    if (lines && lines.length) {
      logBox.classList.remove("hidden");
      const txt = lines.join("\n");
      if (logBox.textContent !== txt) { logBox.textContent = txt; logBox.scrollTop = logBox.scrollHeight; }
    }
    await refreshInfo();
    const busy = (info.running || []).some((j) => j === "_setup" || j === "_models");
    if (busy !== wasBusy) { wasBusy = busy; const keep = logBox; draw(); keep.scrollTop = keep.scrollHeight; }
  }, 1500);
}

// ---------- help ----------
function viewHelp() {
  main.append(h("div", { class: "card help", html: `
<h2>How it works</h2>
<ol>
<li><b>Record</b> the document scrolling slowly and steadily on screen (any screen recorder, 1080p or better). Pause briefly at the top and bottom.</li>
<li><b>Start a project</b>: choose the video or drag it into this window. The app reads the video, joins the frames into pages, sharpens and cleans them, reads the text, and makes PDFs.</li>
<li><b>Look at the pages</b> in the project's Pages tab. Switch between the cleaned scan, the rebuilt page, and the overlay check (red = only in the rebuild, blue = only in the scan).</li>
<li><b>Proofread</b> a page to fix wrong words, styles (heading, side note…), or lines that should stay as pictures. Press <b>Save &amp; rebuild</b> to update the rebuilt PDF.</li>
</ol>
<h3>What you get (Results tab, or the output folder)</h3>
<ul>
<li><b>name.pdf</b>: the cleaned pages with hidden text, so you can search, select and copy.</li>
<li><b>name-rebuilt.pdf</b>: the document typeset again as real text, with drawings and photos kept as pictures.</li>
<li><b>name.txt</b>: all the recognised text.</li>
</ul>
<h3>Tips</h3>
<ul>
<li>If page breaks land in the wrong place, the gaps between pages in the video may be too small; try Settings → minimum gap.</li>
<li>Redo a step by hovering over it in the project's progress bar and choosing “redo from here”. Later steps are redone too.</li>
<li>Edits made in the app are stored in the project's 5-corrections folder, so you can also edit them in a text editor.</li>
<li>Keys in the proofreader: <kbd>Ctrl</kbd>+<kbd>S</kbd> save, <kbd>Enter</kbd> next line, <kbd>Alt</kbd>+<kbd>↑</kbd>/<kbd>↓</kbd> previous/next line, <kbd>Alt</kbd>+<kbd>D</kbd> delete line.</li>
</ul>
<p class="muted small">Everything stays on this computer. The app only goes online when you ask it to download a helper program or model.</p>` }));
}

// ---------- project ----------
async function viewProject(id, tab) {
  let d = await api("runs/" + enc(id));
  const head = h("div", { class: "card" });
  const body = h("div");
  main.append(head, body);
  let sig = "";
  let pageView = sessionStorage.getItem("pageView") || "clean";

  function drawHead() {
    const s = d.summary, st = s.status || {};
    head.innerHTML = "";
    const active = s.running ? statusStage[st.stage] : null;
    const stages = h("div", { class: "stages" });
    for (const x of d.stages) {
      const cls = "stage" + (x.Done ? " done" : "") + (x.Key === active ? " active" : "");
      stages.append(h("div", { class: cls },
        h("div", { class: "dot" }, x.Done ? "✓" : ""),
        h("div", { class: "lbl" }, x.Label),
        !s.running ? h("div", { class: "redo", onclick: () => redo(x.Key, x.Label) }, "redo from here") : null));
    }
    let line = null;
    if (s.running) {
      const pct = st.total ? 100 * st.done / st.total : 0;
      line = h("div", {}, h("div", { class: "row spread small" },
        h("span", {}, (stageNames[active] || "Working") + "…", st.total > 1 ? (active === "frames" ? ` frame ${st.done} of about ${st.total}` : ` ${st.done} of ${st.total}`) : ""),
        h("button", { class: "sm danger", onclick: cancel }, "Stop")),
        h("div", { class: "progress", style: "margin-top:6px" }, h("div", { style: `width:${pct}%` })));
    } else if (st.state === "failed") {
      line = h("div", { class: "tool-bad" }, "Stopped: " + (st.error || "unknown error"), " ",
        h("button", { class: "sm", onclick: () => start("all") }, "Try again"), " ",
        h("a", { href: `#/p/${enc(id)}/log` }, "see the log"));
    } else if (st.state === "stopped" || (!st.state && !d.stages.every((x) => x.Done))) {
      line = h("div", { class: "row" }, h("span", { class: "muted" }, "Not finished."), h("button", { class: "sm primary", onclick: () => start("all") }, "Continue"));
    }
    head.append(
      h("div", { class: "row spread" },
        h("div", {}, h("h1", {}, s.name), h("div", { class: "muted small", style: "word-break:break-all" }, s.input)),
        h("div", { class: "row" },
          s.outputs && s.outputs.length ? h("button", { class: "primary", onclick: () => openDir("output") }, "Open results folder") : null,
          h("button", { onclick: () => openDir("") }, "Project folder"),
          h("button", { class: "danger", onclick: del, disabled: s.running }, "Delete"))),
      stages, line);
  }

  function drawBody() {
    body.innerHTML = "";
    const tabs = [["pages", "Pages"], ["results", "Results"], ["log", "Log"], ["settings", "Settings"]];
    body.append(h("div", { class: "tabs" }, tabs.map(([k, l]) => h("a", { href: `#/p/${enc(id)}/${k}`, class: k === tab ? "on" : "" }, l))));
    if (tab === "pages") drawPages();
    else if (tab === "results") drawResults();
    else if (tab === "log") drawLog();
    else if (tab === "settings") drawSettings();
  }

  function drawPages() {
    if (!d.pages || !d.pages.length) {
      body.append(h("div", { class: "muted" }, d.summary.running ? "Pages appear here once they are built." : "No pages yet."));
      return;
    }
    const views = [["clean", "Cleaned"], ["combined", "Before cleanup"], ["rebuilt", "Rebuilt"], ["overlay", "Overlay check"]];
    const segs = h("div", { class: "segs" }, views.map(([k, l]) => h("button", { class: k === pageView ? "on" : "", onclick: () => { pageView = k; sessionStorage.setItem("pageView", k); drawBody(); } }, l)));
    const ocrDone = d.stages.find((x) => x.Key === "ocr").Done;
    body.append(h("div", { class: "row spread", style: "margin-bottom:12px" }, segs,
      h("span", { class: "muted small" }, pageView === "overlay" ? "Red: only in the rebuild · Blue: only in the scan · Dark: both" : "Click a page to see it larger.")));
    const grid = h("div", { class: "pages" });
    for (const p of d.pages) {
      const rel = p[pageView] || p.clean || p.combined;
      const im = h("img", { loading: "lazy", src: rel ? thumbURL(id, rel, 420, sig.length) : "", alt: "page " + p.n, onclick: () => viewer(p) });
      grid.append(h("div", { class: "pg" }, im,
        h("div", { class: "meta" },
          h("b", {}, "Page " + p.n),
          h("span", { class: "row", style: "gap:4px" },
            p.score != null ? h("span", { class: "badge " + (p.score >= 0.9 ? "ok" : p.score >= 0.75 ? "warn" : "bad"), title: "How closely the rebuilt page matches the scan" }, Math.round(p.score * 100) + "%") : null,
            p.corrected ? h("span", { class: "badge run", title: "Has corrections" }, "edited") : null),
          ocrDone ? h("a", { class: "btn sm", href: `#/p/${enc(id)}/edit/${p.n}` }, "Proofread") : null)));
    }
    body.append(grid);
  }

  function viewer(p) {
    const views = [["clean", "Cleaned"], ["combined", "Before cleanup"], ["rebuilt", "Rebuilt"], ["overlay", "Overlay"]].filter(([k]) => p[k]);
    let cur = p[pageView] ? pageView : "clean";
    const im = h("img", { onclick: () => im.classList.toggle("zoom") });
    const bar = h("div", { class: "bar" });
    const v = h("div", { class: "viewer" }, bar, h("div", { class: "img" }, im));
    const close = () => { v.remove(); document.removeEventListener("keydown", key); };
    const key = (e) => {
      if (e.key === "Escape") close();
      if (e.key === "ArrowRight" || e.key === "ArrowLeft") {
        const i = d.pages.indexOf(p) + (e.key === "ArrowRight" ? 1 : -1);
        if (d.pages[i]) { close(); viewer(d.pages[i]); }
      }
    };
    function draw() {
      bar.innerHTML = "";
      bar.append(h("b", {}, "Page " + p.n), ...views.map(([k, l]) => h("button", { class: k === cur ? "on" : "", onclick: () => { cur = k; draw(); } }, l)),
        h("span", { class: "grow" }), h("span", { class: "small", style: "opacity:.7" }, "click to zoom · ← → pages"),
        h("button", { onclick: close }, "Close"));
      im.src = thumbURL(id, p[cur], 1800, sig.length);
    }
    draw();
    document.addEventListener("keydown", key);
    document.body.append(v);
  }

  function drawResults() {
    const outs = d.summary.outputs || [];
    const desc = (n) => n.endsWith("-rebuilt.pdf") ? "Rebuilt as typeset text" : n.endsWith("-small.pdf") ? "Searchable PDF, smaller file" : n.endsWith(".pdf") ? "Searchable PDF of the cleaned pages" : n.endsWith(".txt") ? "All the recognised text" : "";
    const files = h("div", { class: "card files" }, h("h2", {}, "Results"));
    if (!outs.length) files.append(h("div", { class: "muted" }, "Nothing yet."));
    for (const n of outs) {
      files.append(h("div", { class: "row spread", style: "border-bottom:1px solid var(--line);padding:6px 0" },
        h("div", {}, h("a", { href: fileURL(id, "output/" + n), target: "_blank" }, n), h("div", { class: "muted small" }, desc(n))),
        h("a", { class: "btn sm", href: fileURL(id, "output/" + n) + "?download=1" }, "Save a copy")));
    }
    if (outs.length) files.append(h("div", { class: "row", style: "margin-top:12px" }, h("button", { onclick: () => openDir("output") }, "Open results folder")));
    body.append(files);
    const qa = (d.qa || []).filter((n) => /\.(png|jpg)$/.test(n));
    if (qa.length) {
      const g = h("div", { class: "pages" });
      for (const n of qa) g.append(h("div", { class: "pg" }, h("a", { href: fileURL(id, "qa/" + n), target: "_blank" }, h("img", { loading: "lazy", src: thumbURL(id, "qa/" + n, 420, sig.length), style: "aspect-ratio:auto;cursor:pointer" })), h("div", { class: "meta small" }, n.replace(/\.(png|jpg)$/, "").replace(/-/g, " "))));
      body.append(h("div", { class: "card" }, h("h2", {}, "Quality checks"), h("p", { class: "muted small" }, "Contact sheets of each step, close-ups before and after cleanup, and PDF spot checks."), g));
    }
    if (d.sharpness) {
      const rows = d.sharpness.trim().split("\n").map((r) => r.split(","));
      const t = h("table", { class: "t" }, h("tr", {}, rows[0].map((c) => h("th", {}, c.replace(/_/g, " ")))));
      for (const r of rows.slice(1)) t.append(h("tr", {}, r.map((c) => h("td", {}, c))));
      body.append(h("div", { class: "card" }, h("h2", {}, "Sharpness"), h("p", { class: "muted small" }, "Higher is sharper. The app keeps the combined (super-resolution) page when it is sharper than the plain stitch."), t));
    }
  }

  function drawLog() {
    const pre = h("pre", { class: "log" }, "Loading…");
    body.append(pre);
    const load = async () => {
      const t = await api(`runs/${enc(id)}/log`).catch(() => null);
      if (t == null) return;
      const atEnd = pre.scrollTop + pre.clientHeight >= pre.scrollHeight - 20;
      if (pre.textContent !== t) { pre.textContent = t || "(empty)"; if (atEnd) pre.scrollTop = pre.scrollHeight; }
    };
    load().then(() => (pre.scrollTop = pre.scrollHeight));
    drawLog.load = load;
  }

  function drawSettings() {
    const c = d.config;
    const f = {
      paper: h("select", {}, ["auto", "letter", "a4"].map((v) => h("option", { value: v, selected: c.paper === v }, { auto: "Automatic", letter: "US Letter", a4: "A4" }[v]))),
      method: h("select", {}, ["auto", "superres", "stitch"].map((v) => h("option", { value: v, selected: c.method === v }, { auto: "Automatic", superres: "Combine frames (sharper)", stitch: "Plain stitch" }[v]))),
      best: h("input", { type: "checkbox", checked: c.best }),
      darken: h("input", { type: "checkbox", checked: c.darken }),
      color: h("input", { type: "checkbox", checked: c.color }),
      small: h("input", { type: "checkbox", checked: c.small }),
      nocrop: h("input", { type: "checkbox", checked: c.no_crop }),
      lang: h("input", { type: "text", value: c.lang || "eng", size: 8 }),
      step: h("input", { type: "number", min: 0, value: c.step || 0, style: "width:90px" }),
      mingap: h("input", { type: "number", min: 0, value: c.min_gap || 0, style: "width:90px" }),
      cpu: cpuSelect(c.cpu),
      font: h("select", {}, [["", "Automatic: matches the scan"], ["serif", "Serif (Times look-alike)"], ["sans", "Sans-serif (Arial look-alike)"]].map(([k, t]) => h("option", { value: k, selected: (c.font === "auto" ? "" : c.font || "") === k }, t))),
      pageh: h("input", { type: "number", min: 0, value: c.page_height || 0, style: "width:90px" }),
    };
    const save = async () => {
      try {
        d.config = await api(`runs/${enc(id)}/settings`, { body: { ...c, paper: f.paper.value, method: f.method.value, best: f.best.checked, darken: f.darken.checked, color: f.color.checked, small: f.small.checked, no_crop: f.nocrop.checked, lang: f.lang.value.trim() || "eng", step: +f.step.value || 0, min_gap: +f.mingap.value || 0, page_height: +f.pageh.value || 0, cpu: f.cpu.value, font: f.font.value } });
        toast("Saved. Redo the steps they affect to use the new settings.");
      } catch (e) { toast(e.message, true); }
    };
    body.append(h("div", { class: "card" },
      h("h2", {}, "Settings for this project"),
      h("div", { class: "opts" },
        h("label", { class: "field" }, h("span", {}, "Paper size (Clean up)"), f.paper),
        h("label", { class: "field" }, h("span", {}, "Sharpening (Build pages)"), f.method),
        h("label", { class: "field" }, h("span", {}, "Computer use while working (takes effect on the next start)"), f.cpu),
        h("label", { class: "field" }, h("span", {}, "Typeface (Rebuild)"), f.font),
        h("label", { class: "opt" }, f.best, "Higher-accuracy text reading (Read text)"),
        h("label", { class: "opt" }, f.darken, "Darken faint text (Clean up)"),
        h("label", { class: "opt" }, f.color, "Keep colour (Clean up)"),
        h("label", { class: "opt" }, f.nocrop, "Don't crop to the paper edges (Clean up)"),
        h("label", { class: "opt" }, f.small, "Also make a smaller PDF"),
        h("label", { class: "field" }, h("span", {}, "Language code, e.g. eng, deu, fra; eng+fra for both (Read text)"), f.lang)),
      h("h3", {}, "Advanced (Read video / Build pages)"),
      h("div", { class: "opts" },
        h("label", { class: "field" }, h("span", {}, "Use every Nth frame (0 = automatic)"), f.step),
        h("label", { class: "field" }, h("span", {}, "Minimum gap between pages in pixels (0 = automatic)"), f.mingap),
        h("label", { class: "field" }, h("span", {}, "Fixed page height in pixels, if there are no gaps (0 = find gaps)"), f.pageh)),
      h("div", { class: "row", style: "margin-top:12px" }, h("button", { class: "primary", onclick: save }, "Save settings"))));
  }

  async function start(what) {
    try { await api(`runs/${enc(id)}/start`, { body: { What: what } }); await refresh(true); } catch (e) { toast(e.message, true); }
  }
  function redo(key, label) {
    const direct = ["pdf", "proof", "rebuild", "qa"].includes(key);
    if (!confirm(direct ? `Redo “${label}” now?` : `Redo “${label}” and every step after it? Earlier results of these steps are replaced.`)) return;
    start(direct ? key : "from:" + key);
  }
  async function cancel() { await api(`runs/${enc(id)}/cancel`, { method: "POST" }).catch((e) => toast(e.message, true)); }
  async function openDir(sub) { await api(`runs/${enc(id)}/open${sub ? "?sub=" + sub : ""}`, { method: "POST" }).catch((e) => toast("Could not open the folder: " + e.message, true)); }
  async function del() {
    if (!confirm(`Delete the project “${d.summary.name}” and all its files? The original video is not touched.`)) return;
    try { await api(`runs/${enc(id)}`, { method: "DELETE" }); location.hash = "#/"; } catch (e) { toast(e.message, true); }
  }
  async function refresh(force) {
    try { d = await api("runs/" + enc(id)); } catch (e) { return; }
    drawHead();
    const nsig = JSON.stringify([d.stages, d.pages, d.summary.outputs, d.qa, d.summary.running]);
    if (force || nsig !== sig) { sig = nsig; if (tab !== "settings" || force) drawBody(); }
    if (tab === "log" && drawLog.load) drawLog.load();
  }
  sig = JSON.stringify([d.stages, d.pages, d.summary.outputs, d.qa, d.summary.running]);
  drawHead(); drawBody();
  pollTimer = setInterval(() => refresh(false), 2000);
}

// ---------- proofreading editor ----------
const STYLES = [["body", "Body text"], ["heading", "Heading"], ["sidenote", "Side note"], ["toc", "Contents line"], ["pagenum", "Page number"], ["header", "Running head"], ["footer", "Footer"], ["caption", "Caption"]];

async function viewEditor(id, n) {
  const det = await api("runs/" + enc(id));
  const nums = (det.pages || []).map((p) => p.n);
  let m = await api(`runs/${enc(id)}/page/${n}`);
  let lines = m.lines.map((l) => ({ ...l }));
  let structural = [...(m.structural || [])];
  let orig = JSON.stringify(lines);
  let sel = null, mode = null, onlyCheck = false;
  const dirty = () => JSON.stringify(lines) !== orig;
  leaveCheck = () => dirty() ? "You have unsaved changes on this page. Leave without saving?" : null;

  const pi = nums.indexOf(n);
  const prev = nums[pi - 1], next = nums[pi + 1];
  const saveBtn = h("button", { class: "primary", onclick: () => save(false) }, "Save");
  const rebuildBtn = h("button", { onclick: () => save(true) }, "Save & rebuild");
  const modeLbl = h("span", { class: "small muted" });
  const tools = h("div", { class: "ed-tools" },
    h("button", { class: "sm", onclick: () => setMode(mode === "add" ? null : "add") }, "+ Add missing line"),
    h("button", { class: "sm", onclick: () => setMode(mode === "picture" ? null : "picture") }, "Mark a picture"),
    h("button", { class: "sm", onclick: () => setMode(mode === "split" ? null : "split"), title: "Split the selected line in two, e.g. where two columns were read as one line" }, "Split line"),
    modeLbl);
  const pageEl = h("div", { class: "ed-page" });
  const imgEl = h("img", { src: thumbURL(id, m.image, 1600), alt: "" });
  const svgEl = svg("svg", { viewBox: `0 0 ${m.w} ${m.h}`, preserveAspectRatio: "none" });
  pageEl.append(imgEl, svgEl);
  const left = h("div", { class: "ed-left" }, tools, pageEl);
  const listEl = h("div", { class: "lines" });
  const structEl = h("div");
  const filterBtn = h("button", { class: "sm", onclick: () => { onlyCheck = !onlyCheck; filterBtn.classList.toggle("primary", onlyCheck); drawList(); } }, "Only lines to check");
  const right = h("div", { class: "ed-right" },
    h("div", { class: "ed-tools" }, h("b", {}, "Lines"), h("span", { class: "grow" }), filterBtn), structEl, listEl);

  main.append(
    h("div", { class: "row spread", style: "margin-bottom:12px" },
      h("div", { class: "row" },
        h("a", { href: `#/p/${enc(id)}/pages` }, "← " + det.summary.name),
        h("h2", { style: "margin:0" }, "Proofread page " + n),
        h("a", { class: "btn sm" + (prev == null ? " hidden" : ""), href: `#/p/${enc(id)}/edit/${prev}` }, "‹ Page " + prev),
        h("a", { class: "btn sm" + (next == null ? " hidden" : ""), href: `#/p/${enc(id)}/edit/${next}` }, "Page " + next + " ›")),
      h("div", { class: "row" }, h("span", { class: "small muted", id: "dirtyLbl" }), saveBtn, rebuildBtn)),
    (m.problems && m.problems.length) ? h("div", { class: "card tool-bad small" }, "Problems with this page's corrections: ", m.problems.join("; ")) : null,
    m.manual_commands ? h("div", { class: "muted small", style: "margin-bottom:8px" }, `This page also has ${m.manual_commands} hand-written command(s) in its correction file; they are kept and already applied here.`) : null,
    h("div", { class: "editor" }, left, right));

  function setMode(x) {
    if (x === "split" && !sel) { toast("Select a line first, then click Split line."); return; }
    mode = x;
    pageEl.classList.toggle("drawing", !!mode);
    modeLbl.textContent = { add: "Drag a box around the missing text on the page.", picture: "Drag a box around the drawing or photo.", split: "Click on the page where line " + (sel && sel.id) + " should be split (or press Esc)." }[mode] || "";
  }
  function changed(l) {
    const o = m.lines.find((x) => x.id === l.id);
    return !o || JSON.stringify({ ...o, box: 0, conf: 0, note: 0, auto_text: 0 }) !== JSON.stringify({ ...l, box: 0, conf: 0, note: 0, auto_text: 0 }) || (!!l.auto_text && l.text !== l.auto_text);
  }
  const needsCheck = (l) => l.conf < 75 || !!l.note;

  function drawBoxes() {
    svgEl.innerHTML = "";
    for (const f of m.figures || []) {
      const r = svg("rect", { class: "fig", x: f[0], y: f[1], width: f[2] - f[0], height: f[3] - f[1] });
      r.style.cursor = "pointer";
      r.addEventListener("click", () => {
        if (mode) return;
        if (confirm("Is this not a picture? Its text will be read and typeset instead.")) {
          structural.push(`nopicture ${f.join(" ")}`); saveStructural();
        }
      });
      r.append(svg("title", {})); r.firstChild.textContent = "Kept as a picture (click if it isn't one)";
      svgEl.append(r);
    }
    for (const l of lines) {
      const b = l.box;
      const r = svg("rect", { class: "ln" + (l === sel ? " sel" : "") + (l.deleted ? " del" : changed(l) ? " changed" : "") + (needsCheck(l) ? " low" : ""), x: b[0], y: b[1], width: Math.max(4, b[2] - b[0]), height: Math.max(4, b[3] - b[1]) });
      r.addEventListener("click", (e) => { if (!mode) { e.stopPropagation(); select(l, true); } });
      svgEl.append(r);
      const t = svg("text", { x: Math.max(0, b[0] - 8), y: b[1] + 24, "text-anchor": "end" });
      t.textContent = l.id;
      if (l === sel) svgEl.append(t);
    }
  }

  function drawStructural() {
    structEl.innerHTML = "";
    if (!structural.length) return;
    structEl.append(h("div", { style: "padding:8px 12px;border-bottom:1px solid var(--line)" },
      h("div", { class: "small muted" }, "Added lines, splits and pictures (remove one to undo it):"),
      structural.map((c, i) => h("div", { class: "row small", style: "gap:6px" }, h("code", { class: "grow" }, c),
        h("button", { class: "sm", onclick: () => { structural.splice(i, 1); saveStructural(); } }, "Remove")))));
  }

  function drawList() {
    listEl.innerHTML = "";
    for (const l of lines) {
      if (onlyCheck && !needsCheck(l) && l !== sel) continue;
      listEl.append(row(l));
    }
    if (!listEl.children.length) listEl.append(h("div", { class: "muted", style: "padding:12px" }, onlyCheck ? "No lines flagged for checking." : "No text was found on this page."));
  }

  function row(l) {
    const txt = h("input", { type: "text", class: "txt", value: l.text, spellcheck: "true" });
    txt.addEventListener("focus", () => select(l, false));
    txt.addEventListener("input", () => { l.text = txt.value; touch(); });
    txt.addEventListener("keydown", (e) => {
      if (e.key === "Enter" || (e.altKey && e.key === "ArrowDown")) { e.preventDefault(); move(1); }
      if (e.altKey && e.key === "ArrowUp") { e.preventDefault(); move(-1); }
      if (e.altKey && (e.key === "d" || e.key === "D")) { e.preventDefault(); l.deleted = !l.deleted; touch(); redrawRow(l); }
    });
    const style = h("select", { onchange: () => { l.style = style.value; touch(); } }, STYLES.map(([v, t]) => h("option", { value: v, selected: l.style === v }, t)));
    const tog = (key, label, title) => h("button", { class: "tog" + (l[key] ? " on" : ""), title, onclick: (e) => { l[key] = !l[key]; e.currentTarget.classList.toggle("on", l[key]); touch(); if (key === "deleted") redrawRow(l); } }, label);
    const el = h("div", { class: "ln-row" + (l === sel ? " sel" : "") + (l.deleted ? " del" : ""), "data-id": l.id },
      h("div", { class: "id", onclick: () => select(l, true) }, l.id),
      h("div", {}, txt,
        l === sel ? crop(l) : null,
        h("div", { class: "ctl" }, style,
          tog("bold", "B", "Bold"), tog("italic", "I", "Italic"),
          tog("image", "Picture", "Keep this line as a picture from the scan (handwriting, decorative lettering, odd symbols…). Decorative lettering is ticked automatically; untick to set it in type."),
          tog("dropcap", "Drop cap", "The first letter is a large decorative initial"),
          tog("deleted", "Delete", "Leave this line out of the rebuilt page (Alt+D)"),
          l.auto_text && l.text !== l.auto_text ? h("button", { class: "tog", title: "Undo text changes", onclick: () => { l.text = l.auto_text; txt.value = l.text; touch(); } }, "↺") : null),
        l.text !== l.auto_text && l.auto_text ? h("div", { class: "was" }, "read as: " + l.auto_text) : null,
        l.note ? h("div", { class: "note" }, l.note) : needsCheck(l) ? h("div", { class: "note" }, "low confidence: please check") : null));
    el._txt = txt;
    return el;
  }
  function crop(l) {
    const c = h("canvas", { class: "crop" });
    const draw = () => {
      if (!imgEl.naturalWidth) return;
      const s = imgEl.naturalWidth / m.w, pad = 10;
      const x0 = Math.max(0, l.box[0] - pad), y0 = Math.max(0, l.box[1] - pad);
      const w = Math.min(m.w, l.box[2] + pad) - x0, hh = Math.min(m.h, l.box[3] + pad) - y0;
      if (w <= 0 || hh <= 0) return;
      c.width = Math.round(w * s); c.height = Math.round(hh * s);
      c.getContext("2d").drawImage(imgEl, x0 * s, y0 * s, w * s, hh * s, 0, 0, c.width, c.height);
    };
    if (imgEl.complete) draw(); else imgEl.addEventListener("load", draw, { once: true });
    return c;
  }
  function redrawRow(l) {
    const old = rowOf(l);
    if (!old) return;
    const focus = document.activeElement === old._txt;
    const pos = focus ? old._txt.selectionStart : 0;
    const nw = row(l);
    old.replaceWith(nw);
    if (focus) { nw._txt.focus(); nw._txt.setSelectionRange(pos, pos); }
    drawBoxes();
  }
  function rowOf(l) { return listEl.querySelector(`[data-id="${CSS.escape(l.id)}"]`); }
  function select(l, focusText) {
    if (sel !== l) {
      const prevRow = sel && rowOf(sel);
      if (prevRow) { prevRow.classList.remove("sel"); prevRow.querySelector("canvas.crop")?.remove(); }
      sel = l;
      if (onlyCheck && !rowOf(l)) drawList();
      const r = rowOf(l);
      if (r) { r.classList.add("sel"); if (!r.querySelector("canvas.crop")) r._txt.after(crop(l)); }
    }
    const r = rowOf(l);
    if (r) {
      if (focusText && document.activeElement !== r._txt) r._txt.focus();
      r.scrollIntoView({ block: "nearest" });
    }
    // keep the line visible on the page side
    const scale = pageEl.clientWidth / m.w;
    const y = l.box[1] * scale + pageEl.offsetTop;
    if (y < left.scrollTop + 60 || y > left.scrollTop + left.clientHeight - 60) left.scrollTo({ top: y - left.clientHeight / 3, behavior: "smooth" });
    drawBoxes();
  }
  function move(dir) {
    const vis = lines.filter((l) => !onlyCheck || needsCheck(l) || l === sel);
    const i = vis.indexOf(sel) + dir;
    if (vis[i]) select(vis[i], true);
  }
  function touch() {
    $("#dirtyLbl").textContent = dirty() ? "Unsaved changes" : "";
    drawBoxes();
  }

  // drawing boxes for add / picture, clicking for split
  let drag = null;
  const toImg = (e) => {
    const r = svgEl.getBoundingClientRect();
    return [Math.round((e.clientX - r.left) / r.width * m.w), Math.round((e.clientY - r.top) / r.height * m.h)];
  };
  svgEl.addEventListener("mousedown", (e) => {
    if (mode !== "add" && mode !== "picture") return;
    e.preventDefault();
    const [x, y] = toImg(e);
    drag = { x, y, r: svg("rect", { class: "draft", x, y, width: 1, height: 1 }) };
    svgEl.append(drag.r);
  });
  window.addEventListener("mousemove", (e) => {
    if (!drag) return;
    const [x, y] = toImg(e);
    drag.r.setAttribute("x", Math.min(x, drag.x)); drag.r.setAttribute("y", Math.min(y, drag.y));
    drag.r.setAttribute("width", Math.abs(x - drag.x)); drag.r.setAttribute("height", Math.abs(y - drag.y));
    drag.x1 = x; drag.y1 = y;
  });
  window.addEventListener("mouseup", () => {
    if (!drag) return;
    const d = drag; drag = null;
    const b = [Math.min(d.x, d.x1), Math.min(d.y, d.y1), Math.max(d.x, d.x1), Math.max(d.y, d.y1)].map((v) => Math.max(0, v));
    if (d.x1 == null || b[2] - b[0] < 8 || b[3] - b[1] < 8) { d.r.remove(); return; }
    const was = mode;
    setMode(null);
    if (was === "picture") {
      structural.push(`picture ${b.join(" ")}`); saveStructural();
    } else {
      const text = prompt("Text of the missing line:");
      if (!text) { d.r.remove(); return; }
      const st = prompt("Style (body, heading, sidenote, toc, pagenum, header, footer, caption):", "body") || "body";
      structural.push(`add ${b.join(" ")} ${st.trim().toLowerCase()}: ${text.replace(/\n/g, " ")}`); saveStructural();
    }
  });
  svgEl.addEventListener("click", (e) => {
    if (mode !== "split" || !sel) return;
    const [x] = toImg(e);
    setMode(null);
    if (x <= sel.box[0] || x >= sel.box[2]) {
      if (confirm(`That is outside line ${sel.id}. Split it at its widest gap between words instead?`)) { structural.push(`${sel.id} split`); saveStructural(); }
      return;
    }
    structural.push(`${sel.id} split ${x}`); saveStructural();
  });

  async function saveStructural() {
    // structural edits change which lines exist, so save them right away
    await save(false, true);
  }
  async function save(andRebuild, quiet) {
    saveBtn.disabled = rebuildBtn.disabled = true;
    try {
      await api(`runs/${enc(id)}/page/${n}`, { body: { structural, lines: lines.map(({ id, text, style, deleted, image, bold, italic, dropcap }) => ({ id, text, style, deleted, image, bold, italic, dropcap })) } });
      const keep = sel && sel.id, sc = left.scrollTop;
      m = await api(`runs/${enc(id)}/page/${n}`);
      lines = m.lines.map((l) => ({ ...l }));
      structural = [...(m.structural || [])];
      orig = JSON.stringify(lines);
      sel = lines.find((l) => l.id === keep) || null;
      drawStructural(); drawList(); drawBoxes(); touch();
      left.scrollTop = sc;
      if (m.problems && m.problems.length) toast("Saved, but: " + m.problems.join("; "), true);
      else if (!quiet || andRebuild) toast(andRebuild ? "Saved. Rebuilding the pages…" : "Saved.");
      if (andRebuild) {
        await api(`runs/${enc(id)}/start`, { body: { What: "rebuild" } });
        location.hash = `#/p/${enc(id)}/pages`;
      }
    } catch (e) { toast(e.message, true); }
    finally { saveBtn.disabled = rebuildBtn.disabled = false; }
  }

  document.onkeydown = (e) => {
    if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "s") { e.preventDefault(); save(false); }
    if (e.key === "Escape" && mode) setMode(null);
  };
  drawStructural(); drawList(); drawBoxes();
  if (lines.length) { sel = lines.find(needsCheck) || null; if (sel) { drawList(); drawBoxes(); } }
}

route();
