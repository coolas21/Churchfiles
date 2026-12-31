'use strict';
const $ = id => document.getElementById(id);
let S = null, bannerUntil = 0;

function say(t) { $('banner').textContent = t; $('banner').hidden = false; bannerUntil = Date.now() + 8000; }

async function api(path, body = {}) {
  let r;
  try {
    r = await fetch('/api/' + path, {method: 'POST', headers: {'Content-Type': 'application/json', 'X-Automixer': '1'}, body: JSON.stringify(body)});
    r = await r.json();
  } catch { say('The Auto-Mixer app is not running. Open it again.'); return null; }
  if (r.error) { say(r.error); return null; }
  return r;
}
const el = (tag, text, props = {}) => Object.assign(document.createElement(tag), {textContent: text ?? ''}, props);
const pct = db => Math.max(0, Math.min(100, (db + 60) / 60 * 100)) + '%';
const dB = x => (x > 0 ? '+' : '') + x.toFixed(1);
const chLabel = c => c.n + (c.name ? ' ' + c.name : '');

function tab(name) {
  for (const s of document.querySelectorAll('main section')) s.hidden = s.id !== name;
  for (const b of $('tabs').children) b.classList.toggle('on', b.dataset.tab === name);
}
$('tabs').onclick = e => e.target.dataset.tab && tab(e.target.dataset.tab);

// ---- live state ----
let rowKey = '', setupKey = '';
async function poll() {
  try {
    S = await (await fetch('/api/state')).json();
    draw();
  } catch { $('conn').textContent = 'App not running'; $('conn').className = 'pill bad'; }
  setTimeout(poll, 200);
}

function draw() {
  const on = S.connected;
  $('conn').textContent = !on ? 'WING not connected' : S.practice ? 'Practice WING' : S.meters ? 'WING connected' : 'Connected, no meters';
  $('conn').className = 'pill ' + (on && S.meters ? 'ok' : 'bad');
  if (S.note) { $('banner').textContent = S.note; $('banner').hidden = false; }
  else if (Date.now() > bannerUntil) $('banner').hidden = true;

  $('live').textContent = S.live ? 'Stop and leave faders' : 'Start auto-mix';
  $('live').className = 'big ' + (S.live ? 'stop' : 'go');
  $('restore').hidden = !S.live;
  $('learn').disabled = S.live || !!S.learning;
  $('status').textContent = S.learning ? `Learning, ${S.learning} s left. Keep the mix sounding right.`
    : S.frozen ? 'Ringing heard. Boosts are paused.'
    : S.live ? (S.duck > 0.2 ? `Mixing. Band is down ${S.duck.toFixed(1)} dB under the vocal.` : 'Mixing.')
    : 'Watching only. The Ride column shows what it would do.';

  const used = S.channels.filter(c => c.role !== 'off');
  $('nomix').hidden = used.length > 0;
  const key = used.map(c => c.n).join();
  if (key !== rowKey) {
    rowKey = key;
    $('rows').replaceChildren(...used.map(c => {
      const tr = el('tr');
      for (let i = 0; i < 7; i++) tr.append(el('td'));
      const m = el('div', '', {className: 'meter'}); m.append(el('i')); tr.children[3].append(m);
      return tr;
    }));
  }
  used.forEach((c, i) => {
    const d = $('rows').children[i].children;
    d[0].textContent = c.n; d[1].textContent = c.name; d[2].textContent = c.role;
    d[3].querySelector('i').style.width = pct(c.in);
    d[4].textContent = c.fdr < -90 ? 'off' : dB(c.fdr);
    d[5].textContent = c.why ? '' : dB(c.offset);
    d[6].textContent = c.why ? 'Not ridden: ' + c.why : c.paused ? 'You have it' : c.active ? 'Playing' : 'Quiet';
  });
  $('log').textContent = S.log.slice().reverse().join('\n') || 'Nothing yet.';

  let loud = null;
  for (const c of S.channels) if (c.in > -45 && (!loud || c.in > loud.in)) loud = c;
  $('loud').textContent = loud ? 'channel ' + chLabel(loud) : 'nothing yet';
  $('goodAt').textContent = S.knownGood ? `Last saved ${S.knownGood}.` : 'Nothing saved yet.';
  const eqc = S.channels[$('eqCh').value - 1];
  $('eqUndo').hidden = !(eqc && eqc.undo);

  const k = JSON.stringify([S.settings, S.channels.map(c => [c.name, c.role, c.ride])]);
  if (k !== setupKey) { setupKey = k; drawSetup(); }
}

const LIMITS = [['vocalUp', 'Most a vocal can go up (dB)', 0.5], ['vocalDown', 'Most a vocal can go down (dB)', 0.5],
  ['bandRange', 'Most an instrument is levelled (dB)', 0.5], ['bandDuck', 'Most the band drops under the lead vocal (dB)', 0.5],
  ['strength', 'How firmly it corrects (0 to 1)', 0.1], ['faderCeil', 'Never raise a fader above (dB)', 1]];

function drawSetup() {
  const s = S.settings;
  if (document.activeElement !== $('ip')) $('ip').value = s.wingIP;
  $('metersOK').checked = s.metersOK;
  $('autoFix').checked = s.autoFix;
  $('ears').replaceChildren(...Array.from({length: 16}, (_, i) => {
    const l = el('label');
    l.append(el('input', '', {type: 'checkbox', value: i + 1, checked: s.earBuses.includes(i + 1)}), ' Bus ' + (i + 1));
    return l;
  }));
  $('limits').replaceChildren(...LIMITS.map(([id, text, step]) => {
    const l = el('label', text), i = el('input', '', {type: 'number', step, value: s[id]});
    i.onchange = () => i.value !== '' && api('settings', {[id]: +i.value});
    l.append(i); return l;
  }));
  $('roleRows').replaceChildren(...S.channels.map(c => {
    const tr = el('tr'), sel = el('select'), ride = el('input', '', {type: 'checkbox', checked: c.ride});
    for (const r of S.roles) sel.append(el('option', r));
    sel.value = c.role;
    sel.setAttribute('aria-label', 'Role of channel ' + c.n); ride.setAttribute('aria-label', 'Ride channel ' + c.n);
    sel.onchange = () => { ride.checked = sel.value !== 'off'; send(); };
    ride.onchange = send;
    function send() { api('channel', {ch: c.n, role: sel.value, ride: ride.checked}); }
    const t1 = el('td'), t2 = el('td'); t1.append(sel); t2.append(ride);
    tr.append(el('td', c.n), el('td', c.name), t1, t2);
    return tr;
  }));
  for (const id of ['docCh', 'eqCh']) {
    const v = $(id).value || '1';
    $(id).replaceChildren(...S.channels.map(c => el('option', chLabel(c), {value: c.n})));
    $(id).value = v;
  }
}

$('live').onclick = () => api('live', {on: !S.live});
$('restore').onclick = () => api('live', {on: false, restore: true});
$('learn').onclick = () => api('learn', {seconds: 60});
$('conForm').onsubmit = async e => { e.preventDefault(); say('Connecting...'); if (await api('connect', {ip: $('ip').value})) say('Connected.'); };
$('find').onclick = async () => {
  say('Looking...');
  const f = await api('find');
  if (!f) return;
  if (!f.length) return say('No WING answered. Check that the Mac and the WING are on the same network.');
  $('ip').value = f[0].IP;
  say(f.map(x => `Found ${x.Name || 'a WING'} at ${x.IP} (${x.Model}, firmware ${x.Firmware})`).join('; ') + '. Press Connect.');
};
$('practice').onclick = async () => { if (await api('practice')) say('Practice WING is running. Channel 5 has a fault to find.'); };
$('metersOK').onchange = e => api('settings', {metersOK: e.target.checked});
$('autoFix').onchange = e => api('settings', {autoFix: e.target.checked});
$('earsSave').onclick = async () => {
  const b = [...$('ears').querySelectorAll('input:checked')].map(i => +i.value);
  if (!b.length && !confirm('No bus feeds in-ears. Is that right?')) return;
  if (await api('settings', {earBuses: b, earsChosen: true})) say('Saved.');
};
$('refresh').onclick = async () => { if (await api('refresh')) say('Done.'); };
$('good').onclick = async () => { say('Saving...'); if (await api('knowngood')) say('Saved.'); };
$('quit').onclick = async () => {
  if (S.live && !confirm('Stop mixing and quit? Faders stay where they are.')) return;
  if (await api('quit')) document.body.textContent = 'WING Auto-Mixer has quit. You can close this tab.';
};

// ---- soundcheck ----
let docCh = 0, docRun = 0;
async function doctor(ch) {
  docCh = ch; const run = ++docRun;
  $('doc').hidden = false; $('docTitle').textContent = 'Channel ' + chLabel(S.channels[ch - 1]);
  $('docHead').textContent = 'Listening. Keep playing.';
  for (const id of ['docCheck', 'docSteps']) $(id).replaceChildren();
  $('docDid').textContent = ''; $('docFix').hidden = true;
  for (let start = true; run === docRun; start = false) {
    const r = await api('doctor', {ch, start});
    if (run !== docRun) return;
    if (r) showDoc(r);
    await new Promise(f => setTimeout(f, 1200));
  }
}
function showDoc(r) {
  $('docHead').textContent = r.headline;
  $('docFix').hidden = !r.fix;
  if (r.fix) { $('docFix').textContent = r.fix.label; $('docFix').dataset.id = r.fix.id; }
  $('docCheck').replaceChildren(...(r.check || []).map(t => el('li', t)));
  $('docSteps').replaceChildren(...(r.steps || []).map(s => el('li', (s.ok ? '✓ ' : '✗ ') + s.text)));
  $('docDid').textContent = r.did && r.did.length ? 'Fixed so far: ' + r.did.join('. ') + '.' : '';
}
setInterval(() => { if (docCh && S) $('docMeter').style.width = pct(S.channels[docCh - 1].in); }, 150);
$('docGo').onclick = () => doctor(+$('docCh').value);
$('docStop').onclick = () => { docRun++; docCh = 0; $('doc').hidden = true; };
$('docFix').onclick = async e => {
  const b = e.target; b.disabled = true;
  await api('fix', {ch: docCh, id: b.dataset.id});
  b.disabled = false;
};
async function ask(text) {
  const r = await api('ask', {text});
  if (!r) return;
  if (!r.ch) return say('Which channel? Say its number, such as "channel 5".');
  if (r.kind === 'nosound') { $('docCh').value = r.ch; doctor(r.ch); }
  else if (r.kind === 'eq') { tab('eq'); $('eqCh').value = r.ch; if (r.tone.length) planEQ(r.tone, []); else say('Solo it on the WING and press Listen, or say how it sounds.'); }
  else say('Try "no sound on channel 5" or "channel 9 sounds muddy".');
}
$('ask').onsubmit = e => { e.preventDefault(); ask($('askText').value); };
const Rec = window.SpeechRecognition || window.webkitSpeechRecognition;
if (Rec) {
  $('talk').hidden = false;
  $('talk').onclick = () => {
    const r = new Rec(); r.lang = 'en-US';
    r.onresult = e => { $('askText').value = e.results[0][0].transcript; ask($('askText').value); };
    r.onerror = () => say('Could not hear that. Typing works too.');
    r.start(); say('Listening for your question...');
  };
}

// ---- EQ ----
let plan = null;
async function planEQ(tone, bands) {
  plan = await api('eq/plan', {ch: +$('eqCh').value, tone, bands});
  $('eqPlan').hidden = !plan;
  if (!plan) return;
  $('eqNote').textContent = `Channel ${chLabel(S.channels[plan.ch - 1])}. ${plan.note}`;
  $('eqList').replaceChildren(...plan.filters.map(f => el('li', `${f.g > 0 ? 'Raise' : 'Cut'} ${Math.round(f.f)} Hz by ${Math.abs(f.g)} dB (Q ${f.q})`)));
  $('eqApply').hidden = !plan.filters.length;
}
$('eqCh').onchange = () => { $('eqPlan').hidden = true; };
$('eqAsk').onsubmit = async e => {
  e.preventDefault();
  const r = await api('ask', {text: 'eq ' + $('eqText').value});
  if (r) r.tone.length ? planEQ(r.tone, []) : say('Try words like muddy, boomy, boxy, nasal, harsh, thin or dull.');
};
$('eqListen').onclick = async () => { const b = await capture(10, 'eqListen'); if (b) planEQ([], b); };
$('eqApply').onclick = async () => { if (await api('eq/apply', plan)) { say('Applied.'); $('eqPlan').hidden = true; } };
$('eqUndo').onclick = async () => { if (await api('eq/undo', {ch: +$('eqCh').value})) say('Undone.'); };

// ---- audio input ----
let ctx, stream, an, split, noise, gain;
async function openMic(id) {
  try {
    ctx ||= new AudioContext();
    await ctx.resume();
    if (stream) stream.getTracks().forEach(t => t.stop());
    stream = await navigator.mediaDevices.getUserMedia({audio: {deviceId: id ? {exact: id} : undefined,
      echoCancellation: false, noiseSuppression: false, autoGainControl: false, channelCount: {ideal: 2}}});
  } catch { say('Could not open that input. Allow the microphone for this page in the browser.'); return false; }
  if (split) split.disconnect();
  split = ctx.createChannelSplitter(2);
  ctx.createMediaStreamSource(stream).connect(split);
  an = ctx.createAnalyser(); an.fftSize = 16384; an.smoothingTimeConstant = 0;
  split.connect(an, +$('side').value);
  const list = (await navigator.mediaDevices.enumerateDevices()).filter(d => d.kind === 'audioinput');
  const now = stream.getAudioTracks()[0].getSettings().deviceId;
  $('mic').replaceChildren(...list.map(d => el('option', d.label || 'Input', {value: d.deviceId})));
  $('mic').value = now; $('mic').hidden = false; $('micOn').hidden = true;
  return true;
}
$('micOn').onclick = () => openMic();
$('mic').onchange = () => openMic($('mic').value);
$('side').onchange = () => { if (split) { split.disconnect(); split.connect(an, +$('side').value); } };

// Third-octave energy from the FFT, 40 Hz to 16 kHz.
const CENTRES = Array.from({length: 27}, (_, i) => 1000 * 2 ** ((i - 14) / 3));
function thirds(fft) {
  const hz = ctx.sampleRate / an.fftSize;
  return CENTRES.map(f => {
    let p = 0;
    for (let i = Math.max(1, Math.ceil(f / 2 ** (1 / 6) / hz)); i <= f * 2 ** (1 / 6) / hz && i < fft.length; i++) p += 10 ** (fft[i] / 10);
    return p;
  });
}
const peakDb = () => { const t = new Float32Array(2048); an.getFloatTimeDomainData(t); return 20 * Math.log10(Math.max(1e-6, ...t.map(Math.abs))); };

let capturing = false;
async function capture(sec, btn) {
  if (capturing) return null;
  if (!an && !(await openMic())) return null;
  capturing = true;
  const b = $(btn), was = b.textContent, sum = CENTRES.map(() => 0), fft = new Float32Array(an.frequencyBinCount);
  let n = 0, clipped = false;
  b.disabled = true;
  for (const end = Date.now() + sec * 1000; Date.now() < end;) {
    b.textContent = `Listening, ${Math.ceil((end - Date.now()) / 1000)} s`;
    await new Promise(f => setTimeout(f, 180));
    const pk = peakDb();
    if (pk > -0.3) clipped = true;
    if (pk < -60) continue; // skip silence between phrases
    an.getFloatFrequencyData(fft);
    thirds(fft).forEach((p, i) => sum[i] += p); n++;
  }
  b.disabled = false; b.textContent = was; capturing = false;
  if (clipped) { say('The input is too loud and distorting. Turn it down and try again.'); return null; }
  if (n < sec * 2) { say('Too quiet to measure. Check the audio input in Setup.'); return null; }
  return sum.map((p, i) => ({f: CENTRES[i], db: 10 * Math.log10(p / n + 1e-14)}));
}

// Ringing is one narrow tone that stands far above its neighbours, keeps
// growing or holding, and does not move. Sung notes wobble and have overtones.
let ring = {f: 0, n: 0, db: 0}, lastRing = 0;
setInterval(() => {
  if (!an) return;
  const pk = peakDb();
  $('micMeter').style.width = pct(pk);
  if (!$('ringing').checked || capturing || noise || pk < -50) { ring.n = 0; return; }
  const fft = new Float32Array(an.frequencyBinCount); an.getFloatFrequencyData(fft);
  const hz = ctx.sampleRate / an.fftSize;
  let m = Math.ceil(120 / hz);
  for (let i = m; i < 10000 / hz; i++) if (fft[i] > fft[m]) m = i;
  let near = 0, c = 0;
  for (let k = 8; k < 60; k++) for (const j of [m - k, m + k]) if (j > 0) { near += fft[j]; c++; }
  const over = fft[2 * m] === undefined ? -99 : Math.max(...fft.slice(2 * m - 3, 2 * m + 4));
  const tone = fft[m] - near / c > 35 && fft[m] - over > 25;
  const same = Math.abs(m - ring.f) <= 1 && fft[m] > ring.db - 1;
  ring = tone ? {f: m, n: same ? ring.n + 1 : 1, db: fft[m]} : {f: 0, n: 0, db: 0};
  if (ring.n >= 4 && Date.now() - lastRing > 1500) { lastRing = Date.now(); api('ringing', {hz: m * hz}); }
}, 200);

// ---- speakers ----
let seats = [];
$('noise').onclick = async () => {
  if (noise) { noise.stop(); noise = null; $('noise').textContent = 'Play test noise'; return; }
  ctx ||= new AudioContext(); await ctx.resume();
  const buf = ctx.createBuffer(1, ctx.sampleRate * 10, ctx.sampleRate), d = buf.getChannelData(0);
  let a = 0, b = 0, c = 0; // pink noise (Kellet's economy filter)
  for (let i = 0; i < d.length; i++) {
    const w = Math.random() * 2 - 1;
    a = 0.99765 * a + w * 0.0990460; b = 0.96300 * b + w * 0.2965164; c = 0.57000 * c + w * 1.0526913;
    d[i] = (a + b + c + w * 0.1848) * 0.2;
  }
  noise = ctx.createBufferSource(); noise.buffer = buf; noise.loop = true;
  gain = ctx.createGain(); gain.gain.value = 0;
  gain.gain.linearRampToValueAtTime(10 ** ($('noiseVol').value / 20), ctx.currentTime + 2);
  noise.connect(gain).connect(ctx.destination); noise.start();
  $('noise').textContent = 'Stop noise';
};
$('noiseVol').oninput = () => { if (gain) { gain.gain.cancelScheduledValues(0); gain.gain.setTargetAtTime(10 ** ($('noiseVol').value / 20), ctx.currentTime, 0.1); } };
$('measure').onclick = async () => {
  if (!noise) return say('Play the test noise first.');
  const b = await capture(8, 'measure');
  if (!b) return;
  seats.push(b);
  $('mCount').textContent = seats.length + (seats.length === 1 ? ' seat measured' : ' seats measured');
  spk();
};
$('mReset').onclick = () => { seats = []; $('mCount').textContent = 'No seats measured'; $('spk').hidden = true; graph(null); };
$('low').onchange = () => seats.length && spk();
async function spk() {
  const avg = CENTRES.map((f, i) => ({f, db: 10 * Math.log10(seats.reduce((s, m) => s + 10 ** (m[i].db / 10), 0) / seats.length)}));
  graph(avg);
  if (seats.length < 3) { $('spk').hidden = true; return say('Measure at least 3 seats before trusting an EQ.'); }
  const r = await api('speakers', {bands: avg, low: +$('low').value || 50});
  if (!r) return;
  $('spk').hidden = false;
  $('spkRows').replaceChildren(...(r.filters.length ? r.filters : [null]).map(f => {
    const tr = el('tr');
    if (f) tr.append(el('td', Math.round(f.f) + ' Hz'), el('td', dB(f.g) + ' dB'), el('td', f.q));
    else tr.append(el('td', 'Already balanced. No EQ needed.', {colSpan: 3}));
    return tr;
  }));
}
function graph(b) {
  const c = $('graph'), g = c.getContext('2d'); g.clearRect(0, 0, c.width, c.height);
  if (!b) return;
  const x = f => 40 + Math.log2(f / 40) / Math.log2(400) * (c.width - 60);
  const mid = b.map(p => p.db).sort((p, q) => p - q)[13], y = d => c.height / 2 - 10 - (d - mid) * 6;
  g.font = '12px system-ui'; g.fillStyle = '#a3adb5'; g.strokeStyle = '#343b41';
  for (const f of [50, 100, 250, 500, 1000, 2000, 4000, 8000, 16000]) { g.beginPath(); g.moveTo(x(f), 0); g.lineTo(x(f), c.height - 18); g.stroke(); g.fillText(f < 1000 ? f : f / 1000 + 'k', x(f) - 8, c.height - 4); }
  for (const d of [-12, 0, 12]) { g.beginPath(); g.moveTo(34, y(mid + d)); g.lineTo(c.width, y(mid + d)); g.stroke(); g.fillText(dB(d), 2, y(mid + d) + 4); }
  g.strokeStyle = '#4cc38a'; g.lineWidth = 2; g.beginPath(); b.forEach((p, i) => g[i ? 'lineTo' : 'moveTo'](x(p.f), y(p.db))); g.stroke(); g.lineWidth = 1;
}

$('venu').onsubmit = async e => {
  e.preventDefault(); $('venuOut').hidden = false; $('venuOut').textContent = 'Checking...';
  const r = await api('venu', {IP: $('venuIP').value, Password: $('venuPw').value});
  $('venuOut').textContent = r ? (r.ok ? 'Logged in. Copy everything below and send it back.\n\n' : '') + r.report : '';
};

tab('mix');
poll();
