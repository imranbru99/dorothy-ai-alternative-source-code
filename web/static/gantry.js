(() => {
  const $ = (s, r = document) => r.querySelector(s), $$ = (s, r = document) => [...r.querySelectorAll(s)];
  // the wall is loaded again when something has changed
  const wall = $('#wall');
  if (wall) {
    let due = 0, busy = false, again = false;
    const title = document.title;
    const load = async () => {
      due = 0;
      if (busy || document.hidden) { again = true; return; }
      busy = true;
      try {
        const r = await fetch('/app/wall');
        if (r.ok && !r.redirected) { const d = new DOMParser().parseFromString(await r.text(), 'text/html').getElementById('wall'); if (d) { const f = document.activeElement?.closest?.('.tile')?.getAttribute('href'); wall.replaceChildren(...d.childNodes); if (f) $(`.tile[href="${f}"]`)?.focus(); wait(); } }
      } catch { /* the next change tries again */ }
      busy = false; if (again) { again = false; soon(); }
    };
    const soon = () => { due ||= setTimeout(load, 600); };
    const wait = () => { const n = $$('.w-waits', wall).length; document.title = n ? `(${n}) ${title}` : title; };
    window.live?.addEventListener('moved', soon); wait();
    document.addEventListener('visibilitychange', () => { if (!document.hidden) load(); });
    setInterval(soon, 30000);
  }
  const lane = $('#lane');
  if (!lane) return;
  const id = lane.dataset.id, scr = $('#scr'), past = $('.past', scr), now = $('.now', scr), tools = $('#tools');
  let live = lane.dataset.live === '1', n = +scr.dataset.n, playing = false, cursor = -1;
  // text goes into the page as text, never as markup
  const span = s => { const e = document.createElement('span'); e.textContent = s.t; if (s.f) e.style.color = s.f; if (s.b) e.style.background = s.b; if (s.c) e.className = [...s.c].join(' '); return e; };
  const row = s => { const p = document.createElement('p'); p.append(...(s || []).map(span)); return p; };
  const fill = (box, rows) => box.replaceChildren(...rows.map(row));
  const atEnd = () => scr.scrollHeight - scr.scrollTop - scr.clientHeight < 60;
  const down = () => { scr.scrollTop = scr.scrollHeight; };
  const mark = (y, on) => { now.children[cursor]?.classList.remove('cu'); cursor = on ? y : -1; now.children[cursor]?.classList.add('cu'); };
  const whole = d => { const stay = !atEnd(); fill(past, d.past); fill(now, d.rows); mark(d.y, d.on && live); n = d.n; $('#dim').textContent = `${d.w} × ${d.h}`; if (!stay) down(); };
  let asking = null;
  const ask = () => asking ||= fetch(`/app/lanes/${id}/screen`).then(r => r.ok && !r.redirected ? r.json() : Promise.reject(r.status)).then(d => { if (!playing) whole(d); }).catch(() => {}).finally(() => { asking = null; });
  if (live) {
    const es = new EventSource(`/app/lanes/${id}/live`);
    es.onopen = ask; // what happened before the line was open
    es.addEventListener('again', ask);
    es.addEventListener('rows', e => {
      const d = JSON.parse(e.data);
      if (playing || asking) return;
      if (d.n !== n + 1) { if (d.n > n) ask(); return; }
      n = d.n; const stay = !atEnd();
      if (d.past.length) { past.append(...d.past.map(row)); while (past.children.length > 2000) past.firstChild.remove(); }
      for (const r of d.rows) now.children[r.y]?.replaceWith(row(r.s));
      mark(d.y, d.on); if (!stay) down();
    });
    addEventListener('pagehide', () => es.close());
    window.live?.addEventListener('moved', e => { if (JSON.parse(e.data).lane !== +id) return; clearTimeout(window.sideT); window.sideT = setTimeout(side, 500); });
  } else window.live?.addEventListener('moved', e => { if (JSON.parse(e.data).lane === +id) { clearTimeout(window.sideT); window.sideT = setTimeout(side, 500); } });
  // everything around the terminal comes again from the server; what somebody is writing stays
  async function side() {
    const r = await fetch(location.pathname).catch(() => null); if (!r?.ok || r.redirected) return;
    const d = new DOMParser().parseFromString(await r.text(), 'text/html');
    if (d.getElementById('lane')?.dataset.live !== lane.dataset.live && !playing) { location.reload(); return; }
    for (const k of ['about', 'state', 'work', 'orders']) { const a = document.getElementById(k), b = d.getElementById(k); if (a && b && !a.contains(document.activeElement) && a.innerHTML !== b.innerHTML) { const open = $$('details[open] summary code', a).map(x => x.textContent); a.replaceChildren(...b.childNodes); $$('details', a).forEach(x => { if (open.includes($('summary code', x)?.textContent)) x.open = true; }); } }
  }
  down();
  const form = $('#say');
  if (form) form.addEventListener('submit', async e => {
    e.preventDefault(); const b = e.submitter, f = new URLSearchParams(new FormData(form)); f.set('quiet', '1'); if (b?.name) f.set(b.name, b.value);
    const note = $('#said'); note.textContent = 'Sending…';
    const r = await fetch(form.action, { method: 'POST', body: f, headers: { accept: 'application/json' } }).catch(() => null);
    if (r?.ok && !r.redirected) { note.textContent = 'Sent to the machine.'; if (!b?.name) form.text.value = ''; down(); return; }
    note.textContent = decodeURIComponent((document.cookie.match(/flash=([^;]*)/)?.[1] || '').replace(/\+/g, ' ')).split('|')[1] || 'It was not sent. Load the page again to see why.';
  });
  // the replay
  const range = $('#pos'), out = $('#when'), play = $('#play'); let film = null, at = 0, timer = 0, rows = [];
  const time = ms => { const s = Math.floor(ms / 1000), h = Math.floor(s / 3600); return (h ? h + ':' : '') + String(Math.floor(s / 60) % 60).padStart(h ? 2 : 1, '0') + ':' + String(s % 60).padStart(2, '0'); };
  const show = i => {
    if (i < at || !rows.length) { at = -1; rows = []; }
    const dirty = new Set(); let full = !now.children.length || at < 0;
    for (let k = at + 1; k <= i; k++) { const f = film[k]; if (f.h) { full = true; rows.length = Math.min(rows.length, f.h); while (rows.length < f.h) rows.push([]); $('#dim').textContent = `${f.w} × ${f.h}`; } for (const r of f.r || []) { rows[r.y] = r.s; dirty.add(r.y); } }
    at = i; if (full || dirty.size > rows.length / 2) fill(now, rows); else dirty.forEach(y => now.children[y]?.replaceWith(row(rows[y])));
    range.value = i; out.textContent = time(film[i].t) + ' / ' + time(film.at(-1).t);
  };
  const pause = () => { clearTimeout(timer); timer = 0; play.textContent = 'Play'; };
  const step = () => { if (at >= film.length - 1) return pause(); const gap = Math.min(film[at + 1].t - film[at].t, 1500) / +$('#speed').value; timer = setTimeout(() => { show(at + 1); step(); }, gap); };
  play.onclick = async () => {
    if (timer) return pause();
    if (!film) { play.textContent = 'Loading…'; const r = await fetch(`/app/lanes/${id}/film`).catch(() => null); const d = r?.ok && !r.redirected ? await r.json() : null; if (!d?.frames.length) { play.textContent = 'Play'; out.textContent = 'There is no recording.'; return; } film = d.frames; range.max = film.length - 1; range.hidden = false; past.replaceChildren(); playing = true; $('#back').hidden = false; show(0); }
    else if (at >= film.length - 1) show(0);
    play.textContent = 'Pause'; step();
  };
  range.oninput = () => { pause(); show(+range.value); };
  $('#back').onclick = () => { pause(); playing = false; film = null; rows = []; at = 0; range.hidden = true; $('#back').hidden = true; out.textContent = ''; ask(); };
})();
