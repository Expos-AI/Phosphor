'use strict';
// ---------- plumbing ----------
const qs = new URLSearchParams(location.search);
if (qs.get('t')) { sessionStorage.setItem('fp_t', qs.get('t')); history.replaceState(null, '', '/'); }
// Opened in a browser: the address has a one-time code instead of the token
// (browsers keep addresses in their history). Trade it before anything else.
if (qs.get('c')) {
  try {
    const x = new XMLHttpRequest();
    x.open('POST', '/api/redeem?c=' + encodeURIComponent(qs.get('c')), false);
    x.send();
    if (x.status === 200) sessionStorage.setItem('fp_t', JSON.parse(x.responseText));
  } catch (e) { /* the page shows the "bad token" state */ }
  history.replaceState(null, '', '/');
}
const TOKEN = sessionStorage.getItem('fp_t') || '';
// Which screen the window is showing: 'main' or an extra screen's USB id.
// Every API call carries it, so each screen has its own settings and themes.
let SCREEN = sessionStorage.getItem('fp_sc') || 'main';
const auth = () => `t=${TOKEN}&sc=${encodeURIComponent(SCREEN)}`;
const $ = (s, el = document) => el.querySelector(s);
const $$ = (s, el = document) => [...el.querySelectorAll(s)];
const esc = s => String(s ?? '').replace(/[&<>"']/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
const enc = encodeURIComponent;
// Table lookup with a key that came from the server or a theme file: own
// entries only, so a kind called "constructor" finds nothing.
const own = (o, k) => Object.prototype.hasOwnProperty.call(o, k) ? o[k] : undefined;

async function api(path, opts = {}) {
  const headers = { 'X-Token': TOKEN, 'X-Screen': SCREEN, ...(opts.headers || {}) };
  let body = opts.body;
  if (body && !(body instanceof FormData) && typeof body !== 'string') { body = JSON.stringify(body); headers['Content-Type'] = 'application/json'; }
  const r = await fetch('/api/' + path, { method: opts.method || 'GET', headers, body });
  const ct = r.headers.get('content-type') || '';
  const data = ct.includes('json') ? await r.json() : await r.text();
  if (!r.ok) throw new Error((data && data.error) || r.statusText);
  return data;
}
const img = (path, extra = '') => `/api/${path}?${auth()}${extra}&_=${Date.now()}`;

let toastTimer;
function toast(msg, err = false) {
  const t = $('#toast'); t.textContent = msg; t.className = 'show' + (err ? ' err' : '');
  clearTimeout(toastTimer); toastTimer = setTimeout(() => t.className = '', Math.max(2600, msg.length * 55));
}
const fail = e => toast(e.message || String(e), true);
function debounce(fn, ms) { let h; return (...a) => { clearTimeout(h); h = setTimeout(() => fn(...a), ms); }; }

// ---------- state ----------
let S = null;          // last /api/state
let currentTab = 'display';
let readings = [];     // sensor readings
let fonts = [];

$$('nav button').forEach(b => b.onclick = () => showTab(b.dataset.tab));
function showTab(name) {
  currentTab = name;
  $$('nav button').forEach(b => b.classList.toggle('active', b.dataset.tab === name));
  $$('.tab').forEach(t => t.classList.toggle('active', t.id === 'tab-' + name));
  if (name === 'settings') fillSettings();
  if (name === 'editor') editorOpen();
  if (name === 'sensors') refreshSensors();
  if (name === 'log') refreshLog();
  if (name === 'diag') refreshDiag();
}

// ---------- status polling ----------
const NOT_FOUND = {
  Thermalright: "No screen found. Check the cooler's USB cable is on an internal USB 2.0 header. If Device Manager shows \"Unknown USB Device (Port Reset Failed)\", the screen's controller is hung. Shut down, switch the PSU off for 30 seconds, then boot.",
  NZXT: "No Kraken found. Check the pump's internal USB cable, then close NZXT CAM (it can hold the screen) and replug or restart. Kraken X models without a screen aren't supported.",
  Corsair: "No Corsair LCD found. Check the cap's USB cable (or the iCUE LINK hub connection), close iCUE, then restart. Coolers without the LCD cap aren't supported.",
};
function brand() { return (S.screen && S.screen.connected ? S.screen.vendor : S.config.brand) || 'Thermalright'; }
const STATE_TEXT = { streaming: 'Streaming', searching: 'Looking for the screen…', connecting: 'Connecting…', recovering: 'Recovering…', paused: 'Paused' };
async function pollState() {
  try {
    const asked = SCREEN;
    const st = await api('state');
    if (asked !== SCREEN) return; // the screen was switched meanwhile
    S = st;
    if (S.display && S.display !== SCREEN) setScreen(S.display); // that screen is gone
    renderScreens();
    renderStatus();
    renderBanners();
    renderDisplayControls();
    renderShape();
    renderGallery();
    renderSetup();
    if (currentTab === 'settings') fillWeather();
    maybeOnboard();
  } catch (e) {
    $('#sideStatus .txt').textContent = 'UI disconnected';
    $('#sideStatus .dot').className = 'dot bad';
  }
}

// ---------- screens ----------
function setScreen(id) { SCREEN = id; sessionStorage.setItem('fp_sc', id); }
async function switchScreen(id) {
  if (id === SCREEN) return;
  setScreen(id);
  galleryKey = ''; thumbStamp = Date.now(); edName = null; screensKey = '';
  await pollState();
  showTab(currentTab);
}
let screensKey = '';
function renderScreens() {
  const ds = S.displays || [], cs = S.candidates || [];
  const box = $('#screens');
  box.hidden = ds.length < 2 && !cs.length;
  const key = JSON.stringify([ds, cs, SCREEN]);
  if (box.hidden || key === screensKey) return;
  screensKey = key;
  box.innerHTML = '<h3>Screens</h3>' + ds.map(d => `
    <div class="screen ${d.id === SCREEN ? 'active' : ''}">
      <button class="pick" data-id="${esc(d.id)}" title="${esc(d.name)}${d.size ? ' · ' + esc(d.size) : ''} · ${esc(own(STATE_TEXT, d.state) || d.state)}">
        <span class="dot ${d.state === 'streaming' ? 'ok' : d.state === 'recovering' ? 'bad' : 'warn'}"></span>
        <span class="name">${esc(d.name)}<small>${esc(d.size || own(STATE_TEXT, d.state) || d.state)}</small></span>
      </button>
      ${d.id === 'main' ? '' : `<button class="rm" data-rm="${esc(d.id)}" data-name="${esc(d.name)}" title="Stop driving this screen (its settings and themes are kept)">×</button>`}
    </div>`).join('') + cs.map(c => `
    <button class="add" data-add="${esc(c.id)}" title="${esc(c.name)} (${esc(c.id)}) is plugged in. Add it to drive it from this window, with its own themes and settings.">+ Add ${esc(c.name)}</button>`).join('');
}
$('#screens').addEventListener('click', async e => {
  const b = e.target.closest('button'); if (!b) return;
  try {
    if (b.dataset.id) return await switchScreen(b.dataset.id);
    if (b.dataset.add) {
      b.disabled = true;
      await api('displays/add?id=' + enc(b.dataset.add), { method: 'POST' });
      toast('Screen added');
      return await switchScreen(b.dataset.add);
    }
    if (b.dataset.rm) {
      if (!confirm(`Stop driving ${b.dataset.name}? Its settings and themes are kept, and you can add it again.`)) return;
      await api('displays/remove?id=' + enc(b.dataset.rm), { method: 'POST' });
      if (b.dataset.rm === SCREEN) return await switchScreen('main');
      screensKey = ''; await pollState();
    }
  } catch (err) { b.disabled = false; fail(err); }
});

async function runSetup() {
  try { await api('sensors/setup', { method: 'POST' }); toast('Downloading sensor support…'); } catch (e) { fail(e); }
}
function renderSetup() {
  const st = S.setup; if (!st) { $('#btnSetup').style.display = 'none'; return; }
  const ready = S.providers['LibreHardwareMonitor'] === 'ok';
  let msg = st.error ? 'Failed: ' + st.error : st.step || (ready ? 'Sensors are working.' : '');
  if (!st.running) msg += (st.pawnio ? ' · PawnIO driver installed' : ' · PawnIO driver not installed yet');
  $('#setupStatus').textContent = msg;
  $('#btnSetup').disabled = st.running;
  $('#btnSetup').textContent = ready ? 'Re-download / update sensors' : 'Download & set up sensors';
  const bar = $('#setupBar');
  bar.classList.toggle('on', st.running);
  bar.classList.toggle('indet', st.running && st.progress < 0);
  bar.firstElementChild.style.width = st.progress > 0 ? (st.progress * 100).toFixed(0) + '%' : '0';
}
$('#btnSetup').onclick = runSetup;
$('#restoreThemes').onclick = async () => {
  if (!confirm('Restore all built-in themes to their original designs? Your own themes are not affected, but edits made to built-in themes will be lost.')) return;
  try { await api('themes-restore', { method: 'POST' }); galleryKey = ''; toast('Built-in themes restored'); pollState(); } catch (e) { fail(e); }
};

function renderStatus() {
  const p = S.panel;
  $('#ver').textContent = 'v' + S.version;
  const dot = $('#sideStatus .dot');
  dot.className = 'dot ' + (p.state === 'streaming' ? 'ok' : p.state === 'recovering' ? 'bad' : 'warn');
  $('#sideStatus .txt').textContent = own(STATE_TEXT, p.state) || p.state;
  let line = `<b class="st-${esc(p.state)}">${esc(own(STATE_TEXT, p.state) || p.state)}</b>`;
  if (p.state === 'streaming') line += ` · ${(+p.fps).toFixed(1)} fps · up ${esc(p.uptime)}`;
  if (p.profileText) {
    // "PM=6 SUB=0 480×480 JPEG mount=180° (Frozen Warframe Ultra / FW360 Ultra)" -> model · size
    const model = (p.profileText.match(/\(([^)]+)\)\s*$/) || [])[1], size = (p.profileText.match(/\d+×\d+/) || [])[0];
    line += `<br><span class="model" title="${esc(p.profileText)}">${esc([model, size].filter(Boolean).join(' · ') || p.profileText)}</span>`;
  }
  if (p.recoveries) line += `<br>Auto-recovered ${esc(p.recoveries)}× · last: ${esc(p.lastError)}`;
  if (S.shown && S.config.carousel) line += `<br>Showing: ${esc(S.shown)}`;
  $('#statline').innerHTML = line;
  $('#btnPause').textContent = p.state === 'paused' ? 'Resume' : 'Pause';
  $('#btnRestartUsb').disabled = !S.admin;
  $('#btnRestartUsb').hidden = brand() !== 'Thermalright';
}

// Round screens get a round preview; wide ones a wide frame.
function renderShape() {
  const sc = S.screen || { width: 480, height: 480 };
  const ar = sc.width / sc.height;
  $('.device').classList.toggle('round', !!sc.round);
  $('.device').classList.toggle('wide', ar > 1.2 || ar < 0.8);
  $('.device').style.aspectRatio = sc.round ? '1' : String(ar);
  $('#gallery').classList.toggle('round', !!sc.round);
  $('#gallery').style.setProperty('--thumb-ar', String(ar));
}
$('#copyLog').onclick = async () => {
  try {
    const r = await fetch('/api/support-log', { headers: { 'X-Token': TOKEN, 'X-Screen': SCREEN } });
    const text = await r.text();
    try { await navigator.clipboard.writeText(text); }
    catch (e) { const ta = document.createElement('textarea'); ta.value = text; document.body.appendChild(ta); ta.select(); document.execCommand('copy'); ta.remove(); }
    toast('Log copied (your user name is removed). Paste it wherever you need help.');
  } catch (err) { fail(err); }
};
$('#btnReport').onclick = () => api('report', { method: 'POST' }).then(() => toast('Opened a report on GitHub in your browser')).catch(fail);

function renderBanners() {
  const b = [];
  if (S.crashed)
    b.push(['bad', 'Phosphor closed unexpectedly last time. Sending a report (it includes the crash details, with your user name removed) helps get it fixed.', 'Send report', 'crashReport']);
  if (S.conflicts && S.conflicts.length)
    b.push(['bad', `${S.conflicts.join(', ')} is running and has the screen. Close it so Phosphor can use it.`, 'Close it', 'closeConflicts']);
  if (S.panel.state === 'searching' && (Date.now() - new Date(S.panel.since)) > 30000)
    b.push(['warn', own(NOT_FOUND, brand()) || NOT_FOUND.Thermalright]);
  const lhm = S.providers['LibreHardwareMonitor'];
  if (lhm && lhm !== 'ok' && !lhm.startsWith('starting'))
    b.push(['warn', S.setup && S.setup.running ? 'Setting up sensors: ' + S.setup.step
      : lhm.startsWith('stopped') ? 'Sensor library problem: ' + lhm.replace(/^stopped: (sidecar failed to start: )?/, '').replace(/ \(restarting\)$/, '')
      : 'Temperatures, clocks and fan speeds need a one-time setup.',
      S.setup && S.setup.running ? 'Details' : lhm.startsWith('stopped') ? 'Repair' : 'Set up automatically',
      S.setup && S.setup.running ? 'goSettings' : 'runSetup']);
  if (S.mediaError) b.push(['warn', 'Background: ' + S.mediaError]);
  if (S.themeError) b.push(['bad', S.themeError]);
  if (!S.admin) b.push(['info', 'Not running as admin. USB auto-repair and CPU temps need admin rights.']);
  $('#banners').innerHTML = b.map(([k, msg, btn, act]) =>
    `<div class="banner ${esc(k)}"><span>${esc(msg)}</span>${btn ? `<button class="btn small" data-act="${esc(act)}">${esc(btn)}</button>` : ''}</div>`).join('');
}
$('#banners').addEventListener('click', async e => {
  const act = e.target.dataset.act;
  if (act === 'closeConflicts') { try { await api('conflicts/close', { method: 'POST' }); toast('Closed. Connecting…'); } catch (err) { fail(err); } }
  if (act === 'goSettings') showTab('settings');
  if (act === 'crashReport') {
    try { await api('report', { method: 'POST' }); await api('crash/dismiss', { method: 'POST' }); toast('Opened a report on GitHub in your browser'); } catch (err) { fail(err); }
  }
  if (act === 'runSetup') { runSetup(); showTab('settings'); }
});

// ---------- display tab ----------
const liveImg = $('#livePreview');
// Ambient glow: the preview frame's average colour lights up the space
// around the screen, like the cooler does in a dark case.
const glowCanvas = document.createElement('canvas'); glowCanvas.width = glowCanvas.height = 8;
let glowAt = 0;
function sampleGlow() {
  if (Date.now() - glowAt < 1500 || !liveImg.naturalWidth) return;
  glowAt = Date.now();
  try {
    const g = glowCanvas.getContext('2d', { willReadFrequently: true });
    g.drawImage(liveImg, 0, 0, 8, 8);
    const d = g.getImageData(0, 0, 8, 8).data;
    let r = 0, gr = 0, b = 0, n = 0;
    for (let i = 0; i < d.length; i += 4) {
      const w = Math.max(d[i], d[i + 1], d[i + 2]); // weight bright, saturated pixels
      r += d[i] * w; gr += d[i + 1] * w; b += d[i + 2] * w; n += w;
    }
    if (n > 0) {
      const k = 255 / Math.max(1, Math.max(r, gr, b) / n);
      const c = [r, gr, b].map(v => Math.round(Math.min(255, (v / n) * k)));
      document.querySelector('.device').style.setProperty('--glow', `rgba(${c.join(',')},0.5)`);
    }
  } catch (e) { /* canvas unavailable: keep the default glow */ }
}
function refreshLive() {
  if (currentTab !== 'display' || document.hidden) return setTimeout(refreshLive, 400);
  liveImg.onload = () => { sampleGlow(); setTimeout(refreshLive, 200); };
  liveImg.onerror = () => setTimeout(refreshLive, 200);
  liveImg.src = img('preview.jpg');
}
refreshLive();

let briDragging = false;
let vivDragging = false;
function renderDisplayControls() {
  const c = S.config;
  if (!briDragging) { $('#brightness').value = c.brightness; $('#briVal').textContent = c.brightness + '%'; }
  if (!vivDragging) { $('#vivid').value = c.vivid; $('#vivVal').textContent = c.vivid ? c.vivid + '%' : 'off'; }
  $$('#orientation button').forEach(b => b.classList.toggle('on', +b.dataset.v === c.orientation));
  $$('#transition button').forEach(b => b.classList.toggle('on', b.dataset.v === c.transition));
  $$('#clockFormat button').forEach(b => b.classList.toggle('on', b.dataset.v === c.clockFormat));
  $('#splash').checked = !!c.splash;
}
const saveVivid = debounce(v => patchConfig(c => c.vivid = v).catch(fail).finally(() => vivDragging = false), 150);
$('#vivid').oninput = e => { vivDragging = true; $('#vivVal').textContent = +e.target.value ? e.target.value + '%' : 'off'; saveVivid(+e.target.value); };
$$('#clockFormat button').forEach(b => b.onclick = () => patchConfig(c => c.clockFormat = b.dataset.v).then(() => { renderDisplayControls(); thumbStamp = Date.now(); }).catch(fail));
$$('#transition button').forEach(b => b.onclick = () => patchConfig(c => c.transition = b.dataset.v).then(renderDisplayControls).catch(fail));
$('#splash').onchange = e => patchConfig(c => c.splash = e.target.checked).catch(fail);
$('#btnSplash').onclick = () => api('panel/splash', { method: 'POST' }).catch(fail);
async function patchConfig(fn) {
  const c = structuredClone(S.config); fn(c);
  S.config = await api('config', { method: 'PUT', body: c });
  return S.config;
}
const saveBrightness = debounce(v => patchConfig(c => c.brightness = v).catch(fail).finally(() => briDragging = false), 150);
$('#brightness').oninput = e => { briDragging = true; $('#briVal').textContent = e.target.value + '%'; saveBrightness(+e.target.value); };
$$('#orientation button').forEach(b => b.onclick = () => patchConfig(c => c.orientation = +b.dataset.v).then(renderDisplayControls).catch(fail));
$('#btnPause').onclick = () => api('panel/pause?on=' + (S.panel.state === 'paused' ? '0' : '1'), { method: 'POST' }).then(pollState).catch(fail);
$('#btnReconnect').onclick = () => api('panel/reconnect', { method: 'POST' }).then(() => toast('Reconnecting…')).catch(fail);
$('#btnRestartUsb').onclick = async () => {
  const b = $('#btnRestartUsb');
  b.disabled = true;
  toast('Repairing the USB device…');
  try { toast(await api('panel/restart', { method: 'POST' })); } catch (err) { fail(err); }
  finally { b.disabled = !S.admin; }
};

let galleryKey = '', thumbStamp = Date.now();
setInterval(() => { thumbStamp = Date.now(); galleryKey = ''; }, 15000);
function renderGallery() {
  const sc = S.screen || { width: 480, height: 480 };
  const ar = (sc.height / sc.width).toFixed(3);
  const key = JSON.stringify([S.themes, S.config.activeTheme, S.shown, thumbStamp, ar, sc.round]);
  if (key === galleryKey) return;
  galleryKey = key;
  // group by the family prefix ("Cyber Red - Core" -> "Cyber Red")
  const groups = new Map();
  for (const n of S.themes) {
    const fam = n.includes(' - ') ? n.split(' - ')[0] : (SHOWCASE.includes(n) ? 'Showcase' : 'Classic');
    if (!groups.has(fam)) groups.set(fam, []);
    groups.get(fam).push(n);
  }
  const wideScreen = sc.width / sc.height > 1.6;
  const order = [...groups.keys()].sort((a, b) => rankFam(a, wideScreen) - rankFam(b, wideScreen) || a.localeCompare(b));
  $('#gallery').innerHTML = order.map(fam => `<div class="gal-group">${esc(fam)}</div>` + groups.get(fam).map(n => `
    <div class="thumb ${n === S.config.activeTheme ? 'active' : ''}" data-name="${esc(n)}" title="Click to show · double-click to edit">
      ${n === S.shown && S.config.carousel ? '<span class="badge">ON SCREEN</span>' : n === S.config.activeTheme ? '<span class="badge">ACTIVE</span>' : ''}
      <img loading="lazy" src="/api/themes/${enc(n)}/thumb.jpg?${auth()}&s=240&ar=${ar}&v=${thumbStamp}">
      <div>${esc(n.includes(' - ') ? n.split(' - ').slice(1).join(' - ') : n)}</div></div>`).join('')).join('');
}
const SHOWCASE = ['Hyperdrive', 'Reactor Core'];
function rankFam(f, wide) { if (f === 'Wide') return wide ? -1 : 10; return own({ Showcase: 0, Daily: 1, Matrix: 2, 'Cyber Red': 3, Spectrum: 4, Vaporwave: 5, Classic: 9 }, f) ?? 6; }
// Hovering a theme plays it live in its card.
let hoverTimer = null;
$('#gallery').addEventListener('mouseover', e => {
  const t = e.target.closest('.thumb'); if (!t || t.dataset.live) return;
  $$('.thumb[data-live]').forEach(x => delete x.dataset.live);
  t.dataset.live = '1'; clearInterval(hoverTimer);
  const img = $('img', t), name = t.dataset.name;
  const tick = () => {
    if (!t.dataset.live) return clearInterval(hoverTimer);
    const next = new Image();
    next.onload = () => { if (t.dataset.live) img.src = next.src; };
    const sc = S.screen || { width: 480, height: 480 };
    next.src = `/api/themes/${enc(name)}/thumb.jpg?${auth()}&s=240&ar=${(sc.height / sc.width).toFixed(3)}&_=${Date.now()}`;
  };
  tick(); hoverTimer = setInterval(tick, 120);
});
$('#gallery').addEventListener('mouseleave', () => { $$('.thumb[data-live]').forEach(x => delete x.dataset.live); clearInterval(hoverTimer); });
$('#gallery').addEventListener('mouseout', e => {
  const t = e.target.closest('.thumb'); if (t && !t.contains(e.relatedTarget)) delete t.dataset.live;
});
$('#gallery').addEventListener('click', e => {
  const t = e.target.closest('.thumb'); if (!t) return;
  api(`themes/${enc(t.dataset.name)}/activate`, { method: 'POST' }).then(pollState).catch(fail);
});
$('#gallery').addEventListener('dblclick', e => {
  const t = e.target.closest('.thumb'); if (!t) return;
  edName = t.dataset.name; showTab('editor');
});
$('#btnNewTheme').onclick = async () => {
  const name = prompt('Name for the new theme:', 'My theme'); if (!name) return;
  try { edName = await api('themes', { method: 'POST', body: { name, from: '' } }); await pollState(); showTab('editor'); } catch (e) { fail(e); }
};
$('#importFile').onchange = async e => {
  const f = e.target.files[0]; if (!f) return;
  const fd = new FormData(); fd.append('file', f);
  try { const n = await api('themes/import', { method: 'POST', body: fd }); toast('Imported ' + n); pollState(); } catch (err) { fail(err); }
  e.target.value = '';
};

// ---------- sensors tab ----------
async function loadReadings() {
  const d = await api('sensors'); readings = d.readings || []; return d;
}
async function refreshSensors() {
  if (currentTab !== 'sensors') return;
  try {
    const d = await loadReadings();
    $('#providers').innerHTML = Object.entries(d.providers).map(([k, v]) => `<div><b>${esc(k)}</b>: ${esc(v)}</div>`).join('');
    const f = $('#sensorSearch').value.toLowerCase();
    let g = '', rows = '';
    for (const r of readings) {
      if (f && !(r.label + ' ' + r.key).toLowerCase().includes(f)) continue;
      if (r.group !== g) { g = r.group; rows += `<tr class="grp"><td colspan="3">${esc(g)}</td></tr>`; }
      rows += `<tr><td>${esc(r.label)}</td><td class="num">${esc(fmt(r.value))} ${esc(r.unit)}</td><td><code title="Click to copy">${esc(r.key)}</code></td></tr>`;
    }
    $('#sensorRows').innerHTML = rows || '<tr><td colspan="3" class="muted">No readings yet.</td></tr>';
  } catch (e) { /* ignore */ }
  setTimeout(refreshSensors, 1000);
}
const fmt = v => { v = +v; return Math.abs(v) >= 100 ? v.toFixed(0) : v.toFixed(1); };
$('#sensorRows').addEventListener('click', e => { if (e.target.tagName === 'CODE') { navigator.clipboard?.writeText(e.target.textContent); toast('Copied ' + e.target.textContent); } });

// ---------- log tab ----------
async function refreshLog() {
  if (currentTab !== 'log') return;
  try {
    const d = await api('logs');
    const el = $('#log'); const atBottom = el.scrollHeight - el.scrollTop - el.clientHeight < 40;
    el.innerHTML = d.entries.map(e => `<div class="${esc(e.level)}">${esc(new Date(e.time).toLocaleTimeString())}  ${esc(String(e.level).padEnd(5))} ${esc(e.msg)}</div>`).join('');
    if (atBottom) el.scrollTop = el.scrollHeight;
  } catch (e) { }
  setTimeout(refreshLog, 2000);
}
$('#openLogs').onclick = () => api('open?what=logs', { method: 'POST' });

// ---------- diagnostics tab ----------
async function refreshDiag() {
  if (currentTab !== 'diag') return;
  try {
    const d = await api('diagnostics');
    $('#diagChecks').innerHTML = d.checks.map(c =>
      `<div class="diag-row"><span class="dot ${c.status === 'ok' ? 'ok' : c.status === 'info' ? '' : esc(c.status)}"></span><b>${esc(c.name)}</b><span class="muted">${esc(c.detail)}</span></div>`).join('');
    const t = d.transport, l = d.loop, p = d.process;
    const n = (v, digits = 1) => (v ?? 0).toFixed(digits);
    const rows = [
      ['Frames sent', t.framesSent.toLocaleString()], ['Write time (avg / 95% / worst)', `${n(t.latencyAvgMs)} / ${n(t.latencyP95Ms)} / ${n(t.latencyMaxMs)} ms`],
      ['Failed writes', t.writeFailures], ['Frames replaced before sending', t.superseded.toLocaleString()], ['Identical frames skipped', t.duplicates.toLocaleString()],
      ['Dropped off USB', t.dropOffs], ['Reconnects', t.sessions > 0 ? t.sessions - 1 : 0],
      ['Render loop', `${l.mode}, target ${l.targetFps || 0} fps`], ['Draw + encode time (avg / worst)', `${n(l.avgMs)} / ${n(l.maxMs)} ms`], ['Frame size', `${n(l.payloadKb)} KB`],
      ['Memory (working set / Go heap)', `${p.rssMb ? n(p.rssMb) + ' MB' : '?'} / ${n(p.heapMb)} MB`], ['Garbage collections', `${p.gcRuns} (${n(p.gcPerMinute)}/min, longest ${n(p.gcMaxMs, 2)} ms)`],
      ['Open handles', p.handles || '?'], ['Goroutines', p.goroutines], ['Running for', p.uptime],
    ];
    $('#diagNums').innerHTML = rows.map(([k, v]) => `<div class="muted">${esc(k)}</div><div>${esc(v)}</div>`).join('');
  } catch (e) { fail(e); }
}
setInterval(refreshDiag, 3000);
$('#diagRefresh').onclick = refreshDiag;
$('#diagExport').onclick = () => {
  const a = document.createElement('a');
  a.href = `/api/diagnostics.txt?${auth()}`; a.download = 'phosphor-diagnostics.txt';
  document.body.appendChild(a); a.click(); a.remove();
};

// ---------- settings tab ----------
const SET_FIELDS = ['fps', 'videoFps', 'quality', 'fahrenheit', 'smoothValues', 'weatherOn', 'weatherPlace', 'carousel', 'carouselSeconds', 'nightMode', 'nightStart', 'nightEnd', 'nightBrightness', 'allowDeviceReset', 'closeTRCC', 'screenOffWithDisplay', 'lightSync', 'healthCheck', 'verbose', 'lhmPath', 'ffmpegPath'];
function fillSettings() {
  if (!S) return setTimeout(fillSettings, 300);
  const c = S.config;
  for (const k of SET_FIELDS) {
    const el = $('#s_' + k); if (!el) continue;
    if (el.type === 'checkbox') el.checked = !!c[k]; else el.value = c[k] ?? '';
  }
  $('#s_autostart').checked = S.autostart;
  $('#s_brand').innerHTML = S.brands.map(b => `<option ${b === (c.brand || 'Thermalright') ? 'selected' : ''}>${esc(b)}</option>`).join('');
  fillScreens(c.brand || 'Thermalright', c.screen);
  $('#qVal').textContent = c.quality; $('#nbVal').textContent = c.nightBrightness + '%';
  $('#s_carouselThemes').innerHTML = S.themes.map(n => `<label class="check"><input type="checkbox" value="${esc(n)}" ${c.carouselThemes?.includes(n) ? 'checked' : ''}> ${esc(n)}</label>`).join('');
  $('#lhmFound').textContent = S.lhm ? 'Using: ' + S.lhm : 'LibreHardwareMonitorLib.dll not found yet.';
  $('#ffFound').textContent = S.ffmpeg ? 'Using: ' + S.ffmpeg : 'ffmpeg.exe not found, so video backgrounds are off.';
  fillWeather();
  $('#adminNote').textContent = S.admin ? 'Running as administrator.' : 'Needs Phosphor to run as administrator (it does when started normally).';
}
function fillScreens(b, cur) {
  $('#s_screen').innerHTML = `<option value="">Detect it when connected</option>` + S.screens.filter(x => x.brand === b)
    .map(x => `<option value="${esc(x.id)}" ${x.id === cur ? 'selected' : ''}>${esc(x.label)}${x.examples ? ' · ' + esc(x.examples) : ''}</option>`).join('');
}
$('#s_brand').onchange = e => fillScreens(e.target.value, '');
$('#s_quality').oninput = e => $('#qVal').textContent = e.target.value;
$('#s_nightBrightness').oninput = e => $('#nbVal').textContent = e.target.value + '%';
$('#saveSettings').onclick = async () => {
  try {
    await patchConfig(c => {
      for (const k of SET_FIELDS) {
        const el = $('#s_' + k); if (!el) continue;
        c[k] = el.type === 'checkbox' ? el.checked : (el.type === 'number' || el.type === 'range' || el.tagName === 'SELECT') ? +el.value : el.value.trim();
      }
      c.carouselThemes = $$('#s_carouselThemes input:checked').map(i => i.value);
      c.brand = $('#s_brand').value; c.screen = $('#s_screen').value; pickThemeFor(c);
    });
    if ($('#s_autostart').checked !== S.autostart) await api('autostart?on=' + ($('#s_autostart').checked ? 1 : 0), { method: 'POST' });
    await pollState(); fillSettings();
    $('#settingsSaved').textContent = 'Saved ' + new Date().toLocaleTimeString();
  } catch (e) { fail(e); }
};
// The lights react at once: a tick that waits for "Save settings" looks broken.
$('#s_lightSync').onchange = () => $('#saveSettings').click();
$('#openData').onclick = () => api('open', { method: 'POST' });
function fillWeather() {
  const other = !!SCREEN && SCREEN !== 'main';
  $('#weatherOther').hidden = !other; $('#weatherMain').hidden = other;
  if (other) return;
  const st = (S.providers || {})['Weather'] || '';
  const on = $('#s_weatherOn').checked;
  $('#weatherPlaceRow').hidden = !on;
  const saved = S.config.weatherOn;
  let msg = 'Off. Nothing is sent anywhere.', bad = false;
  if (on && !saved) msg = 'Click Save settings to turn it on.';
  else if (on && (st === 'off' || st === '' || st === 'starting')) msg = 'Checking…';
  else if (on && st.startsWith('ok')) msg = '✓ ' + st.slice(4, -1) + '. Updates every 15 minutes.';
  else if (on) { msg = st.charAt(0).toUpperCase() + st.slice(1); bad = true; }
  $('#weatherStatus').textContent = msg;
  $('#weatherStatus').className = 'small ' + (bad ? 'warn-text' : 'muted');
}
$('#s_weatherOn').onchange = fillWeather;

// ---------- theme editor ----------
let edName = null, T = null, sel = 'bg', boxes = [], media = [];
const KIND_LABEL = { sensor: 'Sensor', ring: 'Ring', bar: 'Bar', graph: 'Graph', clock: 'Clock', text: 'Text', image: 'Image', rect: 'Rect', brackets: 'HUD', sun: 'Sun', grid: 'Grid', scanlines: 'Lines', rain: 'Rain', warp: 'Warp', calendar: 'Calendar', weather: 'Weather' };

async function editorOpen() {
  if (!S) return setTimeout(editorOpen, 300);
  if (!fonts.length) fonts = await api('fonts').catch(() => []);
  await loadReadings().catch(() => {});
  if (!edName || !S.themes.includes(edName)) edName = S.config.activeTheme;
  $('#edTheme').innerHTML = S.themes.map(n => `<option ${n === edName ? 'selected' : ''}>${esc(n)}</option>`).join('');
  await loadTheme(edName);
}
$('#edTheme').onchange = e => loadTheme(e.target.value);

async function loadTheme(name) {
  try {
    edName = name; T = await api('themes/' + enc(name)); T.widgets = T.widgets || [];
    media = await api(`themes/${enc(name)}/media`).catch(() => []) || [];
    $('#edCanvas').style.aspectRatio = `${T.width || 480} / ${T.height || 480}`;
    $('#edCanvas').classList.toggle('round', !!(S.screen && S.screen.round) && T.width === T.height);
    sel = 'bg'; renderLayers(); renderProps(); refreshEdit();
  } catch (e) { fail(e); }
}

const saveTheme = debounce(async () => {
  try {
    await api('themes/' + enc(edName), { method: 'PUT', body: T });
    $('#edSaved').textContent = 'Saved ' + new Date().toLocaleTimeString();
    refreshEdit();
  } catch (e) { fail(e); }
}, 250);
function changed(relayer = false) { if (relayer) renderLayers(); $('#edSaved').textContent = 'Saving…'; saveTheme(); }

// Keep the editor preview moving for animated themes.
setInterval(() => {
  if (currentTab !== 'editor' || !T || dragging || document.hidden) return;
  const next = new Image();
  next.onload = () => { if (!dragging) $('#edImg').src = next.src; };
  next.src = `/api/themes/${enc(edName)}/edit.jpg?${auth()}&_=${Date.now()}`;
}, 200);

let editTimer;
function refreshEdit() {
  clearTimeout(editTimer);
  if (!T) return;
  const im = $('#edImg');
  im.onload = im.onerror = null;
  im.src = `/api/themes/${enc(edName)}/edit.jpg?${auth()}&_=${Date.now()}`;
  api(`themes/${enc(edName)}/boxes`).then(d => { boxes = d.boxes || []; drawBoxes(); }).catch(() => {});
  editTimer = setTimeout(() => { if (currentTab === 'editor' && !dragging) refreshEdit(); else editTimer = setTimeout(refreshEdit, 1000); }, 1000);
}

function scale() { return $('#edCanvas').clientWidth / (T.width || 480); }
let boxesKey = '';
function drawBoxes(force = false) {
  if (dragging) return;
  const k = scale();
  const key = JSON.stringify([boxes, sel, k, T.widgets.map(w => w.hidden)]);
  if (key === boxesKey && !force) return;
  boxesKey = key;
  $('#edBoxes').innerHTML = boxes.map(b => {
    const w = T.widgets.find(x => x.id === b.id); if (!w || w.hidden) return '';
    return `<div class="box ${b.id === sel ? 'sel' : ''}" data-id="${esc(b.id)}" style="left:${+b.x * k}px;top:${+b.y * k}px;width:${+b.w * k}px;height:${+b.h * k}px"></div>`;
  }).join('');
}
window.addEventListener('resize', () => T && drawBoxes());

// Hit-test in JS so overlapping widgets stay reachable: the topmost widget
// under the cursor wins, the selected one can always be dragged, and
// clicking again without moving selects the next one underneath.
function hits(e) {
  const r = $('#edCanvas').getBoundingClientRect(), k = scale();
  const x = (e.clientX - r.left) / k, y = (e.clientY - r.top) / k;
  const order = T.widgets.map(w => w.id);
  return boxes.filter(b => { const w = T.widgets.find(q => q.id === b.id); return w && !w.hidden && x >= b.x - 3 && x <= b.x + b.w + 3 && y >= b.y - 3 && y <= b.y + b.h + 3; })
    .sort((a, b) => (bgish(a.id) - bgish(b.id)) || (order.indexOf(b.id) - order.indexOf(a.id))).map(b => b.id);
}
// Full-screen effect layers shouldn't swallow clicks meant for widgets.
function bgish(id) {
  const k = (T.widgets.find(w => w.id === id) || {}).kind;
  return ['scanlines', 'grid', 'sun', 'brackets', 'rain', 'warp'].includes(k) ? 1 : 0;
}
let dragging = null;
$('#edBoxes').addEventListener('mousedown', e => {
  const c = hits(e);
  if (!c.length) { select('bg'); return; }
  const wasSel = c.includes(sel);
  const id = wasSel ? sel : c[0];
  const w = T.widgets.find(x => x.id === id);
  if (!wasSel) select(id);
  dragging = { w, sx: e.clientX, sy: e.clientY, ox: w.x, oy: w.y, moved: false, cycle: wasSel ? c : null };
  e.preventDefault();
});
window.addEventListener('mousemove', e => {
  if (!dragging) return;
  const k = scale(); const dx = (e.clientX - dragging.sx) / k, dy = (e.clientY - dragging.sy) / k;
  if (Math.abs(dx) + Math.abs(dy) > 1) dragging.moved = true;
  if (!dragging.moved) return;
  dragging.w.x = Math.round(dragging.ox + dx); dragging.w.y = Math.round(dragging.oy + dy);
  const sb = $(`.box[data-id="${CSS.escape(dragging.w.id)}"]`), b = boxes.find(q => q.id === dragging.w.id);
  if (sb && b) { sb.style.left = (b.x + dragging.w.x - dragging.ox) * k + 'px'; sb.style.top = (b.y + dragging.w.y - dragging.oy) * k + 'px'; }
});
window.addEventListener('mouseup', () => {
  if (!dragging) return;
  const d = dragging; dragging = null;
  if (d.moved) {
    const b = boxes.find(q => q.id === d.w.id); if (b) { b.x += d.w.x - d.ox; b.y += d.w.y - d.oy; }
    renderProps(); changed(); drawBoxes(true);
  } else if (d.cycle && d.cycle.length > 1) {
    select(d.cycle[(d.cycle.indexOf(sel) + 1) % d.cycle.length]);
  }
});
document.addEventListener('keydown', e => {
  if (currentTab !== 'editor' || sel === 'bg' || ['INPUT', 'SELECT', 'TEXTAREA'].includes(document.activeElement.tagName)) return;
  const w = T.widgets.find(x => x.id === sel); if (!w) return;
  const step = e.shiftKey ? 10 : 1;
  const mv = { ArrowLeft: [-step, 0], ArrowRight: [step, 0], ArrowUp: [0, -step], ArrowDown: [0, step] }[e.key];
  if (mv) { w.x += mv[0]; w.y += mv[1]; e.preventDefault(); renderProps(); changed(); }
  if (e.key === 'Delete') { removeWidget(w.id); e.preventDefault(); }
});

function select(id) { sel = id; renderLayers(); renderProps(); drawBoxes(true); }

function renderLayers() {
  $('#bgLayer').classList.toggle('sel', sel === 'bg');
  // Top of the list = drawn last (on top), like an image editor.
  $('#layers').innerHTML = [...T.widgets].reverse().map(w => `
    <div class="layer ${w.id === sel ? 'sel' : ''} ${w.hidden ? 'hidden' : ''}" data-id="${esc(w.id)}">
      <span class="kind">${esc(own(KIND_LABEL, w.kind) || w.kind)}</span><span class="nm">${esc(w.name || w.text || w.sensor || w.kind)}</span>
      <span class="ic" data-a="up" title="Bring forward">▲</span><span class="ic" data-a="down" title="Send backward">▼</span>
      <span class="ic" data-a="hide" title="Show / hide">${w.hidden ? '◌' : '●'}</span><span class="ic" data-a="dup" title="Duplicate">⧉</span><span class="ic" data-a="del" title="Delete">✕</span>
    </div>`).join('');
}
$('#bgLayer').onclick = () => select('bg');
$('#layers').addEventListener('click', e => {
  const row = e.target.closest('.layer'); if (!row) return;
  const id = row.dataset.id, i = T.widgets.findIndex(w => w.id === id), a = e.target.dataset.a;
  if (!a) return select(id);
  const W = T.widgets;
  if (a === 'up' && i < W.length - 1) [W[i], W[i + 1]] = [W[i + 1], W[i]];
  if (a === 'down' && i > 0) [W[i], W[i - 1]] = [W[i - 1], W[i]];
  if (a === 'hide') W[i].hidden = !W[i].hidden;
  if (a === 'dup') { const c = structuredClone(W[i]); c.id = newId(); c.x += 12; c.y += 12; c.name = (c.name || c.kind) + ' copy'; W.splice(i + 1, 0, c); sel = c.id; }
  if (a === 'del') return removeWidget(id);
  changed(true); renderProps();
});
function removeWidget(id) { T.widgets = T.widgets.filter(w => w.id !== id); sel = 'bg'; changed(true); renderProps(); }
const newId = () => 'w' + Math.random().toString(36).slice(2, 8);

// Under the button, right edges aligned, never taller than the room left
// in the window (it scrolls inside itself then).
function placeAddMenu() {
  const m = $('#addMenu'); if (!m.classList.contains('open')) return;
  const b = $('#addBtn').getBoundingClientRect();
  m.style.maxHeight = '';
  let top = b.bottom + 4;
  const room = innerHeight - top - 8;
  if (room < 180 && b.top > room) { // more room above: open upwards
    m.style.maxHeight = (b.top - 12) + 'px';
    top = Math.max(8, b.top - 4 - m.offsetHeight);
  } else m.style.maxHeight = room + 'px';
  m.style.top = top + 'px';
  m.style.left = Math.max(8, Math.min(b.right - m.offsetWidth, innerWidth - m.offsetWidth - 8)) + 'px';
}
$('#addBtn').onclick = e => { e.stopPropagation(); $('#addMenu').classList.toggle('open'); placeAddMenu(); };
addEventListener('resize', () => $('#addMenu').classList.remove('open'));
addEventListener('scroll', e => { if (e.target !== $('#addMenu')) $('#addMenu').classList.remove('open'); }, true);
document.addEventListener('click', () => $('#addMenu').classList.remove('open'));
$('#addMenu').addEventListener('click', e => {
  const kind = e.target.dataset.kind; if (!kind) return;
  const cx = (T.width || 480) / 2, cy = (T.height || 480) / 2;
  const base = { id: newId(), kind, name: own(KIND_LABEL, kind), x: cx, y: cy, color: '#ffffff', size: 32, align: 'center' };
  const d = {
    sensor: { sensor: 'cpu.temp', showUnit: true, size: 40 },
    ring: { sensor: 'cpu.temp', w: 200, thickness: 16, min: 20, max: 100, startAngle: -135, sweep: 270, color: '#5cc8ff', color2: '#ffffff22', color3: '#ff5d6c', warn: 85 },
    bar: { sensor: 'cpu.usage', x: cx - 150, w: 300, h: 14, radius: 7, min: 0, max: 100, color: '#5cc8ff', color2: '#ffffff22' },
    graph: { sensor: 'cpu.temp', x: cx - 180, y: cy - 60, w: 360, h: 120, min: 20, max: 100, history: 60, radius: 8, thickness: 12, color: '#5cc8ff', color2: '#ffffff10' },
    clock: { format: 'HH:mm', size: 56 },
    text: { text: 'Text' },
    image: { x: cx - 80, y: cy - 80, w: 160, h: 160 },
    rect: { x: cx - 100, y: cy - 50, w: 200, h: 100, radius: 12, color: '#ffffff22' },
    brackets: { x: 20, y: 20, w: (T.width || 480) - 40, h: (T.height || 480) - 40, thickness: 3, radius: 36, color: '#ff003c', glow: 6 },
    sun: { y: cy - 20, w: 220, gradient: ['#ffe66d', '#ff9f1c', '#ff2975', '#c2187a'], count: 8, spin: 0.15, glow: 10 },
    grid: { x: 0, y: cy + 60, w: T.width || 480, h: (T.height || 480) - cy - 60, color: '#ff2bd6', count: 10, thickness: 2, spin: 0.35, glow: 4 },
    scanlines: { x: 0, y: 0, w: 0, h: 0, color: '#00000050', thickness: 3 },
    rain: { x: 0, y: 0, w: T.width || 480, h: T.height || 480, size: 16, color: '#d6ffe0', color2: '#00ff66', speed: 1, sensor: 'cpu.usage', min: 0, max: 100, name: 'Digital rain' },
    warp: { x: 0, y: 0, w: T.width || 480, h: T.height || 480, count: 240, speed: 0.45, sensor: 'gpu.usage', min: 0, max: 100, gradient: ['#3d4bff', '#00d0ff', '#ffffff'], name: 'Warp starfield' },
    calendar: { x: cx - 150, y: cy - 130, w: 300, h: 260, size: 20, font: 'Rajdhani Bold', color: '#e8eef7', color2: '#ffffff70', color3: '#4fc3f7', format: 'month' },
    weather: { x: cx - 150, y: cy - 60, w: 300, h: 120, size: 52, font: 'Rajdhani Bold', color: '#ffffff', color2: '#ffffffa0', format: 'full' },
    orbit: { kind: 'ring', sensor: '', w: 320, thickness: 4, segments: 6, gap: 24, startAngle: 0, sweep: 360, rotate: 30, color: '#7fdcff', glow: 4, name: 'Spinning ring' },
  }[kind];
  const w = Object.assign(base, d);
  if (d && d.kind) w.kind = d.kind;
  T.widgets.push(w); sel = w.id; changed(true); renderProps();
});

$('#edActivate').onclick = () => api(`themes/${enc(edName)}/activate`, { method: 'POST' }).then(() => { toast('Now on the screen'); pollState(); }).catch(fail);
$('#edDuplicate').onclick = async () => {
  const n = prompt('Name for the copy:', edName + ' copy'); if (!n) return;
  try { edName = await api('themes', { method: 'POST', body: { name: n, from: edName } }); await pollState(); editorOpen(); } catch (e) { fail(e); }
};
$('#edRename').onclick = async () => {
  const n = prompt('New name:', edName); if (!n || n === edName) return;
  try { await api(`themes/${enc(edName)}/rename?to=${enc(n)}`, { method: 'POST' }); edName = n; await pollState(); editorOpen(); } catch (e) { fail(e); }
};
$('#edExport').onclick = () => { location.href = `/api/themes/${enc(edName)}/export?${auth()}`; };
$('#edDelete').onclick = async () => {
  if (!confirm(`Delete theme "${edName}"? This can't be undone.`)) return;
  try { await api('themes/' + enc(edName), { method: 'DELETE' }); edName = null; await pollState(); editorOpen(); } catch (e) { fail(e); }
};

// ----- property forms -----
function F(label, key, type = 'text', o = {}) { return { label, key, type, ...o }; }
const TEXT_STYLE = [F('Font', 'font', 'font'), F('Size', 'size', 'number'), F('Color', 'color', 'color'), F('Align', 'align', 'select', { opts: ['left', 'center', 'right'] }), F('Shadow', 'shadow', 'check')];
const GAUGE = [F('Sensor', 'sensor', 'sensor'), F('Min', 'min', 'number'), F('Max', 'max', 'number'), F('Fill color', 'color', 'color'), F('Track color', 'color2', 'color'), F('Warn at', 'warn', 'number', { hint: '0 = off' }), F('Warn color', 'color3', 'color')];
const FX_TEXT = [F('Effects', '', 'section'), F('Gradient', 'gradient', 'gradient'), F('Flow speed', 'spin', 'number', { step: 0.05, hint: 'cycles/s, 0 = still' }), F('Neon glow', 'glow', 'number', { hint: 'px' }), F('Glitch split', 'chroma', 'number', { hint: 'px' }), F('Split color A', 'color2', 'color'), F('Split color B', 'color3', 'color')];
const FX_GAUGE = [F('Effects', '', 'section'), F('Gradient', 'gradient', 'gradient'), F('Flow speed', 'spin', 'number', { step: 0.05, hint: 'cycles/s' }), F('Neon glow', 'glow', 'number', { hint: 'px' }), F('Segments', 'segments', 'number', { hint: '0 = solid' }), F('Segment gap', 'gap', 'number', { step: 0.5 })];
const FX_SHAPE = [F('Effects', '', 'section'), F('Gradient', 'gradient', 'gradient'), F('Flow speed', 'spin', 'number', { step: 0.05 }), F('Neon glow', 'glow', 'number', { hint: 'px' })];
const FORMS = {
  text: [F('Text', 'text', 'text', { wide: true }), ...TEXT_STYLE, ...FX_TEXT],
  sensor: [F('Sensor', 'sensor', 'sensor'), F('Decimals', 'decimals', 'number'), F('Show unit', 'showUnit', 'check'), F('Unit override', 'unit'), F('Prefix', 'text'), F('Suffix', 'suffix'), ...TEXT_STYLE, ...FX_TEXT],
  clock: [F('Format', 'format', 'clock', { wide: true }), F('Prefix', 'text'), F('Suffix', 'suffix'), ...TEXT_STYLE, ...FX_TEXT],
  bar: [F('Width', 'w', 'number'), F('Height', 'h', 'number'), ...GAUGE, F('Corner radius', 'radius', 'number'), F('Vertical', 'vertical', 'check'), ...FX_GAUGE],
  ring: [F('Diameter', 'w', 'number'), F('Thickness', 'thickness', 'number'), F('Start angle', 'startAngle', 'number'), F('Sweep', 'sweep', 'number'), ...GAUGE, ...FX_GAUGE, F('Spin', 'rotate', 'number', { hint: '°/s; no sensor = decorative' })],
  graph: [F('Width', 'w', 'number'), F('Height', 'h', 'number'), ...GAUGE, F('Seconds shown', 'history', 'number'), F('Corner radius', 'radius', 'number'), F('Line weight', 'thickness', 'number'), ...FX_SHAPE],
  image: [F('Width', 'w', 'number'), F('Height', 'h', 'number'), F('Image', 'media', 'media', { wide: true }), F('Neon glow', 'glow', 'number', { hint: 'px' })],
  rect: [F('Width', 'w', 'number'), F('Height', 'h', 'number'), F('Color', 'color', 'color'), F('Corner radius', 'radius', 'number'), ...FX_SHAPE],
  brackets: [F('Width', 'w', 'number'), F('Height', 'h', 'number'), F('Color', 'color', 'color'), F('Line weight', 'thickness', 'number'), F('Corner length', 'radius', 'number'), ...FX_SHAPE],
  sun: [F('Diameter', 'w', 'number'), F('Bands', 'count', 'number'), F('Colors (top → bottom)', 'gradient', 'gradient'), F('Band drift speed', 'spin', 'number', { step: 0.05 }), F('Neon glow', 'glow', 'number', { hint: 'px' })],
  grid: [F('Width', 'w', 'number'), F('Height', 'h', 'number'), F('Color', 'color', 'color'), F('Lines', 'count', 'number'), F('Line weight', 'thickness', 'number'), F('Scroll speed', 'spin', 'number', { step: 0.05 }), F('Neon glow', 'glow', 'number', { hint: 'px' })],
  rain: [F('Width', 'w', 'number'), F('Height', 'h', 'number'), F('Glyph size', 'size', 'number'), F('Font', 'font', 'font'), F('Head color', 'color', 'color'), F('Trail color', 'color2', 'color'), F('Speed', 'speed', 'number', { step: 0.1 }), F('Speed up with', 'sensor', 'sensor'), F('Idle at', 'min', 'number'), F('Full speed at', 'max', 'number'), F('Neon glow', 'glow', 'number', { hint: 'px' })],
  warp: [F('Width', 'w', 'number'), F('Height', 'h', 'number'), F('Stars', 'count', 'number'), F('Speed', 'speed', 'number', { step: 0.05 }), F('Color', 'color', 'color'), F('Colors (far → near)', 'gradient', 'gradient'), F('Speed up with', 'sensor', 'sensor'), F('Idle at', 'min', 'number'), F('Full speed at', 'max', 'number'), F('Neon glow', 'glow', 'number', { hint: 'px' })],
  calendar: [F('Style', 'format', 'select', { opts: [['month', 'Month'], ['week', 'This week']] }), F('Width', 'w', 'number'), F('Height', 'h', 'number'), F('Font', 'font', 'font'), F('Size', 'size', 'number'), F('Day color', 'color', 'color'), F('Labels color', 'color2', 'color'), F('Today color', 'color3', 'color'), F('Header', 'text', 'text', { hint: '"-" hides it' }), F('Effects', '', 'section'), F('Today gradient', 'gradient', 'gradient'), F('Neon glow', 'glow', 'number', { hint: 'px' })],
  weather: [F('Style', 'format', 'select', { opts: [['full', 'Icon, temp and details'], ['compact', 'Icon and temp'], ['icon', 'Icon only']] }), F('Width', 'w', 'number'), F('Height', 'h', 'number'), F('Font', 'font', 'font'), F('Size', 'size', 'number'), F('Color', 'color', 'color'), F('Details color', 'color2', 'color'), F('Neon glow', 'glow', 'number', { hint: 'px' })],
  scanlines: [F('Color', 'color', 'color', { hint: 'use transparency' }), F('Spacing', 'thickness', 'number'), F('Width (0 = full)', 'w', 'number'), F('Height', 'h', 'number')],
};
const BG_FORM = [
  F('Type', 'kind', 'select', { opts: [['color', 'Solid color'], ['gradient', 'Gradient'], ['image', 'Image'], ['gif', 'Animated GIF'], ['video', 'Video (needs ffmpeg)'], ['screen', 'Mirror part of the desktop']], wide: true }),
  F('Color', 'color', 'color'), F('Color 2', 'color2', 'color', { show: b => b.kind === 'gradient' }), F('Angle', 'angle', 'number', { show: b => b.kind === 'gradient' }),
  F('File', 'media', 'media', { wide: true, show: b => ['image', 'gif', 'video'].includes(b.kind) }),
  F('Fit', 'fit', 'select', { opts: ['cover', 'contain', 'stretch'], show: b => ['image', 'gif', 'video', 'screen'].includes(b.kind) }),
  F('Darken', 'dim', 'number', { hint: '0 – 1', step: 0.05, show: b => ['image', 'gif', 'video', 'screen'].includes(b.kind) }),
  F('Screen X', 'screen.x', 'number', { show: b => b.kind === 'screen' }), F('Screen Y', 'screen.y', 'number', { show: b => b.kind === 'screen' }),
  F('Width (0 = full)', 'screen.w', 'number', { show: b => b.kind === 'screen' }), F('Height', 'screen.h', 'number', { show: b => b.kind === 'screen' }),
];
const GRADS = {
  'Spectrum': ['Spectrum'], 'Cyber Red': ['Cyber Red'], 'Vaporwave': ['Vaporwave'], 'Synthwave': ['Synthwave'], 'Ice': ['Ice'], 'Toxic': ['Toxic'],
  'Heat': ['#5c0011', '#ff003c', '#ff7a00'], 'Sunset sun': ['#ffe66d', '#ff9f1c', '#ff2975', '#c2187a'],
};
const CLOCKS = ['HH:mm', 'HH:mm:ss', 'h:mm tt', 'dddd', 'ddd d MMM', 'dddd, d MMMM', 'd/M/yyyy', 'M/d/yyyy', 'yyyy-MM-dd'];

const getK = (o, k) => k.split('.').reduce((a, p) => a?.[p], o);
function setK(o, k, v) { const p = k.split('.'); let a = o; for (const x of p.slice(0, -1)) a = a[x] = a[x] || {}; a[p.at(-1)] = v; }

function sensorOptions(cur) {
  let g = '', out = '<option value="">Pick a sensor</option>';
  const keys = new Set();
  for (const r of readings) {
    if (r.group !== g) { if (g) out += '</optgroup>'; g = r.group; out += `<optgroup label="${esc(g)}">`; }
    keys.add(r.key);
    out += `<option value="${esc(r.key)}" ${r.key === cur ? 'selected' : ''}>${esc(r.label)} (${fmt(r.value)} ${esc(r.unit)})</option>`;
  }
  if (g) out += '</optgroup>';
  if (cur && !keys.has(cur)) out += `<option value="${esc(cur)}" selected>${esc(cur)} (no reading yet)</option>`;
  return out;
}

function fieldHTML(f, obj) {
  const v = getK(obj, f.key);
  const id = 'p_' + f.key.replace('.', '_');
  const wide = f.wide || ['sensor', 'font', 'media', 'clock', 'gradient'].includes(f.type) ? ' style="grid-column:1/-1"' : '';
  let input;
  switch (f.type) {
    case 'section': return `<div class="sect">${f.label}</div>`;
    case 'gradient': {
      const txt = Array.isArray(v) ? v.join(', ') : '';
      const preset = Array.isArray(v) && v.length === 1 && own(GRADS, v[0]) ? v[0] : (Object.keys(GRADS).find(k => GRADS[k].join(',') === (v || []).join(',')) || '');
      input = `<div class="colorf"><select data-grad-preset="${f.key}"><option value="">${txt ? 'Custom' : 'None (use color)'}</option>${Object.keys(GRADS).map(k => `<option ${k === preset ? 'selected' : ''}>${esc(k)}</option>`).join('')}</select></div>
        <input type="text" data-k="${f.key}" data-t="list" value="${esc(txt)}" placeholder="#ff0040, #00d0ff, …" style="margin-top:4px">`;
      break;
    }
    case 'number': input = `<input type="number" id="${id}" data-k="${f.key}" data-t="number" step="${f.step || 1}" value="${esc(v ?? 0)}">`; break;
    case 'check': return `<label class="check"${wide}><input type="checkbox" data-k="${f.key}" data-t="check" ${v ? 'checked' : ''}> ${f.label}</label>`;
    case 'select': input = `<select data-k="${f.key}">${f.opts.map(o => { const [val, lab] = Array.isArray(o) ? o : [o, o]; return `<option value="${val}" ${val === v ? 'selected' : ''}>${lab}</option>`; }).join('')}</select>`; break;
    case 'color': {
      const hex = typeof v === 'string' && /^#[0-9a-f]{6}/i.test(v) ? v.slice(0, 7) : '#ffffff';
      input = `<div class="colorf"><input type="color" data-pick="${f.key}" value="${hex}"><input type="text" data-k="${f.key}" value="${esc(v || '')}" placeholder="#rrggbb[aa]"></div>`; break;
    }
    case 'sensor': input = `<select data-k="${f.key}">${sensorOptions(v)}</select>`; break;
    case 'font': input = `<select data-k="${f.key}"><option value="">Default (Go Medium)</option>${fonts.map(n => `<option ${n === v ? 'selected' : ''}>${esc(n)}</option>`).join('')}</select>`; break;
    case 'clock': input = `<input type="text" data-k="${f.key}" value="${esc(v || 'HH:mm')}" list="clockList"><datalist id="clockList">${CLOCKS.map(c => `<option value="${c}">`).join('')}</datalist>`; break;
    case 'media': input = `<div class="colorf"><select data-k="${f.key}"><option value="">None</option>${media.map(m => `<option ${m === v ? 'selected' : ''}>${esc(m)}</option>`).join('')}</select><label class="btn small">Upload<input type="file" data-upload="${f.key}" hidden></label></div>`; break;
    default: input = `<input type="text" data-k="${f.key}" value="${esc(v ?? '')}">`;
  }
  return `<label class="field"${wide}>${f.label}${f.hint ? ` <span class="muted">(${f.hint})</span>` : ''}${input}</label>`;
}

function renderProps() {
  if (!T) return;
  let target, form, title;
  if (sel === 'bg') { target = T.background = T.background || { kind: 'color' }; form = BG_FORM.filter(f => !f.show || f.show(target)); title = 'Background'; }
  else {
    target = T.widgets.find(w => w.id === sel); if (!target) { sel = 'bg'; return renderProps(); }
    title = (own(KIND_LABEL, target.kind) || target.kind) + ' properties';
    form = [F('Name', 'name', 'text', { wide: true }), F('X', 'x', 'number'), F('Y', 'y', 'number'), ...(own(FORMS, target.kind) || []), F('Opacity', 'opacity', 'number', { step: 0.05, hint: '0 = solid' })];
  }
  $('#propsTitle').textContent = title;
  $('#props').innerHTML = `<div class="pgrid">${form.map(f => fieldHTML(f, target)).join('')}</div>` +
    (sel === 'bg' ? '' : '<p class="muted small">Ring & text X/Y are the centre (or the alignment edge); bars, graphs, images and rectangles use the top-left corner.</p>');
  $('#props').oninput = $('#props').onchange = e => {
    const el = e.target;
    if (el.dataset.pick) { const t = $(`[data-k="${el.dataset.pick}"]`, $('#props')); const old = t.value; t.value = el.value + (old.length === 9 ? old.slice(7) : ''); setK(target, el.dataset.pick, t.value); return changed(); }
    if (el.dataset.upload && e.type === 'change') return upload(el, target);
    if (el.dataset.gradPreset !== undefined) {
      if (e.type !== 'change') return;
      const v = el.value ? [...(own(GRADS, el.value) || [])] : [];
      setK(target, el.dataset.gradPreset, v.length ? v : undefined);
      renderProps(); return changed();
    }
    const k = el.dataset.k; if (!k) return;
    let v = el.dataset.t === 'check' ? el.checked : el.dataset.t === 'number' ? (el.value === '' ? 0 : +el.value)
      : el.dataset.t === 'list' ? el.value.split(',').map(x => x.trim()).filter(Boolean) : el.value;
    setK(target, k, v);
    if (sel === 'bg' && k === 'kind' && e.type === 'change') renderProps();
    changed(k === 'name' || k === 'sensor' || k === 'text');
  };
}

async function upload(el, target) {
  const f = el.files[0]; if (!f) return;
  if (sel === 'bg' && isVideoFile(f)) { el.value = ''; return openClip(f); } // pick the part and framing first
  const fd = new FormData(); fd.append('file', f);
  try {
    toast('Uploading ' + f.name + '…');
    const name = await api(`themes/${enc(edName)}/media`, { method: 'POST', body: fd });
    media = await api(`themes/${enc(edName)}/media`) || [];
    setK(target, el.dataset.upload, name);
    if (sel === 'bg') { const ext = name.split('.').pop().toLowerCase(); target.kind = ext === 'gif' ? 'gif' : ['mp4', 'mov', 'webm', 'mkv', 'avi'].includes(ext) ? 'video' : 'image'; }
    renderProps(); changed(); toast('Added ' + name);
  } catch (e) { fail(e); }
}

// ---------- boot ----------
// ---------- first run: pick your cooler ----------
const BRAND_INFO = {
  Thermalright: 'Frozen Warframe, GrandVision, Trofeo Vision, Frozen Horizon, Core Vision, AS120 / BA120 Vision and other screens.',
  NZXT: 'Kraken Z53 / Z63 / Z73, Kraken 2023 and Elite, Kraken 2024 Plus and Elite RGB.',
  Corsair: 'iCUE Elite LCD and LCD upgrade kit, iCUE LINK LCD, XC7 RGB Elite LCD.',
};
// Picking a long bar screen switches to a layout made for it.
function pickThemeFor(c) {
  const sc = S.screens.find(x => x.id === c.screen);
  if (sc && sc.width / sc.height > 1.6 && !c.activeTheme.startsWith('Wide - ') && S.themes.includes('Wide - Dashboard'))
    c.activeTheme = 'Wide - Dashboard';
}
let obShown = false;
function maybeOnboard() {
  if (obShown || S.config.brand) return;
  obShown = true;
  $('#onboard').hidden = false;
  obBrands();
}
function obBrands() {
  $('#obTitle').textContent = 'Which cooler do you have?';
  $('#obSub').textContent = 'Phosphor sets itself up for your screen. You can change this later in Settings.';
  $('#obBack').hidden = true;
  $('#obBody').innerHTML = `<div class="ob-brands">${S.brands.map(b =>
    `<button class="ob-brand" data-brand="${esc(b)}"><b>${esc(b)}</b><span>${esc(own(BRAND_INFO, b) || '')}</span></button>`).join('')}</div>`;
}
function shapeIcon(x) {
  const k = 34 / Math.max(x.width, x.height);
  return `<span class="shape"><i class="${x.round ? 'round' : ''}" style="width:${Math.max(6, x.width * k) || 6}px;height:${Math.max(6, x.height * k) || 6}px"></i></span>`;
}
function obScreens(b) {
  $('#obTitle').textContent = `Which ${b} screen?`;
  $('#obSub').textContent = 'Not sure? Pick "Detect it", and Phosphor reads the size from the screen when it connects.';
  $('#obBack').hidden = false;
  const list = S.screens.filter(x => x.brand === b);
  $('#obBody').innerHTML = `<div class="ob-screens">
    <button class="ob-screen" data-screen=""><span class="shape">?</span><span><b>Detect it when connected</b><small>Recommended if you're not sure</small></span></button>
    ${list.map(x => `<button class="ob-screen" data-screen="${esc(x.id)}">${shapeIcon(x)}<span><b>${esc(x.label)}</b><small>${esc(x.examples || '')}</small></span></button>`).join('')}
  </div>`;
  $("#obBody").dataset.obPick = b;
}
$('#obBody').addEventListener('click', async e => {
  const br = e.target.closest('[data-brand]');
  if (br) return obScreens(br.dataset.brand);
  const sc = e.target.closest('[data-screen]');
  if (!sc) return;
  const b = $("#obBody").dataset.obPick;
  try {
    await patchConfig(c => { c.brand = b; c.screen = sc.dataset.screen; pickThemeFor(c); });
    $('#onboard').hidden = true; galleryKey = ''; pollState();
    toast(`Set up for ${b}. Change it any time in Settings.`);
  } catch (err) { fail(err); }
});
$('#obBack').onclick = obBrands;
$('#obSkip').onclick = async () => {
  try { await patchConfig(c => { c.brand = 'Thermalright'; c.screen = ''; }); } catch (e) { /* stays */ }
  $('#onboard').hidden = true; pollState();
};

pollState();
setInterval(pollState, 1000);

// ---------- video clip picker: drop a video, pick the part, frame it, done ----------
const VIDEO_EXT = ['mp4', 'mov', 'webm', 'mkv', 'avi']; // what a theme folder takes
const isVideoFile = f => f && (f.type.startsWith('video/') || VIDEO_EXT.includes((f.name.split('.').pop() || '').toLowerCase()));
const CL = { file: null, url: '', dur: 0, start: 0, end: 15, fit: 'cover', zoom: 1, panX: 0.5, panY: 0.5, len: 15, info: null, busy: false, playing: false };
const cv = () => $('#clipVid');

function fmtT(s) {
  if (!isFinite(s)) s = 0;
  const m = Math.floor(s / 60), r = s - m * 60;
  const h = Math.floor(m / 60);
  const ss = (r < 10 ? '0' : '') + r.toFixed(1);
  return h ? `${h}:${String(m % 60).padStart(2, '0')}:${ss}` : `${m}:${ss}`;
}
function parseT(v) {
  v = String(v).trim().replace(',', '.');
  if (!v) return NaN;
  if (!/^[\d:.]+$/.test(v)) return NaN;
  return v.split(':').reduce((a, p) => a * 60 + (+p || 0), 0);
}

async function openClip(file) {
  if (!file) return;
  if (!isVideoFile(file)) return toast('That isn\'t a video file.', true);
  if (!T || !edName) { showTab('editor'); await new Promise(r => setTimeout(r, 400)); }
  if (!edName) return toast('Open a theme in the editor first.', true);
  try { CL.info = await api(`themes/${enc(edName)}/clip`); } catch (e) { return fail(e); }
  if (!CL.info.ffmpeg) toast('ffmpeg.exe was not found: set it in Settings first (TRCC\'s copy works).', true);
  if (CL.url) URL.revokeObjectURL(CL.url);
  Object.assign(CL, { file, url: URL.createObjectURL(file), dur: 0, start: 0, end: 15, zoom: 1, panX: 0.5, panY: 0.5, busy: false, playing: false });
  $('#clipFile').textContent = file.name + ' · ' + (file.size / 1048576).toFixed(1) + ' MB';
  $('#clipFrame').style.setProperty('--ar', CL.info.width / CL.info.height);
  $('#clipNoVid').hidden = true;
  $('#clipZoom').value = 1;
  setBusy(false, '');
  const v = cv();
  v.src = CL.url;
  v.load();
  $('#clipDlg').showModal();
  clipRender();
}

cv().addEventListener('loadedmetadata', () => {
  const v = cv();
  CL.dur = v.duration || 0;
  CL.end = Math.min(CL.dur, CL.start + CL.len);
  clipRender();
  v.currentTime = CL.start;
});
cv().addEventListener('error', () => {
  // WebView2 can't play some codecs (HEVC, some MKV/AVI). ffmpeg still can:
  // the times can be typed in, and the cut works the same.
  $('#clipNoVid').hidden = false;
  if (!CL.dur) { CL.dur = 3600; CL.end = CL.start + CL.len; }
  clipRender();
});

function clipRender() {
  const v = cv(), d = CL.dur || 1;
  const pct = t => (Math.max(0, Math.min(d, t)) / d * 100) + '%';
  $('#clipSel').style.left = pct(CL.start);
  $('#clipSel').style.width = (Math.max(0, CL.end - CL.start) / d * 100) + '%';
  $('#clipHS').style.left = pct(CL.start);
  $('#clipHE').style.left = pct(CL.end);
  $('#clipPlayhead').style.left = pct(v.currentTime || 0);
  $('#clipNow').textContent = fmtT(v.currentTime || 0) + (CL.dur && $('#clipNoVid').hidden ? ' / ' + fmtT(CL.dur) : '');
  if (document.activeElement !== $('#clipStart')) { $('#clipStart').value = fmtT(CL.start); $('#clipStart').classList.remove('bad'); }
  if (document.activeElement !== $('#clipEnd')) { $('#clipEnd').value = fmtT(CL.end); $('#clipEnd').classList.remove('bad'); }
  $$('#clipFit button').forEach(b => b.classList.toggle('on', b.dataset.fit === CL.fit));
  $$('#clipLens button').forEach(b => b.classList.toggle('on', Math.abs(+b.dataset.len - (CL.end - CL.start)) < 0.05));
  $('#clipZoomRow').style.opacity = CL.fit === 'cover' ? 1 : .4;
  $('#clipZoom').disabled = CL.fit !== 'cover';
  $('#clipZoomVal').textContent = CL.zoom.toFixed(2).replace(/0$/, '') + '×';
  v.style.objectFit = CL.fit === 'contain' ? 'contain' : CL.fit === 'stretch' ? 'fill' : 'cover';
  const pos = `${(CL.panX * 100).toFixed(2)}% ${(CL.panY * 100).toFixed(2)}%`;
  v.style.objectPosition = pos;
  v.style.transformOrigin = pos;
  v.style.transform = CL.fit === 'cover' && CL.zoom > 1 ? `scale(${CL.zoom})` : '';
  $('#clipPlay').textContent = CL.playing ? '❚❚ Pause' : '▶ Play';
  const len = CL.end - CL.start;
  const i = CL.info || { width: 0, height: 0, fps: 24 };
  $('#clipInfo').textContent = CL.busy ? '' : `Clip ${len.toFixed(1)} s · ${i.width}×${i.height} at ${i.fps} fps`;
  $('#clipGo').disabled = CL.busy || !(len >= 0.2);
}

function setRange(s, e, keep) {
  const d = CL.dur || Infinity, maxLen = (CL.info && CL.info.maxSeconds) || 600;
  s = Math.max(0, Math.min(s, d - 0.2));
  e = Math.max(s + 0.2, Math.min(e, d, s + maxLen));
  CL.start = s; CL.end = e;
  if (!keep) CL.len = e - s;
  clipRender();
}
function seek(t) { const v = cv(); if (isFinite(t)) v.currentTime = Math.max(0, Math.min(t, CL.dur || t)); clipRender(); }

// Play loops the selected part, so you see exactly what the screen will loop.
function clipTick() {
  const v = cv();
  if (CL.playing && v.currentTime >= CL.end - 0.03) v.currentTime = CL.start;
  if ($('#clipDlg').open) { clipRender(); requestAnimationFrame(clipTick); }
}
$('#clipPlay').onclick = () => {
  const v = cv();
  CL.playing = !CL.playing;
  if (CL.playing) {
    if (v.currentTime < CL.start || v.currentTime >= CL.end - 0.05) v.currentTime = CL.start;
    v.play().catch(() => { CL.playing = false; clipRender(); });
    requestAnimationFrame(clipTick);
  } else v.pause();
  clipRender();
};
$('#clipDlg').addEventListener('keydown', e => {
  if (e.target.tagName === 'INPUT' && e.target.type === 'text') { if (e.key === 'Enter') e.target.blur(); return; }
  if (e.code === 'Space') { e.preventDefault(); $('#clipPlay').click(); }
  if (e.key === 'ArrowLeft' || e.key === 'ArrowRight') { e.preventDefault(); seek(cv().currentTime + (e.key === 'ArrowLeft' ? -1 : 1) * (e.shiftKey ? 5 : 1 / 24)); }
  if (e.key === '[') setRange(cv().currentTime, cv().currentTime + CL.len, true);
  if (e.key === ']') setRange(CL.start, cv().currentTime);
});

// Timeline: drag a handle to move one end, drag the orange part to slide
// the whole clip, click anywhere else to jump there.
(() => {
  const tr = $('#clipTrack');
  let mode = null, grabT = 0, s0 = 0, e0 = 0;
  const tAt = ev => { const r = tr.getBoundingClientRect(); return Math.max(0, Math.min(1, (ev.clientX - r.left) / r.width)) * (CL.dur || 0); };
  tr.addEventListener('pointerdown', ev => {
    if (!CL.dur) return;
    tr.setPointerCapture(ev.pointerId);
    mode = ev.target.id === 'clipHS' ? 's' : ev.target.id === 'clipHE' ? 'e' : ev.target.id === 'clipSel' ? 'm' : 'seek';
    grabT = tAt(ev); s0 = CL.start; e0 = CL.end;
    if (mode === 'seek') seek(grabT);
    ev.preventDefault();
  });
  tr.addEventListener('pointermove', ev => {
    if (!mode) return;
    const t = tAt(ev);
    if (mode === 's') { setRange(Math.min(t, CL.end - 0.2), CL.end); seek(CL.start); }
    else if (mode === 'e') { setRange(CL.start, Math.max(t, CL.start + 0.2)); seek(CL.end); }
    else if (mode === 'm') { const len = e0 - s0, ns = Math.max(0, Math.min(s0 + t - grabT, CL.dur - len)); setRange(ns, ns + len, true); seek(ns); }
    else seek(t);
  });
  const up = () => { mode = null; };
  tr.addEventListener('pointerup', up); tr.addEventListener('pointercancel', up);
})();

// Framing: drag the picture to choose what stays on screen, scroll to zoom.
(() => {
  const fr = $('#clipFrame');
  let drag = null;
  const overflow = () => {
    const v = cv(), r = fr.getBoundingClientRect();
    if (!v.videoWidth) return [0, 0];
    const s = Math.max(r.width / v.videoWidth, r.height / v.videoHeight) * CL.zoom;
    return [v.videoWidth * s - r.width, v.videoHeight * s - r.height];
  };
  fr.addEventListener('pointerdown', ev => {
    if (CL.fit !== 'cover') return;
    fr.setPointerCapture(ev.pointerId); fr.classList.add('dragging');
    drag = { x: ev.clientX, y: ev.clientY, px: CL.panX, py: CL.panY, o: overflow() };
  });
  fr.addEventListener('pointermove', ev => {
    if (!drag) return;
    const [ox, oy] = drag.o;
    if (ox > 1) CL.panX = Math.max(0, Math.min(1, drag.px - (ev.clientX - drag.x) / ox));
    if (oy > 1) CL.panY = Math.max(0, Math.min(1, drag.py - (ev.clientY - drag.y) / oy));
    clipRender();
  });
  const up = () => { drag = null; fr.classList.remove('dragging'); };
  fr.addEventListener('pointerup', up); fr.addEventListener('pointercancel', up);
  fr.addEventListener('wheel', ev => {
    if (CL.fit !== 'cover') return;
    ev.preventDefault();
    CL.zoom = Math.max(1, Math.min(3, CL.zoom * (ev.deltaY < 0 ? 1.08 : 1 / 1.08)));
    $('#clipZoom').value = CL.zoom; clipRender();
  }, { passive: false });
  fr.addEventListener('dblclick', () => { CL.panX = CL.panY = 0.5; CL.zoom = 1; $('#clipZoom').value = 1; clipRender(); });
})();
$('#clipZoom').oninput = e => { CL.zoom = +e.target.value; clipRender(); };
$('#clipFit').onclick = e => { const b = e.target.closest('button'); if (b) { CL.fit = b.dataset.fit; clipRender(); } };
$('#clipLens').onclick = e => { const b = e.target.closest('button'); if (b) setRange(CL.start, CL.start + +b.dataset.len); };
$('#clipSetS').onclick = () => setRange(cv().currentTime, cv().currentTime + CL.len, true);
$('#clipSetE').onclick = () => setRange(CL.start, cv().currentTime);
for (const [id, which] of [['#clipStart', 's'], ['#clipEnd', 'e']]) {
  const el = $(id);
  el.onchange = () => {
    const t = parseT(el.value);
    if (!isFinite(t)) { el.classList.add('bad'); return; }
    el.classList.remove('bad');
    if (which === 's') { setRange(t, t + CL.len, true); seek(CL.start); } else { setRange(CL.start, t); seek(Math.max(CL.start, CL.end - 1)); }
  };
  el.oninput = () => el.classList.toggle('bad', !isFinite(parseT(el.value)));
}

function closeClip() {
  if (CL.busy) return;
  cv().pause(); CL.playing = false;
  $('#clipDlg').close();
  cv().removeAttribute('src'); cv().load();
  if (CL.url) { URL.revokeObjectURL(CL.url); CL.url = ''; }
}
$('#clipClose').onclick = $('#clipCancel').onclick = closeClip;
$('#clipDlg').addEventListener('cancel', e => { e.preventDefault(); closeClip(); });

function setBusy(on, msg, frac) {
  CL.busy = on;
  $('#clipProg').hidden = !on;
  $('#clipProg').classList.toggle('busy', on && frac == null);
  $('#clipProgBar').style.width = frac == null ? '' : (frac * 100) + '%';
  $('#clipGo').textContent = on ? msg : 'Put it on my screen';
  $('#clipCancel').disabled = $('#clipClose').disabled = on;
  clipRender();
}

function uploadWithProgress(path, file, onProg) {
  return new Promise((resolve, reject) => {
    const x = new XMLHttpRequest();
    x.open('POST', '/api/' + path);
    x.setRequestHeader('X-Token', TOKEN); x.setRequestHeader('X-Screen', SCREEN);
    x.upload.onprogress = e => e.lengthComputable && onProg(e.loaded / e.total);
    x.onload = () => {
      let d = x.responseText; try { d = JSON.parse(d); } catch { }
      if (x.status >= 200 && x.status < 300) resolve(d);
      else reject(new Error((d && d.error) || d || ('HTTP ' + x.status)));
    };
    x.onerror = () => reject(new Error('Upload failed'));
    const fd = new FormData(); fd.append('file', file); x.send(fd);
  });
}

$('#clipGo').onclick = async () => {
  if (CL.busy || !CL.file) return;
  cv().pause(); CL.playing = false;
  const theme = edName;
  try {
    setBusy(true, 'Uploading…', 0);
    const src = await uploadWithProgress(`themes/${enc(theme)}/media`, CL.file, f => setBusy(true, `Uploading… ${Math.round(f * 100)}%`, f));
    setBusy(true, 'Cutting your clip…');
    const clip = await api(`themes/${enc(theme)}/clip`, { method: 'POST', body: { src, start: CL.start, end: CL.end, fit: CL.fit, panX: CL.panX, panY: CL.panY, zoom: CL.zoom } });
    setBusy(true, 'Sending to screen…');
    if (edName === theme && T) {
      T.background = Object.assign(T.background || {}, { kind: 'video', media: clip, fit: 'cover' });
      await api('themes/' + enc(theme), { method: 'PUT', body: T });
      media = await api(`themes/${enc(theme)}/media`).catch(() => media) || media;
      sel = 'bg'; renderLayers(); renderProps(); refreshEdit();
      $('#edSaved').textContent = 'Saved ' + new Date().toLocaleTimeString();
    }
    await api(`themes/${enc(theme)}/activate`, { method: 'POST' });
    setBusy(false, '');
    closeClip();
    toast(`It's on your screen: ${fmtT(CL.end - CL.start)} clip from ${fmtT(CL.start)}`);
    pollState && pollState();
  } catch (e) { setBusy(false, ''); fail(e); }
};

// Ways in: the editor's button, the Background "Upload" for videos, and
// dropping a video anywhere in the window.
$('#edVideoFile').onchange = e => { openClip(e.target.files[0]); e.target.value = ''; };
{
  let depth = 0;
  const hasFile = e => [...(e.dataTransfer?.types || [])].includes('Files');
  window.addEventListener('dragenter', e => { if (!hasFile(e)) return; e.preventDefault(); depth++; document.body.classList.add('dropping'); });
  window.addEventListener('dragover', e => { if (hasFile(e)) e.preventDefault(); });
  window.addEventListener('dragleave', e => { if (!hasFile(e)) return; if (--depth <= 0) { depth = 0; document.body.classList.remove('dropping'); } });
  window.addEventListener('drop', e => {
    if (!hasFile(e)) return;
    e.preventDefault(); depth = 0; document.body.classList.remove('dropping');
    const f = [...e.dataTransfer.files].find(isVideoFile);
    if (f) { if ($('#clipDlg').open) closeClip(); if (currentTab !== 'editor') showTab('editor'); openClip(f); }
    else toast('Drop a video file (MP4, MOV, WebM, MKV, AVI).', true);
  });
}
