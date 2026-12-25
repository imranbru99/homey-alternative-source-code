(() => {
  const $ = (s, r = document) => r.querySelector(s), $$ = (s, r = document) => [...r.querySelectorAll(s)];
  // switches work without a reload; without this script they are ordinary forms
  document.addEventListener('submit', async e => {
    const f = e.target; if (!f.dataset.live) return;
    e.preventDefault();
    const b = f.querySelector('button'); if (b) b.disabled = true;
    try {
      const r = await fetch(f.action, { method: 'POST', body: new URLSearchParams(new FormData(f)), headers: { 'X-Live': '1' }, redirect: 'manual' });
      if (r.status !== 204) location.reload(); else if (f.dataset.live === 'reload') location.reload();
    } catch { location.reload(); }
    if (b) b.disabled = false;
  });
  $$('input.level').forEach(i => i.onchange = () => i.form.requestSubmit());
  $$('[data-copy]').forEach(b => b.onclick = async () => { await navigator.clipboard.writeText($(b.dataset.copy).value || $(b.dataset.copy).textContent); b.textContent = 'Copied'; });
  if (!window.live) return;
  let stale = 0;
  window.live.addEventListener('home', e => {
    const d = JSON.parse(e.data);
    if (d.mode) $$('.modes button').forEach(b => { b.classList.toggle('on', b.value === d.mode); b.setAttribute('aria-pressed', b.value === d.mode); });
    if (d.dev) $$(`[data-dev="${d.dev}"]`).forEach(t => {
      if (d.asked !== undefined) { const a = $(`[data-ask="${d.prop}"]`, t); if (a) { a.hidden = false; a.textContent = 'waiting for the device'; } return; }
      const a = $(`[data-ask="${d.prop}"]`, t); if (a) a.hidden = true;
      if (d.lost) return;
      $$(`[data-shown="${d.prop}"]`, t).forEach(x => x.textContent = d.shown);
      const k = $(`form[data-prop="${d.prop}"]`, t);
      if (k) { const r = $('.rocker', k); if (r) { r.classList.toggle('on', d.val === 1); r.setAttribute('aria-pressed', d.val === 1); k.value.value = d.val === 1 ? 0 : 1; } const l = $('.level', k); if (l && document.activeElement !== l) l.value = d.val; }
      if (['on', 'open', 'motion', 'smoke', 'wet', 'armed'].includes(d.prop)) t.classList.toggle('lit', d.val === 1);
    });
    const feed = $('#feed');
    if (feed && d.id && !['power', 'lux', 'temperature', 'humidity'].includes(d.prop)) {
      const li = document.createElement('li'), a = document.createElement('a'), w = document.createElement('div'), b = document.createElement('b'), t = document.createElement('time');
      a.href = '/app/timeline/' + d.id; a.textContent = d.text; b.append(a); w.append(b); t.textContent = 'now'; li.append(document.createElement('span'), w, t); feed.prepend(li); while (feed.children.length > 9) feed.lastChild.remove();
    }
    if (d.flow && $(`[data-flow="${d.flow}"]`) && !stale) { stale = 1; const n = $('#newrun'); if (n) n.hidden = false; }
  });
})();
