(() => {
  const $ = (s, r = document) => r.querySelector(s), $$ = (s, r = document) => [...r.querySelectorAll(s)];
  $$('[data-toggle]').forEach(b => b.onclick = () => document.getElementById(b.dataset.toggle).classList.toggle('open'));
  $$('[data-submit]').forEach(s => s.onchange = () => s.form.submit());
  $$('[data-print]').forEach(b => b.onclick = () => print());
  const sent = new WeakMap();
  document.addEventListener('submit', e => {
    const b = e.submitter, f = e.target; if (b && b.dataset.confirm && !confirm(b.dataset.confirm)) return e.preventDefault();
    if (e.defaultPrevented || f.getAttribute('method') !== 'post') return;
    const what = [b?.getAttribute('formaction') || f.getAttribute('action'), ...[...new FormData(f)].map(([k, v]) => k + '=' + (v.name ?? v)), b?.name, b?.value].join('\n');
    if (sent.get(f) === what) return e.preventDefault(); // a double click sends the same form only once
    setTimeout(() => { if (!e.defaultPrevented) { sent.set(f, what); setTimeout(() => sent.delete(f), 10000); } });
  });
  const links = $$('aside nav a').filter(a => location.pathname === a.pathname || (!['/app', '/admin'].includes(a.pathname) && location.pathname.startsWith(a.pathname + '/')));
  if (links.length) links.at(-1).classList.add('on');
  if (document.body.classList.contains('app')) {
    const es = new EventSource('/app/live'); window.live = es;
    addEventListener('pagehide', () => es.close()); addEventListener('pageshow', e => { if (e.persisted) location.reload(); });
    es.addEventListener('notification', e => {
      const d = JSON.parse(e.data), u = $('#unread'); u.hidden = false; u.textContent = +(u.textContent || 0) + 1;
      const t = document.createElement('a'); t.className = 'toast'; t.textContent = d.title; t.href = d.href || '/app/notifications'; document.body.append(t); setTimeout(() => t.remove(), 6000);
    });
  }
})();
(() => {
  const $$ = (s, r = document) => [...r.querySelectorAll(s)];
  const times = r => $$('[data-ms]', r).forEach(x => { const s = Math.round(x.dataset.ms / 1000); x.textContent = s < 90 ? s + ' s' : Math.round(s / 60) + ' min'; });
  times(document);
  // go through the steps of a run again, at the pace they had, but never waiting for long
  const replay = () => $$('.replay').forEach(box => {
    const ol = box.parentElement.querySelector('ol.run'), [btn, bar, out] = box.children; let on = 0; box.hidden = false;
    const items = () => $$('li[data-seq]', ol);
    const show = n => { const l = items(); l.forEach((x, k) => x.hidden = k >= n); bar.max = l.length; bar.value = n; out.textContent = n + ' of ' + l.length; };
    const stop = () => { clearTimeout(on); on = 0; btn.textContent = 'Replay'; };
    const next = n => { const l = items(); show(n); if (n >= l.length) return stop(); on = setTimeout(next, Math.min(1500, Math.max(250, (l[n].dataset.at - l[n - 1].dataset.at) * 60)), n + 1); };
    btn.onclick = () => { if (on) return stop(); btn.textContent = 'Pause'; next(+bar.value >= items().length ? 1 : +bar.value); };
    bar.oninput = () => { stop(); show(+bar.value); };
  });
  replay();
  const box = document.querySelector('[data-live]'); if (!box || !window.live) return;
  const key = box.dataset.live;
  const busy = () => $$('textarea,input:not([type=hidden]):not([type=checkbox]):not([type=range]):not([readonly])', box).some(x => x.value !== x.defaultValue) || $$('input[type=checkbox]', box).some(x => x.checked !== x.defaultChecked) || /^(INPUT|TEXTAREA|SELECT)$/.test(document.activeElement?.tagName || '');
  let wait = 0;
  const renew = () => { clearTimeout(wait); wait = setTimeout(async () => {
    if (!busy()) try {
      const r = await fetch(location.href); if (!r.ok) throw 0;
      const d = new DOMParser().parseFromString(await r.text(), 'text/html').querySelector('[data-live]');
      if (d && !busy()) { const open = $$('details[open]:not(.file)', box).length; if (!open) { box.innerHTML = d.innerHTML; times(box); replay(); return; } }
    } catch {}
    if (document.querySelector('.fresh')) return;
    const b = document.createElement('button'); b.className = 'btn fresh'; b.textContent = 'Something has changed. Show it'; b.onclick = () => location.reload(); document.body.append(b);
  }, 400); };
  window.live.addEventListener('moved', e => { if (key === 'all' || JSON.parse(e.data).issue === +key) renew(); });
  window.live.addEventListener('step', e => {
    const d = JSON.parse(e.data);
    if (box.dataset.attempt === String(d.attempt)) return renew();
    $$('[data-now="' + d.attempt + '"]').forEach(x => x.textContent = d.title);
  });
})();
