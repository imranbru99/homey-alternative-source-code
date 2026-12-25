(() => {
  const root = document.getElementById('board'); if (!root) return;
  const D = JSON.parse(root.dataset.board), cat = D.catalog, F = D.flow;
  for (const k of ['when', 'if', 'then', 'else']) F[k] ||= [];
  const el = (t, a = {}, ...kids) => { const e = document.createElement(t); for (const [k, v] of Object.entries(a)) { if (k.startsWith('on')) e[k] = v; else if (k === 'class') e.className = v; else if (v === true) e.setAttribute(k, ''); else if (v !== false && v != null) e.setAttribute(k, v); } e.append(...kids.filter(x => x != null)); return e; };
  const ico = n => { const s = document.createElementNS('http://www.w3.org/2000/svg', 'svg'), u = document.createElementNS('http://www.w3.org/2000/svg', 'use'); s.setAttribute('class', 'ico'); s.setAttribute('aria-hidden', 'true'); u.setAttribute('href', '/static/things.svg#' + n); s.append(u); return s; };
  let seq = 0, dirty = false, problems = {}, timer;
  const nid = () => { let id; do id = 'n' + (++seq).toString(36); while (root.dataset.board.includes('"' + id + '"')); return id; };
  const dev = id => cat.devices.find(d => d.id === id), props = id => { const d = dev(id); return d ? cat.kinds[d.kind].props : []; }, prop = (id, n) => props(id).find(p => p.name === n);
  const LABEL = {
    when: { device: ['A device reports', 'bulb'], time: ['A time of day', 'clock'], sun: ['Sunrise or sunset', 'sun'], mode: ['The home changes its mode', 'home'], arrive: ['Somebody comes home', 'users'], leave: ['Somebody leaves', 'users'], every: ['At intervals', 'loop'], cheap: ['Power gets cheap', 'gauge'] },
    if: { device: ['A device is', 'bulb'], time: ['Between two times', 'clock'], days: ['On certain days', 'list'], sun: ['The sun is', 'sun'], mode: ['The mode is', 'home'], home: ['Somebody is home', 'users'], cheap: ['Power is cheap', 'gauge'], price: ['The price is', 'gauge'], var: ['A variable is', 'list'] },
    then: { set: ['Change a device', 'bulb'], keep: ['Keep a temperature', 'thermo'], wait: ['Wait', 'clock'], await: ['Wait until', 'clock'], if: ['Decide', 'branch'], repeat: ['Repeat', 'loop'], mode: ['Change the mode', 'home'], say: ['Send a message', 'bell'], var: ['Remember a value', 'list'], stop: ['Stop here', 'check'] }
  };
  const fresh = (place, t) => {
    const c = { id: nid(), do: t, val: { n: 0 } };
    const first = f => (cat.devices.find(f) || {}).id || 0;
    if (t === 'device') { c.dev = first(d => ['motion', 'contact', 'button'].includes(d.kind)) || first(() => true); fixProp(c, false); }
    if (t === 'set') { c.dev = first(d => d.kind === 'light') || first(d => cat.kinds[d.kind].props.some(p => p.set)); fixProp(c, true); }
    if (t === 'keep') { c.dev = first(d => d.kind === 'heater') || first(d => d.kind === 'plug'); c.sensor = first(d => d.kind === 'climate'); c.val.n = 20; c.gap = .6; }
    if (t === 'time') { c.at = place === 'when' ? '07:00' : '22:00'; if (place !== 'when') c.until = '06:00'; c.days = []; }
    if (t === 'days') c.days = [1, 2, 3, 4, 5];
    if (t === 'sun') c.sun = place === 'when' ? 'sunset' : 'down';
    if (t === 'mode') c.mode = 'night';
    if (t === 'every') c.max = 15;
    if (t === 'cheap') c.hours = 4;
    if (t === 'price') { c.op = 'below'; c.val.n = .2; }
    if (t === 'wait') c.secs = 120;
    if (t === 'await') { c.max = 30; c.if = [fresh('if', 'device')]; }
    if (t === 'if') { c.if = [fresh('if', 'mode')]; c.then = []; c.else = []; }
    if (t === 'repeat') { c.max = 3; c.secs = 600; c.if = []; c.then = []; }
    if (t === 'var') { c.name = 'count'; c.op = place === 'then' ? 'add' : 'above'; c.val.n = 1; }
    if (t === 'say') c.text = '';
    return c;
  };
  function fixProp(c, set) {
    const ps = props(c.dev).filter(p => !set || p.set); if (!ps.some(p => p.name === c.prop)) c.prop = (ps[0] || {}).name || '';
    const p = prop(c.dev, c.prop); c.gap = 0; c.for = 0; c.val = { n: 0 };
    if (!p) return; if (!set) c.op = p.type === 'number' ? 'above' : 'is'; if (p.type === 'switch') c.val.n = 1; if (p.type === 'number') c.val.n = set ? Math.min(50, p.max) : p.name === 'temperature' ? 20 : Math.min(50, p.max);
  }
  const sel = (label, opts, v, fn) => { const s = el('select', { 'aria-label': label }); for (const [k, t] of opts) { const o = el('option', { value: k }, t); if (String(k) === String(v)) o.selected = true; s.append(o); } s.onchange = () => { fn(s.value); }; return s; };
  const numb = (label, v, fn, o = {}) => el('input', { type: 'number', step: 'any', 'aria-label': label, value: v ?? 0, ...o, oninput: e => { fn(+e.target.value || 0); touch(); } });
  const re = fn => v => { fn(v); draw(); touch(); }, qu = fn => v => { fn(v); touch(); };
  const devSel = (c, key, f, fn) => {
    const opts = []; if (!dev(c[key])) opts.push([0, 'Choose a device']);
    for (const d of cat.devices) if (f(d)) opts.push([d.id, d.room ? `${d.name} (${d.room})` : d.name]);
    return sel('Device', opts, c[key] || 0, re(v => { c[key] = +v; fn && fn(); }));
  };
  const vars = () => { const out = new Set(), walk = cs => (cs || []).forEach(c => { if (c.do === 'var' && c.name) out.add(c.name); walk(c.then); walk(c.else); }); walk(F.then); walk(F.else); return [...out]; };
  const value = (c, p, fixed) => {
    const out = [], src = c.val.var ? 'var' : c.val.dev ? 'dev' : 'n';
    if (!fixed && (!p || p.type !== 'moment')) out.push(sel('Where the value comes from', [['n', 'the value'], ['var', 'a variable'], ['dev', 'another device']], src, re(v => c.val = v === 'n' ? { n: 0 } : v === 'var' ? { n: 0, var: vars()[0] || 'count' } : { n: 0, dev: (cat.devices[0] || {}).id, prop: (props((cat.devices[0] || {}).id)[0] || {}).name })));
    if (src === 'var') out.push(sel('Variable', [...new Set([c.val.var, ...vars()])].map(v => [v, v]), c.val.var, qu(v => c.val.var = v)));
    else if (src === 'dev') out.push(sel('Device', cat.devices.map(d => [d.id, d.name]), c.val.dev, re(v => { c.val.dev = +v; c.val.prop = props(+v)[0].name; })), sel('Value', props(c.val.dev).filter(q => q.type !== 'moment').map(q => [q.name, q.label]), c.val.prop, qu(v => c.val.prop = v)));
    else if (p && p.type === 'switch') out.push(sel('Position', [[1, p.on], [0, p.off]], c.val.n, qu(v => c.val.n = +v)));
    else if (!p || p.type === 'number') out.push(numb('Value', c.val.n, v => c.val.n = v, p ? { min: p.min, max: p.max } : {}), p && p.unit ? el('span', {}, p.unit) : null);
    return out;
  };
  const days = c => { c.days ||= []; const w = el('span', { class: 'dc', role: 'group', 'aria-label': 'Days' }); ['Mo', 'Tu', 'We', 'Th', 'Fr', 'Sa', 'Su'].forEach((t, i) => w.append(el('button', { type: 'button', class: c.days.includes(i + 1) ? 'on' : '', 'aria-pressed': c.days.includes(i + 1), onclick: () => { c.days = c.days.includes(i + 1) ? c.days.filter(d => d !== i + 1) : [...c.days, i + 1].sort(); draw(); touch(); } }, t))); return w; };
  const time = (c, k, l) => el('input', { type: 'time', 'aria-label': l, value: c[k] || '', oninput: e => { c[k] = e.target.value; touch(); } });
  const who = c => sel('Person', [[0, 'anybody'], ...cat.people.map(p => [p.id, p.name])], c.who || 0, qu(v => c.who = +v));
  const modes = [['day', 'day'], ['night', 'night'], ['away', 'away']];
  const unitOf = s => s && s % 3600 === 0 ? 3600 : s && s % 60 === 0 ? 60 : 1;
  const dur = c => { const u = unitOf(c.secs); return [numb('How long', (c.secs || 0) / u, v => c.secs = Math.round(v * (c._u || u)), { min: 1 }), sel('Unit', [[1, 'seconds'], [60, 'minutes'], [3600, 'hours']], u, re(v => { c.secs = Math.round((c.secs || 0) / unitOf(c.secs) * v); }))]; };
  function fields(place, c) {
    const p = prop(c.dev, c.prop), t = s => el('span', {}, s);
    switch (c.do) {
      case 'device': {
        const out = [devSel(c, 'dev', () => true, () => fixProp(c, false))]; if (!p) return out;
        if (props(c.dev).length > 1) out.push(sel('Value', props(c.dev).map(q => [q.name, q.label]), c.prop, re(v => { c.prop = v; fixProp(c, false); })));
        if (p.type === 'moment') { out.push(t('is pressed')); return out; }
        const ops = p.type === 'number' ? (place === 'when' ? [['above', 'rises above'], ['below', 'falls below']] : [['above', 'is above'], ['below', 'is below']]) : [['is', place === 'when' ? 'becomes' : 'is']];
        if (place === 'when') ops.push(['changes', 'changes']);
        out.push(ops.length > 1 ? sel('How', ops, c.op, re(v => { c.op = v; if (v === 'changes') { c.for = 0; c.gap = 0; } })) : t('is'));
        if (c.op !== 'changes') { out.push(...value(c, p, place === 'when')); if (place === 'when') { out.push(t('for'), numb('Minutes', c.for || 0, v => c.for = Math.round(v), { min: 0, max: 1440 }), t('min')); if (p.type === 'number') out.push(t('gap'), numb('Gap', c.gap || 0, v => c.gap = v, { min: 0 })); } }
        return out;
      }
      case 'time': return place === 'when' ? [t('at'), time(c, 'at', 'Time'), days(c)] : [t('from'), time(c, 'at', 'From'), t('to'), time(c, 'until', 'To'), days(c)];
      case 'days': return [days(c)];
      case 'sun': return place === 'when' ? [numb('Minutes', c.offset || 0, v => c.offset = Math.round(v), { min: -180, max: 180 }), t('minutes after'), sel('Event', [['sunrise', 'sunrise'], ['sunset', 'sunset']], c.sun, qu(v => c.sun = v)), days(c)] : [sel('Sun', [['up', 'up'], ['down', 'down']], c.sun, qu(v => c.sun = v))];
      case 'mode': return [sel('Mode', modes, c.mode, qu(v => c.mode = v))];
      case 'arrive': case 'leave': case 'home': return [who(c)];
      case 'every': return [sel('Interval', [5, 10, 15, 20, 30, 60, 120, 180, 240, 360, 720].map(m => [m, m < 60 ? `every ${m} minutes` : m === 60 ? 'every hour' : `every ${m / 60} hours`]), c.max, qu(v => c.max = +v))];
      case 'cheap': return [t('one of the'), numb('Hours', c.hours, v => c.hours = Math.round(v), { min: 1, max: 23 }), t('cheapest hours of the day')];
      case 'price': return [sel('How', [['below', 'below'], ['above', 'above']], c.op, qu(v => c.op = v)), ...value(c, null, true), t(cat.currency + ' per kWh')];
      case 'var': {
        const n = el('input', { 'aria-label': 'Name of the variable', value: c.name || '', maxlength: 24, oninput: e => { c.name = e.target.value; touch(); } });
        return place === 'then' ? [sel('How', [['set', 'set'], ['add', 'add to']], c.op, qu(v => c.op = v)), n, ...value(c, null)] : [n, sel('How', [['above', 'is above'], ['below', 'is below'], ['is', 'is']], c.op, qu(v => c.op = v)), ...value(c, null)];
      }
      case 'set': return [devSel(c, 'dev', d => cat.kinds[d.kind].props.some(q => q.set), () => fixProp(c, true)), props(c.dev).filter(q => q.set).length > 1 ? sel('Value', props(c.dev).filter(q => q.set).map(q => [q.name, q.label]), c.prop, re(v => { c.prop = v; const g = prop(c.dev, v); c.val = { n: g.type === 'switch' ? 1 : 50 }; })) : null, t('to'), ...value(c, p)];
      case 'keep': return [devSel(c, 'dev', d => cat.kinds[d.kind].props.some(q => q.name === 'on' && q.set)), t('so that'), devSel(c, 'sensor', d => d.kind === 'climate'), t('stays at'), ...value(c, null), t('°C, gap'), numb('Gap', c.gap, v => c.gap = v, { min: .2, max: 5, step: .1 })];
      case 'wait': return dur(c);
      case 'await': return [t('but at most'), numb('Minutes', c.max, v => c.max = Math.round(v), { min: 1, max: 1440 }), t('minutes')];
      case 'if': return [];
      case 'repeat': return [t('at most'), numb('Rounds', c.max, v => c.max = Math.round(v), { min: 1, max: 200 }), t('times, with a pause of'), ...dur(c)];
      case 'say': return [el('input', { class: 'wide', 'aria-label': 'Message', maxlength: 200, placeholder: 'What should everybody read?', value: c.text || '', oninput: e => { c.text = e.target.value; touch(); } })];
    }
    return [];
  }
  const adder = (place, list, text) => { const s = sel(text, [['', text], ...Object.entries(LABEL[place]).map(([k, [t]]) => [k, t])], '', v => { if (v) { list.push(fresh(place, v)); draw(); touch(); } }); s.className = 'adder'; return s; };
  const anyOf = (o, list) => list.length > 1 ? el('label', { class: 'check' }, el('input', { type: 'checkbox', checked: !!o.any, onchange: e => { o.any = e.target.checked; touch(); } }), 'One of these is enough') : null;
  function card(place, list, i) {
    const c = list[i], [title, icon] = LABEL[place][c.do] || [c.do, 'help'], d = dev(c.dev);
    const b = (n, l, fn, off) => el('button', { type: 'button', title: l, 'aria-label': l, disabled: off, onclick: () => { fn(); draw(); touch(); } }, ico(n));
    const w = el('div', { class: 'ec' + (problems[c.id] ? ' bad' : ''), 'data-id': c.id }, el('header', {}, ico(icon), el('span', {}, title), d && place === 'then' && cat.kinds[d.kind].sensitive ? el('span', { class: 'tag', style: 'flex:none' }, 'needs permission') : null, b('up', 'Move up', () => list.splice(i - 1, 0, list.splice(i, 1)[0]), i === 0), b('down', 'Move down', () => list.splice(i + 1, 0, list.splice(i, 1)[0]), i === list.length - 1), b('x', 'Remove this card', () => list.splice(i, 1))), el('div', { class: 'f' }, ...fields(place, c)));
    if (place === 'if') w.querySelector('.f').append(el('label', { class: 'check' }, el('input', { type: 'checkbox', checked: !!c.not, onchange: e => { c.not = e.target.checked; touch(); } }), 'not'));
    if (['await', 'if', 'repeat'].includes(c.do) && place === 'then') { c.if ||= []; w.append(el('div', { class: 'in c-and' }, el('small', {}, { await: 'Until', if: 'If', repeat: 'Until (may stay empty)' }[c.do]), ...lane('if', c.if), adder('if', c.if, 'Add a condition'), anyOf(c, c.if))); }
    if (['if', 'repeat'].includes(c.do) && place === 'then') { c.then ||= []; w.append(el('div', { class: 'in c-then' }, el('small', {}, c.do === 'if' ? 'Then' : 'In each round'), ...lane('then', c.then), adder('then', c.then, 'Add a step'))); }
    if (c.do === 'if' && place === 'then') { c.else ||= []; w.append(el('div', { class: 'in c-then' }, el('small', {}, 'Otherwise'), ...lane('then', c.else), adder('then', c.else, 'Add a step'))); }
    w.append(el('p', { class: 'err', hidden: !problems[c.id] }, problems[c.id] || ''));
    return w;
  }
  const lane = (place, list) => list.map((_, i) => card(place, list, i));
  function draw() {
    const g = document.getElementById('lanes'); g.replaceChildren(
      el('section', { class: 'lane c-when' }, el('h3', {}, 'When'), el('div', {}, ...lane('when', F.when), adder('when', F.when, 'Add a start'))),
      el('section', { class: 'lane c-and' }, el('h3', {}, 'And'), el('div', {}, ...lane('if', F.if), adder('if', F.if, 'Add a condition'), anyOf(F, F.if))),
      el('section', { class: 'lane c-then' }, el('h3', {}, 'Then'), el('div', {}, ...lane('then', F.then), adder('then', F.then, 'Add a step'))),
      ...(F.if.length || F.else.length ? [el('section', { class: 'lane c-then' }, el('h3', {}, 'Otherwise'), el('div', {}, ...lane('then', F.else), adder('then', F.else, 'Add a step')))] : []));
  }
  const body = () => JSON.stringify({ id: D.id, base: D.base, name: root.querySelector('[name=name]').value, note: root.querySelector('[name=note]').value, what: root.querySelector('[name=what]')?.value || '', flow: F });
  const post = u => fetch(u, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: body() });
  const mark = ps => { problems = {}; for (const p of ps || []) if (p.card && !problems[p.card]) problems[p.card] = p.text; root.querySelectorAll('[data-id]').forEach(n => { const p = problems[n.dataset.id], e = [...n.children].find(x => x.className === 'err'); n.classList.toggle('bad', !!p); e.hidden = !p; e.textContent = p || ''; }); };
  function touch() { dirty = true; clearTimeout(timer); timer = setTimeout(read, 350); }
  let turn = 0;
  async function read() {
    const me = ++turn; let r; try { r = await (await post('/app/flows/read')).json(); } catch { return; } if (me !== turn) return;
    const out = document.getElementById('reading'); out.replaceChildren(...(r.read || []).map(l => el('li', { class: 'd' + l.deep }, l.text)));
    if (!F.when.length && !F.then.length) out.replaceChildren(el('li', {}, 'The flow reads itself out here while you build it.'));
    mark(F.when.length || F.then.length ? r.problems : []);
    const w = document.getElementById('general'), gen = (r.problems || []).filter(p => !p.card).map(p => p.text).slice(0, 1);
    w.replaceChildren(...[...(F.when.length || F.then.length ? gen : [])].map(t => el('p', { class: 'note' }, t)), ...(r.clashes || []).map(t => el('div', { class: 'clash' }, t)));
  }
  document.getElementById('save').onclick = async e => {
    const b = e.currentTarget, m = document.getElementById('message'); b.disabled = true; m.textContent = '';
    try { const r = await post('/app/flows/save'), j = await r.json(); if (r.ok) { dirty = false; location.href = j.href; return; } m.textContent = j.error; mark(j.problems); } catch { m.textContent = 'The server did not answer. Your cards are still here.'; }
    b.disabled = false;
  };
  document.getElementById('tryform').onsubmit = e => { const f = e.target; f.doc.value = JSON.stringify(F); f.name.value = root.querySelector('[name=name]').value; };
  F.again ||= 'restart'; const ag = root.querySelector('[name=again]'); ag.value = F.again; ag.onchange = () => { F.again = ag.value; touch(); };
  root.querySelectorAll('[name=name],[name=note]').forEach(i => i.oninput = () => dirty = true);
  addEventListener('beforeunload', e => { if (dirty) e.preventDefault(); });
  draw(); read();
})();
