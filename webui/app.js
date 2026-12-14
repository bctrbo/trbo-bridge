// trbo-bridge web page. Talks only to ./api/ (trbo-bridge serve, behind
// Apache). Login is asl-web-ui's: the server checks it on every request.
// Data goes into the page with textContent only, never innerHTML.
"use strict";

const $ = (id) => document.getElementById(id);
const IDLE_MS = 10 * 60 * 1000; // stop refreshing after 10 min without input
const POLL_MS = 2000;

let csrf = "";
let cfg = null;      // bridge.yaml as saved (GET api/config)
let meta = null;     // the rest of api/config
let live = null;     // last status.live
let lastInput = Date.now();
let pollTimer = null;
let paused = false;

// ---------------------------------------------------------------- helpers

function el(tag, attrs, ...kids) {
  const e = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs || {})) {
    if (k === "class") e.className = v; else e.setAttribute(k, v);
  }
  for (const k of kids) if (k != null) e.append(k);
  return e;
}

function banner(text, kind, action) {
  const b = $("banner");
  if (!text) { b.hidden = true; return; }
  b.replaceChildren(text);
  if (action) b.append(" ", action);
  b.className = "banner " + (kind || "");
  b.hidden = false;
}

class ApiError extends Error {
  constructor(status, err) {
    super(err.message || ("HTTP " + status));
    this.status = status; this.code = err.code; this.fields = err.fields;
  }
}

async function api(path, body) {
  const opts = { credentials: "same-origin", headers: {} };
  if (body !== undefined) {
    opts.method = "POST";
    opts.headers["Content-Type"] = "application/json";
    opts.headers["X-CSRF-Token"] = csrf;
    opts.body = JSON.stringify(body);
  }
  const r = await fetch("api/" + path, opts);
  let j = null;
  try { j = await r.json(); } catch (_) { /* not JSON */ }
  if (!r.ok || !j || !j.ok) {
    const err = new ApiError(r.status, (j && j.error) || {});
    if (r.status === 401) needLogin(err.message);
    throw err;
  }
  return j.data;
}

// Signed out (or never signed in): hide every control and say why. Nothing
// stays on screen from the session that ended.
function needLogin(msg) {
  stopPolling();
  csrf = "";
  document.body.classList.add("signed-out");
  $("user").textContent = "";
  const a = el("a", { href: "/asl-web-ui/" }, "Open asl-web-ui");
  const r = el("button", { class: "small" }, "Reload");
  r.addEventListener("click", () => location.reload());
  banner(msg + " ", "warn", a);
  $("banner").append(", log in there, then ", r, " this page.");
}

function errText(e) {
  if (e.fields && e.fields.length) return e.fields.map((f) => f.key + ": " + f.message).join("; ");
  return e.message;
}

function ago(iso) {
  if (!iso) return "";
  const t = new Date(iso);
  if (isNaN(t) || t.getFullYear() < 2000) return "";
  const s = Math.round((Date.now() - t) / 1000);
  if (s < 60) return s + " s ago";
  if (s < 3600) return Math.round(s / 60) + " min ago";
  if (s < 172800) return Math.round(s / 3600) + " h ago";
  return t.toLocaleString();
}

function clock(iso) {
  const t = new Date(iso);
  return isNaN(t) ? "" : t.toLocaleTimeString();
}

function setDot(li, kind) { li.prepend(el("span", { class: "dot " + kind })); return li; }

async function busy(btn, fn) {
  btn.disabled = true;
  try { return await fn(); } finally { btn.disabled = false; }
}

// ---------------------------------------------------------------- tabs

function showTab(name) {
  for (const b of document.querySelectorAll("#tabs button")) {
    b.setAttribute("aria-selected", b.dataset.tab === name ? "true" : "false");
  }
  for (const s of document.querySelectorAll("section.tab")) s.hidden = s.id !== name;
  history.replaceState(null, "", name === "status" ? location.pathname : "#" + name);
  if (name === "status") refresh();
  if (name === "audio") { fillAudio(); refresh(); }
  if (name === "settings") fillSettings();
  if (name === "logs") { loadLog(); if (!doctorRan) runDoctor($("doctor-run")); }
}

let doctorRan = false;

// ---------------------------------------------------------------- status

function callText(c) {
  if (!c) return "none today";
  let s = clock(c.start) + "  ·  src " + c.src + " → TG " + c.tg + " TS" + c.slot;
  if (c.finished) {
    s += "  ·  " + (c.seconds || 0).toFixed(1) + " s";
    if (c.loss_pct) s += ", " + Math.round(c.loss_pct) + "% loss";
  } else s += "  ·  in progress";
  return s + "  (" + ago(c.start) + ")";
}

function renderStatus(s) {
  const login = s.server.login;
  const lk = login === "logged in" ? "ok" : login === "no reply yet" ? "warn" : "bad";
  $("st-login").className = "big " + lk;
  $("st-login").textContent = login === "logged in" ? "Logged in" : login.charAt(0).toUpperCase() + login.slice(1);
  $("st-server").textContent = s.server.address + ":" + s.server.port + (s.server.since ? "  ·  " + ago(s.server.since) : "");

  const a = s.asl;
  if (a.linked === undefined) { $("st-link").textContent = "Unknown"; $("st-link").className = "big"; }
  else {
    $("st-link").textContent = a.linked ? "Linked" : "Not linked";
    $("st-link").className = "big " + (a.linked ? "ok" : "bad");
  }
  let radio = "Bridge node " + a.private_node + " ↔ radio node " + a.radio_node;
  if (a.radio_signal !== undefined) radio += a.radio_signal ? "  ·  radio receiving" : "  ·  radio idle";
  $("st-radio").textContent = radio;

  $("st-out").textContent = callText(s.calls.last_to_dmr);
  $("st-in").textContent = callText(s.calls.last_from_dmr);

  live = s.live || null;
  const un = $("st-unsaved");
  un.replaceChildren();
  if (live) {
    $("st-tg").textContent = "TG " + live.tg + " · TS" + live.slot + (live.mute && live.mute !== "OFF" ? " · muted " + live.mute : "");
    $("st-tg").className = "big" + (live.mute && live.mute !== "OFF" ? " warn" : "");
    $("st-audio").textContent = "To DMR " + live.to_dmr.shape.replace("AUDIO_", "") + " " + live.to_dmr.gain +
      "  ·  to analog " + live.to_analog.shape.replace("AUDIO_", "") + " " + live.to_analog.gain;
    const keys = Object.keys(live.unsaved || {}).filter((k) => k !== "mute").sort();
    for (const k of keys) un.append(el("li", null, k + ": running " + live.unsaved[k][0] + ", saved " + live.unsaved[k][1]));
    $("st-keep").hidden = keys.length === 0;
    if (live.stale) un.append(el("li", null, "Analog_Bridge status file is stale: run checks"));
    syncAudio();
    for (const b of document.querySelectorAll("#mute button")) {
      b.setAttribute("aria-pressed", b.dataset.mute === live.mute ? "true" : "false");
    }
  } else {
    $("st-tg").textContent = "Not running";
    $("st-tg").className = "big bad";
    $("st-audio").textContent = "";
    $("st-keep").hidden = true;
  }

  const ul = $("st-units");
  ul.replaceChildren();
  for (const u of s.services) {
    const kind = u.active === "active" ? "ok" : u.active === "activating" ? "warn" : "bad";
    let t = u.name.replace(".service", "") + "  " + u.active;
    if (u.since && u.active === "active") t += ", " + ago(u.since);
    if (u.restarts) t += ", " + u.restarts + " restarts";
    ul.append(setDot(el("li", null, t), kind));
  }
  $("st-vocoder").textContent = "Vocoder: " + s.vocoder.type + (s.vocoder.type === "emulator" ? (s.vocoder.listening ? ", listening" : ", NOT listening") : "");
  $("st-updated").textContent = "Updated " + new Date().toLocaleTimeString() + (paused ? "" : " · refreshes every 2 s");
}

async function refresh() {
  if (($("status").hidden && $("audio").hidden) || paused) return;
  try {
    renderStatus(await api("status"));
    if (!$("banner").classList.contains("bad")) banner("");
  } catch (e) {
    if (e.status !== 401) banner("Status: " + errText(e), "bad");
  }
}

function startPolling() {
  stopPolling();
  pollTimer = setInterval(() => {
    if (Date.now() - lastInput > IDLE_MS) { pause(); return; }
    refresh();
  }, POLL_MS);
}

function stopPolling() { if (pollTimer) clearInterval(pollTimer); pollTimer = null; }

// An open, idle page must not keep the asl-web-ui login alive: every request
// counts as activity there. So stop after IDLE_MS without input.
function pause() {
  paused = true;
  stopPolling();
  const b = el("button", { class: "small" }, "Resume");
  b.addEventListener("click", resume);
  banner("Paused after 10 minutes without activity. ", "warn", b);
}

function resume() {
  paused = false;
  lastInput = Date.now();
  banner("");
  refresh();
  startPolling();
}

// ---------------------------------------------------------------- audio & talkgroup

const audioKeys = ["audio.to_dmr.mode", "audio.to_dmr.gain", "audio.to_analog.mode", "audio.to_analog.gain", "audio.to_analog.agc"];

function audioValues() {
  return {
    "audio.to_dmr.mode": $("a-dmr-mode").value,
    "audio.to_dmr.gain": Number($("a-dmr-gain").value),
    "audio.to_analog.mode": $("a-an-mode").value,
    "audio.to_analog.gain": Number($("a-an-gain").value),
    "audio.to_analog.agc": [0, 1, 2].map((i) => Number($("a-agc-" + i).value)),
  };
}

function setAudioControls(a) {
  $("a-dmr-mode").value = a.to_dmr.mode;
  $("a-dmr-gain").value = a.to_dmr.gain;
  $("a-an-mode").value = a.to_analog.mode;
  $("a-an-gain").value = a.to_analog.gain;
  const agc = a.to_analog.agc || [-20, 10, 100];
  [0, 1, 2].forEach((i) => { $("a-agc-" + i).value = agc[i]; });
  showGains();
}

function showGains() {
  $("a-dmr-gain-v").textContent = Number($("a-dmr-gain").value).toFixed(2);
  $("a-an-gain-v").textContent = Number($("a-an-gain").value).toFixed(2);
  $("a-agc").disabled = $("a-an-mode").value !== "AUDIO_USE_AGC";
}

function fillAudio() {
  if (!cfg) return;
  $("a-tg").value = live ? live.tg : cfg.talkgroup.tg;
  // Start from what is running, so the sliders match what you hear.
  const a = JSON.parse(JSON.stringify(cfg.audio));
  if (live) {
    a.to_dmr.mode = live.to_dmr.shape; a.to_dmr.gain = Number(live.to_dmr.gain);
    a.to_analog.mode = live.to_analog.shape; a.to_analog.gain = Number(live.to_analog.gain);
  }
  setAudioControls(a);
}

function changes(obj) { return Object.entries(obj).map(([key, value]) => ({ key, value })); }

// The audio controls follow what is running, so a change made elsewhere (the CLI, another browser) shows here
// and "Save audio" can't write stale values. They hold still while the operator is adjusting them.
let audioTouched = 0;
function syncAudio() {
  if ($("audio").hidden || !live) return;
  if (audioTimer || Date.now() - audioTouched < 3000) return;
  const typing = (id) => document.activeElement === $(id);
  const put = (id, v) => { if (!typing(id) && String($(id).value) !== String(v)) $(id).value = v; };
  put("a-dmr-mode", live.to_dmr.shape);
  put("a-dmr-gain", Number(live.to_dmr.gain));
  put("a-an-mode", live.to_analog.shape);
  put("a-an-gain", Number(live.to_analog.gain));
  put("a-tg", live.tg);
  showGains(); // AGC values aren't reported by Analog_Bridge, so those fields keep what was set or saved
}

let audioTimer = null;
function audioChanged(key) {
  audioTouched = Date.now();
  showGains();
  clearTimeout(audioTimer);
  audioTimer = setTimeout(async () => {
    audioTimer = null;
    const v = audioValues();
    const send = { [key]: v[key] };
    if (key === "audio.to_analog.mode" && v[key] === "AUDIO_USE_AGC") send["audio.to_analog.agc"] = v["audio.to_analog.agc"];
    try { await api("set", { changes: changes(send), live: true, save: false }); }
    catch (e) { banner("Audio: " + errText(e), "bad"); }
  }, 250);
}

async function saveAudio(btn) {
  await busy(btn, async () => {
    try {
      await api("set", { changes: changes(audioValues()), live: true, save: true });
      cfg = (await api("config")).config;
      banner("Audio saved.", "ok");
    } catch (e) { banner("Save failed: " + errText(e), "bad"); }
  });
}

async function revertAudio(btn) {
  await busy(btn, async () => {
    try {
      cfg = (await api("config")).config; // the saved values now, not when the page loaded
      setAudioControls(cfg.audio);
      await api("set", { changes: changes(audioValues()), live: true, save: false });
      banner("Back to the saved audio settings.", "ok");
    } catch (e) { banner(errText(e), "bad"); }
  });
}

async function sendTG(btn, save) {
  await busy(btn, async () => {
    try {
      await api("set", { changes: [{ key: "talkgroup.tg", value: Number($("a-tg").value) }], live: true, save });
      if (save) cfg = (await api("config")).config;
      banner(save ? "Talkgroup sent and saved." : "Talkgroup sent (not saved).", "ok");
    } catch (e) { banner(errText(e), "bad"); }
  });
}

async function keepUnsaved(btn) {
  if (!live || !live.unsaved) return;
  const v = {};
  for (const k of Object.keys(live.unsaved)) {
    if (k === "mute") continue;
    const running = live.unsaved[k][0];
    v[k] = /gain|tg$/.test(k) ? Number(running) : running;
  }
  await busy(btn, async () => {
    try {
      await api("set", { changes: changes(v), live: true, save: true });
      cfg = (await api("config")).config;
      refresh();
    } catch (e) { banner(errText(e), "bad"); }
  });
}

// ---------------------------------------------------------------- settings

function get(obj, key) { return key.split(".").reduce((o, k) => (o == null ? o : o[k]), obj); }

function fillSettings() {
  if (!cfg) return;
  for (const f of document.querySelectorAll("form[data-keys]")) {
    for (const key of f.dataset.keys.split(" ")) {
      const v = get(cfg, key);
      f.elements[key].value = v == null || v === 0 && key === "identity.source_id" ? "" : v;
    }
  }
}

function showResult(r) {
  const box = $("apply-result");
  box.replaceChildren(el("h2", null, "Applied"));
  const ul = el("ul", { class: "checks" });
  for (const x of (r && r.results) || []) ul.append(el("li", null, x.step + ": " + x.status + " — " + x.detail));
  for (const w of (r && r.warnings) || []) ul.append(el("li", { class: "warn" }, "warning: " + w));
  box.append(ul);
  box.hidden = false;
}

async function saveForm(f) {
  const kv = {};
  for (const key of f.dataset.keys.split(" ")) {
    const input = f.elements[key];
    let v = input.value.trim();
    const old = get(cfg, key);
    if (input.type === "number" || input.tagName === "SELECT") v = v === "" ? 0 : Number(v);
    if (v !== (old == null ? (typeof v === "number" ? 0 : "") : old)) kv[key] = v;
  }
  if (Object.keys(kv).length === 0) { banner("Nothing changed.", ""); return; }
  const btn = f.querySelector("button");
  await busy(btn, async () => {
    banner("Applying… this takes up to 30 seconds while the bridge logs in again.", "warn");
    try {
      const r = await api("set", { changes: changes(kv), live: false });
      cfg = (await api("config")).config;
      showResult(r);
      banner("Saved and applied.", "ok");
    } catch (e) { banner("Not saved: " + errText(e), "bad"); }
  });
}

async function savePassword(f) {
  const p1 = $("pw1").value, p2 = $("pw2").value;
  if (p1 !== p2) { banner("The two passwords differ.", "bad"); return; }
  await busy(f.querySelector("button"), async () => {
    banner("Applying… this takes up to 30 seconds while the bridge logs in again.", "warn");
    try {
      showResult(await api("password", { password: p1 }));
      f.reset();
      banner("Password replaced.", "ok");
    } catch (e) { banner("Not replaced: " + errText(e), "bad"); }
  });
}

// ---------------------------------------------------------------- logs & checks

async function loadLog() {
  const name = $("log-name").value;
  if (!name) return;
  try {
    const r = await api("logs?name=" + encodeURIComponent(name) + "&n=" + $("log-n").value);
    $("log-text").textContent = (r[name] || []).join("\n");
    $("log-text").scrollTop = $("log-text").scrollHeight;
  } catch (e) { $("log-text").textContent = errText(e); }
}

async function runDoctor(btn) {
  doctorRan = true;
  await busy(btn, async () => {
    const ul = $("doctor");
    ul.replaceChildren(el("li", { class: "muted" }, "Checking…"));
    try {
      const cs = await api("doctor");
      ul.replaceChildren();
      for (const c of cs) {
        const kind = { ok: "ok", warn: "warn", fail: "bad", skip: "" }[c.status];
        const li = setDot(el("li", null, el("strong", null, c.name), "  " + c.detail), kind);
        if (c.fix && c.status !== "ok") li.append(el("div", { class: "fix" }, "→ " + c.fix));
        ul.append(li);
      }
    } catch (e) { ul.replaceChildren(el("li", { class: "bad" }, errText(e))); }
  });
}

// ---------------------------------------------------------------- start

function wire() {
  for (const b of document.querySelectorAll("#tabs button")) b.addEventListener("click", () => showTab(b.dataset.tab));
  for (const ev of ["mousemove", "keydown", "click", "touchstart", "scroll"]) {
    window.addEventListener(ev, () => { lastInput = Date.now(); }, { passive: true });
  }
  document.addEventListener("visibilitychange", () => {
    if (document.hidden) stopPolling(); else if (!paused) { refresh(); startPolling(); }
  });

  for (const b of document.querySelectorAll("#mute button")) {
    b.addEventListener("click", () => busy(b, async () => {
      try { await api("mute", { mode: b.dataset.mute }); refresh(); } catch (e) { banner(errText(e), "bad"); }
    }));
  }
  $("link-on").addEventListener("click", (ev) => busy(ev.target, async () => {
    try { await api("link", { connect: true }); setTimeout(refresh, 1500); } catch (e) { banner(errText(e), "bad"); }
  }));
  $("link-off").addEventListener("click", (ev) => {
    if (!confirm("Disconnect the bridge from the radio node? Nothing passes until you connect again (or Asterisk restarts).")) return;
    busy(ev.target, async () => {
      try { await api("link", { connect: false }); setTimeout(refresh, 1500); } catch (e) { banner(errText(e), "bad"); }
    });
  });
  $("st-keep").addEventListener("click", (ev) => keepUnsaved(ev.target));

  for (const s of ["a-dmr-mode", "a-dmr-gain", "a-an-mode", "a-an-gain"]) {
    const key = { "a-dmr-mode": "audio.to_dmr.mode", "a-dmr-gain": "audio.to_dmr.gain",
      "a-an-mode": "audio.to_analog.mode", "a-an-gain": "audio.to_analog.gain" }[s];
    $(s).addEventListener("input", () => audioChanged(key));
  }
  for (const i of [0, 1, 2]) $("a-agc-" + i).addEventListener("change", () => audioChanged("audio.to_analog.agc"));
  $("a-save").addEventListener("click", (ev) => saveAudio(ev.target));
  $("a-revert").addEventListener("click", (ev) => revertAudio(ev.target));
  $("a-tg").addEventListener("input", () => { audioTouched = Date.now(); });
  $("a-tg-live").addEventListener("click", (ev) => sendTG(ev.target, false));
  $("a-tg-save").addEventListener("click", (ev) => sendTG(ev.target, true));

  for (const f of document.querySelectorAll("form[data-keys]")) {
    f.addEventListener("submit", (ev) => { ev.preventDefault(); saveForm(f); });
  }
  $("pw-form").addEventListener("submit", (ev) => { ev.preventDefault(); savePassword(ev.target); });

  $("log-load").addEventListener("click", loadLog);
  $("log-name").addEventListener("change", loadLog);
  $("log-n").addEventListener("change", loadLog);
  $("doctor-run").addEventListener("click", (ev) => runDoctor(ev.target));
}

async function start() {
  wire();
  document.body.classList.add("signed-out"); // until the session is confirmed
  try {
    const s = await api("session");
    csrf = s.csrf;
    document.body.classList.remove("signed-out");
    $("user").textContent = "Logged in as " + s.user;
    const c = await api("config");
    cfg = c.config; meta = c;
    $("subtitle").textContent = cfg.identity.callsign + " · " + cfg.identity.radio_id + " · TG " + cfg.talkgroup.tg + " TS" + cfg.talkgroup.slot;
    for (const m of c.to_dmr) $("a-dmr-mode").append(el("option", { value: m }, m.replace("AUDIO_", "")));
    for (const m of c.to_analog) $("a-an-mode").append(el("option", { value: m }, m.replace("AUDIO_", "")));
    for (const n of c.logs) $("log-name").append(el("option", { value: n }, n));
    const tab = location.hash.slice(1);
    if (["audio", "settings", "logs"].includes(tab)) showTab(tab); else await refresh();
    startPolling();
  } catch (e) {
    if (e.status !== 401) banner(errText(e), "bad");
  }
}

start();
