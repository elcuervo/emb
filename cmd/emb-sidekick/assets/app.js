(() => {
  'use strict';
  const main = document.getElementById('main');
  const navigation = document.getElementById('navigation');
  const connection = document.getElementById('connection');
  const rangeButtons = document.querySelectorAll('[data-range]');
  const svgNS = 'http://www.w3.org/2000/svg';
  // The page marker decides demo mode, not the generator: if demo.js fails to
  // load, demo.html must report that instead of silently fetching live data.
  const demoMode = document.body.classList.contains('demo');
  const demo = demoMode ? window.sidekickDemo || null : null;
  const demoCopy = demo && demo.copy ? demo.copy : {};
  const sampleWord = demoMode ? 'simulated' : 'measured';
  const percentileLabel = demoMode ? 'Simulated percentile' : 'Server percentile';
  const shortTime = new Intl.DateTimeFormat(undefined, { hour: '2-digit', minute: '2-digit', second: '2-digit' });
  let snapshot = null;
  let view = null;
  let userNavigated = false;
  let nodeID = null;
  let modelName = null;
  let windowMinutes = 5;
  let lastReceived = 0;
  let streamError = false;
  let fetchError = false;
  let lastStatus = '';

  function element(tag, className, text) {
    const node = document.createElement(tag);
    if (className) node.className = className;
    if (text !== undefined) node.textContent = text;
    return node;
  }
  function append(parent, ...children) {
    parent.append(...children);
    return parent;
  }
  function valid(value) { return typeof value === 'number' && Number.isFinite(value); }
  function clamp(value, low, high) { return Math.min(high, Math.max(low, value)); }
  function number(value) {
    if (!valid(value)) return 'Unavailable';
    // Integers render without layout surprises; a real fraction of one still reads as non-zero.
    if (value > 0 && value < 1) return '<1';
    return new Intl.NumberFormat(undefined, { maximumFractionDigits: 0 }).format(value);
  }
  function measure(value, suffix) { return valid(value) ? `${number(value)} ${suffix}` : 'Unavailable'; }
  function rate(value, suffix) { return measure(value, `${suffix}/s`); }
  function latency(value) {
    if (!valid(value)) return 'Unavailable';
    return value >= 1000 ? measure(value / 1000, 'ms') : measure(value, 'µs');
  }
  function memory(value) { return measure(value, 'MB'); }
  function bytes(value) {
    if (!valid(value)) return 'Unavailable';
    const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB'];
    let size = Math.max(0, value), unit = 0;
    while (size >= 1024 && unit < units.length - 1) { size /= 1024; unit += 1; }
    return `${new Intl.NumberFormat(undefined, { maximumFractionDigits: size < 10 ? 1 : 0 }).format(size)} ${units[unit]}`;
  }
  function percent(value) { return measure(valid(value) ? value * 100 : null, '%'); }
  function ratio(value) { return valid(value) ? new Intl.NumberFormat(undefined, { maximumFractionDigits: 2 }).format(value) : 'Unavailable'; }
  function axisNumber(value) { return valid(value) ? new Intl.NumberFormat(undefined, { maximumFractionDigits: Math.abs(value) < 10 ? 2 : 0 }).format(value) : 'Unavailable'; }
  function percentage(value) { return measure(value, '%'); }
  function stamp(value) {
    const time = typeof value === 'number' ? value : Date.parse(value);
    return Number.isFinite(time) ? shortTime.format(time) : 'Unavailable';
  }
  function timeAgo(value) {
    const time = Date.parse(value);
    if (!Number.isFinite(time)) return 'No successful sample';
    const seconds = Math.max(0, Math.floor((Date.now() - time) / 1000));
    return seconds < 60 ? `${seconds}s ago` : `${Math.floor(seconds / 60)}m ${seconds % 60}s ago`;
  }
  function severity(value) { return ['healthy', 'degraded', 'critical', 'no_data'].includes(value) ? value : 'no_data'; }
  function badge(value) {
    const label = severity(value);
    const item = element('span', 'health', label === 'no_data' ? 'No data' : label);
    item.dataset.health = label;
    return item;
  }
  function stateTone(state) {
    if (state === 'connected' || state === 'idle') return 'good';
    if (state === 'stale' || state === 'starting') return 'warn';
    if (state === 'disconnected' || state === 'auth_failed') return 'hot';
    return 'muted';
  }
  // Tone is presentation pressure toward the track's end, not a new threshold claim.
  function pressureTone(fraction) {
    if (!valid(fraction)) return 'muted';
    if (fraction >= 0.9) return 'hot';
    if (fraction >= 0.7) return 'warn';
    return 'good';
  }
  function pair(label, value) {
    const item = element('div');
    append(item, element('dt', '', label), element('dd', '', value));
    return item;
  }
  function facts(items) {
    const list = element('dl', 'fact-list');
    items.forEach(([label, value]) => list.append(pair(label, value)));
    return list;
  }
  function section(title, meta) {
    const wrapper = element('section', 'section');
    const header = element('div', 'section-head');
    append(header, element('h2', '', title), element('p', 'meta', meta));
    wrapper.append(header);
    return wrapper;
  }
  function metric(label, value, note) {
    const cell = element('div', 'metric');
    const read = element('strong');
    const text = String(value);
    const cut = text.indexOf(' ');
    const unit = cut > 0 ? text.slice(cut + 1) : '';
    if (cut > 0 && /^[A-Za-zµ%/]+$/.test(unit)) {
      read.append(element('span', 'metric-number', text.slice(0, cut)), document.createTextNode(' '), element('span', 'metric-unit', text.slice(cut + 1)));
    } else {
      read.textContent = text;
    }
    append(cell, element('span', 'label', label), read);
    if (note) cell.append(element('small', '', note));
    return cell;
  }
  function stat(label, value, note) {
    const cell = element('div', 'stat');
    append(cell, element('span', 'label', label), element('strong', '', value));
    if (note) cell.append(element('small', '', note));
    return cell;
  }
  function warning(message) {
    return element('p', 'inline-status', message);
  }
  function hero(cells, history) {
    const block = element('section', 'hero');
    const head = element('div', 'hero-head');
    head.append(element('span', 'label', `Right now · ${windowMinutes} min window`));
    const numbers = element('div', 'hero-numbers');
    cells.forEach(cell => numbers.append(cell));
    append(block, head, numbers, spark(history));
    return block;
  }
  function windowPoints(history) {
    const reference = Date.parse(snapshot?.at);
    return (Array.isArray(history) ? history : []).filter(point => {
      const time = Date.parse(point?.at);
      return Number.isFinite(time) && (!Number.isFinite(reference) || (time >= reference - windowMinutes * 60000 && time <= reference));
    });
  }
  function spark(history) {
    const points = windowPoints(history);
    const values = points.map(point => valid(point.req_rate) ? point.req_rate : null);
    const readings = values.filter(valid);
    const latest = readings.length ? readings[readings.length - 1] : null;
    const svg = document.createElementNS(svgNS, 'svg');
    svg.setAttribute('class', 'hero-spark');
    svg.setAttribute('viewBox', '0 0 100 28');
    svg.setAttribute('preserveAspectRatio', 'none');
    svg.setAttribute('role', 'img');
    svg.setAttribute('aria-label', readings.length
      ? `Requests per second over the last ${windowMinutes} min. Latest ${rate(latest, 'req')}. Peak ${rate(Math.max(...readings), 'req')}.`
      : `No ${sampleWord} requests per second in the last ${windowMinutes} min.`);
    if (!readings.length) return svg;
    const times = points.map(point => Date.parse(point.at));
    const max = Math.max(...readings) || 1;
    const x = index => points.length > 1 ? index / (points.length - 1) * 100 : 50;
    const y = value => 26 - Math.max(0, value) / max * 22;
    function item(tag, attrs) {
      const node = document.createElementNS(svgNS, tag);
      Object.entries(attrs).forEach(([key, value]) => node.setAttribute(key, value));
      svg.append(node);
      return node;
    }
    item('line', { class: 'baseline', x1: 0, x2: 100, y1: 27.5, y2: 27.5 });
    const runs = [];
    let run = [];
    values.forEach((value, index) => {
      const gap = index > 0 && (!valid(values[index - 1]) || times[index] - times[index - 1] > 3500);
      if (!valid(value) || gap) {
        if (run.length) runs.push(run);
        run = [];
        if (!valid(value)) return;
      }
      run.push(index);
    });
    if (run.length) runs.push(run);
    runs.forEach(segment => {
      const line = segment.map((index, i) => `${i ? 'L' : 'M'}${x(index).toFixed(2)},${y(values[index]).toFixed(2)}`).join(' ');
      if (segment.length < 2) {
        item('circle', { class: 'end-dot', cx: x(segment[0]).toFixed(2), cy: y(values[segment[0]]).toFixed(2), r: 1.6 });
        return;
      }
      const head = `${x(segment[0]).toFixed(2)},27.5`, tail = `${x(segment[segment.length - 1]).toFixed(2)},27.5`;
      item('path', { class: 'area', d: `M${head} ${line.replace(/^M/, 'L')} L${tail} Z` });
      item('path', { class: 'trace', d: line });
    });
    let last = -1;
    values.forEach((value, index) => { if (valid(value)) last = index; });
    if (last >= 0) item('circle', { class: 'end-dot', cx: x(last).toFixed(2), cy: y(values[last]).toFixed(2), r: 1.6 });
    return svg;
  }
  function meterRow(label, value, fraction, tone) {
    const group = document.createDocumentFragment();
    const row = element('div', 'meter-row');
    append(row, element('span', 'label', label), element('span', 'value', value));
    const track = element('div', 'meter');
    track.dataset.tone = tone;
    track.setAttribute('role', 'img');
    track.setAttribute('aria-label', `${label}: ${value}`);
    const fill = element('span', 'fill');
    fill.style.width = `${Math.max(0, Math.min(100, fraction * 100)).toFixed(1)}%`;
    track.append(fill);
    append(group, row, track);
    return group;
  }
  function titleBand(title, description, health, reason, details) {
    const band = element('header', 'titleband');
    const left = element('div');
    append(left, element('h1', '', title), element('p', 'desc', description));
    const aside = element('div', 'aside');
    aside.append(badge(health));
    if (reason) aside.append(element('p', 'status-copy', reason));
    details.forEach(([label, value]) => {
      const line = element('p', 'meta');
      append(line, document.createTextNode(`${label} `), element('span', 'status-copy', value));
      aside.append(line);
    });
    append(band, left, aside);
    return band;
  }
  function chart(title, history, fields, unit, display) {
    const figure = element('div', 'chart');
    figure.append(element('span', 'chart-label', title));
    const points = windowPoints(history);
    const series = fields.map(field => points.map(point => valid(point[field.key]) ? point[field.key] : null));
    const readings = series.flat().filter(valid);
    const count = points.filter((_, index) => series.some(values => valid(values[index]))).length;
    const first = points.length ? stamp(points[0].at) : 'No sample';
    const last = points.length ? stamp(points[points.length - 1].at) : 'No sample';
    const latest = fields.map((field, index) => {
      const values = series[index];
      const value = values.length ? values[values.length - 1] : null;
      return `${field.label} ${display(value)}`;
    }).join(' · ');
    const summary = count ? `${count} ${sampleWord} ${count === 1 ? 'sample' : 'samples'} · ${first} to ${last} local · ${latest}` : `No ${sampleWord} samples in this window.`;
    figure.append(element('p', 'chart-summary', summary));
    if (!readings.length) return figure;
    const svg = document.createElementNS(svgNS, 'svg');
    const width = window.matchMedia('(max-width: 640px)').matches ? 340 : 600;
    svg.setAttribute('viewBox', `0 0 ${width} 205`);
    svg.setAttribute('role', 'img');
    svg.setAttribute('aria-label', `${title}. ${summary}`);
    const left = 65, right = width - 15, top = 12, bottom = 170;
    const ceiling = Math.max(...readings, 0);
    const max = ceiling || 1;
    const times = points.map(point => Date.parse(point.at));
    const span = Math.max(1, times[times.length - 1] - times[0]);
    const x = index => left + (times[index] - times[0]) / span * (right - left);
    const y = value => bottom - Math.max(0, value) / max * (bottom - top);
    function svgItem(tag, attrs, text) {
      const item = document.createElementNS(svgNS, tag);
      Object.entries(attrs).forEach(([key, value]) => item.setAttribute(key, value));
      if (text !== undefined) item.textContent = text;
      svg.append(item);
      return item;
    }
    [top, (top + bottom) / 2, bottom].forEach((row, index) => {
      svgItem('line', { class: 'gridline', x1: left, x2: right, y1: row, y2: row });
      svgItem('text', { class: 'axis', x: left - 9, y: row + 4, 'text-anchor': 'end' }, axisNumber(max * (1 - index / 2)));
    });
    svgItem('text', { class: 'axis', x: left, y: 199 }, first);
    svgItem('text', { class: 'axis', x: right, y: 199, 'text-anchor': 'end' }, last);
    svgItem('text', { class: 'axis', x: right, y: 12, 'text-anchor': 'end' }, unit);
    series.forEach(values => {
      let segment = '';
      values.forEach((value, index) => {
        if (!valid(value)) { segment = ''; return; }
        const gap = index > 0 && times[index] - times[index - 1] > 3500;
        segment += `${!segment || gap ? 'M' : 'L'}${x(index).toFixed(1)},${y(value).toFixed(1)} `;
        if (gap) segment = `M${x(index).toFixed(1)},${y(value).toFixed(1)} `;
        // Separate paths at missing samples and polling gaps; a single-point run remains a dot.
        const nextGap = index === values.length - 1 || !valid(values[index + 1]) || times[index + 1] - times[index] > 3500;
        if (nextGap) {
          if (segment.includes('L')) svgItem('path', { class: 'trace', d: segment });
          else svgItem('circle', { class: 'end-dot', cx: x(index), cy: y(value), r: 2.6 });
          segment = '';
        }
      });
    });
    figure.append(svg);
    return figure;
  }
  function navButton(label, key, selected, action) {
    const button = element('button', '', label);
    button.type = 'button';
    button.dataset.focusKey = key;
    if (selected) button.setAttribute('aria-current', 'page');
    button.addEventListener('click', action);
    return button;
  }
  function renderNavigation(nodes) {
    const links = [];
    const cluster = nodes.length > 1;
    const backLabel = view === 'node' ? '← Fleet overview' : 'Fleet overview';
    if (cluster) links.push(navButton(backLabel, 'fleet', view === 'fleet', () => { userNavigated = true; view = 'fleet'; modelName = null; render(true); }));
    if (view === 'node') {
      const selected = nodes.find(node => node.id === nodeID);
      if (selected) {
        if (cluster) {
          const index = nodes.indexOf(selected) + 1;
          const current = element('span', 'breadcrumb-current');
          current.setAttribute('aria-current', 'page');
          current.setAttribute('aria-label', `${selected.name || selected.address || 'Node'}, node ${index} of ${nodes.length}`);
          append(current,
            element('span', 'breadcrumb-current__name', selected.name || selected.address || 'Node'),
            element('span', 'breadcrumb-current__count', `NODE ${index} OF ${nodes.length}`));
          links.push(current);
        } else {
          links.push(navButton(selected.name || selected.address || 'Node', 'node-current', true, () => main.focus()));
        }
      }
    }
    navigation.replaceChildren(...links);
  }
  function rowCell(label, value, className = '') {
    const cell = element('span', className);
    append(cell, element('span', 'cell-label', label), typeof value === 'string' ? document.createTextNode(value) : value);
    return cell;
  }
  function recentEvents(events) {
    const reference = Date.parse(snapshot.at);
    return (Array.isArray(events) ? events : [])
      .filter(event => valid(event.at_us) && (!Number.isFinite(reference) || event.at_us / 1000 >= reference - windowMinutes * 60000))
      .sort((left, right) => right.at_us - left.at_us);
  }
  function eventP95(recent) {
    const sizes = recent.map(event => event.latency_us).filter(valid).sort((left, right) => left - right);
    return { count: sizes.length, value: sizes.length >= 10 ? sizes[Math.ceil(sizes.length * 0.95) - 1] : null };
  }
  function tailSection(node, recent) {
    const rolling = eventP95(recent);
    const diagnostics = node.diagnostics || {};
    const tail = section('Tail latency', `${demo ? 'Simulated percentiles' : 'Server percentiles'}, cache share and recent events`);
    tail.append(element('p', 'note', demo ? 'Percentiles are simulated for this demo fleet. The event figure covers the newest simulated request events.' : 'p50, p95 and p99 come from the node. The event figure is computed from measured request events. Executed percentiles cover requests that actually ran.'));
    const grid = element('div', 'stat-grid');
    append(grid,
      stat('p50 latency', latency(node.p50_us), percentileLabel),
      stat('p95 latency', latency(node.p95_us), percentileLabel),
      stat('p99 latency', latency(node.p99_us), percentileLabel),
      stat('p95 of recent events', rolling.count >= 10 ? latency(rolling.value) : 'Unavailable',
        rolling.count >= 10 ? `p95 of the last ${number(rolling.count)} ${sampleWord} requests in ${windowMinutes} min` : `${number(rolling.count)} ${sampleWord} requests in ${windowMinutes} min; 10 needed`),
      stat('Cached share', valid(diagnostics.cached_pct) ? percentage(diagnostics.cached_pct) : 'Unavailable', 'Of attributed requests in window'),
      stat('Executed p50 / p95 / p99', `${latency(diagnostics.uncached_p50_us)} / ${latency(diagnostics.uncached_p95_us)} / ${latency(diagnostics.uncached_p99_us)}`, 'Requests that ran, not cache-served'),
      stat('Executed requests', number(diagnostics.uncached_n), 'Attributed requests that actually ran'));
    tail.append(grid);
    tail.append(latencyRange(node));
    return tail;
  }
  function pathSection(node) {
    const diagnostics = node.diagnostics || {};
    const models = Array.isArray(node.models) ? node.models : [];
    let runs = 0, dispatch = 0, admit = 0, run = 0;
    models.forEach(model => {
      const means = model.diagnostics || {};
      const count = valid(means.runs) ? means.runs : 0;
      if (!count) return;
      runs += count;
      dispatch += (valid(means.dispatch_wait_mean_us) ? means.dispatch_wait_mean_us : 0) * count;
      admit += (valid(means.admission_wait_mean_us) ? means.admission_wait_mean_us : 0) * count;
      run += (valid(means.run_mean_us) ? means.run_mean_us : 0) * count;
    });
    const block = section('Where the time goes', `${demo ? 'Simulated ' : ''}mean per executed request · cache-served requests excluded`);
    block.id = 'node-time';
    const meanTotal = runs ? (dispatch + admit + run) / runs : 0;
    if (!runs || !(meanTotal > 0)) {
      block.append(warning('No per-run phase means in this window, so the composition is unavailable.'));
      return block;
    }
    const parts = [
      { kind: 'dispatch', label: 'Dispatch wait', value: dispatch / runs },
      { kind: 'admit', label: 'Admission wait', value: admit / runs },
      { kind: 'run', label: 'Inference run', value: run / runs }
    ];
    const bar = element('div', 'pathbar');
    bar.setAttribute('role', 'img');
    bar.setAttribute('aria-label', `Mean per executed request: ${parts.map(part => `${part.label} ${latency(part.value)}`).join(', ')}.`);
    parts.forEach(part => {
      const segment = element('span');
      segment.dataset.kind = part.kind;
      segment.style.width = `${Math.max(0, part.value / meanTotal * 100).toFixed(2)}%`;
      segment.title = `${part.label} · ${latency(part.value)}`;
      bar.append(segment);
    });
    const legend = element('div', 'pathlegend');
    parts.forEach(part => {
      const row = element('div');
      const dot = element('span', 'pathlegend__dot');
      dot.dataset.kind = part.kind;
      append(row, dot, element('span', 'pathlegend__label', part.label), element('strong', '', latency(part.value)), element('small', '', percentage(part.value / meanTotal * 100)));
      legend.append(row);
    });
    block.append(bar, legend);
    if (valid(diagnostics.cached_pct)) {
      block.append(element('p', 'note', `Cache served ${percentage(diagnostics.cached_pct)} of lookups; the bar covers the ${percentage(100 - diagnostics.cached_pct)} that ran.`));
    } else {
      block.append(element('p', 'note', 'The window did not report a cached share; the bar still covers executed requests only.'));
    }
    return block;
  }
  function pressureSection(node) {
    const point = node.point || {};
    const diagnostics = node.diagnostics || {};
    const pressure = section('Cache, sessions and compute', `Latest ${sampleWord} point`);
    const rows = [];
    if (valid(point.cache_hit_rate)) {
      const hit = point.cache_hit_rate;
      rows.push(meterRow('Cache hit ratio', percentage(hit), hit / 100, pressureTone(1 - hit / 100)));
    }
    const models = Array.isArray(node.models) ? node.models : [];
    let busy = 0, total = 0;
    models.forEach(model => {
      const sample = model.point || {};
      if (valid(sample.sessions_busy) && valid(sample.sessions_total)) {
        busy += sample.sessions_busy;
        total += sample.sessions_total;
      }
    });
    if (total > 0) rows.push(meterRow('Sessions busy', `${number(busy)} / ${number(total)}`, busy / total, pressureTone(busy / total)));
    if (valid(point.err_rate) && valid(point.req_rate) && point.req_rate > 0) {
      const share = point.err_rate / point.req_rate;
      const tone = share === 0 ? 'good' : share >= 0.05 ? 'hot' : 'warn';
      rows.push(meterRow('Error share of requests', percent(share), share, tone));
    }
    if (valid(point.cpu_pct)) {
      const above = point.cpu_pct > 100;
      rows.push(meterRow(above ? 'CPU usage above one core average' : 'CPU usage', `${percentage(point.cpu_pct)} per core`, point.cpu_pct / 100,
        above ? 'hot' : pressureTone(point.cpu_pct / 100)));
    }
    if (valid(node.headroom_pct)) {
      rows.push(meterRow('CPU-budget headroom', percentage(node.headroom_pct), node.headroom_pct / 100, pressureTone(1 - node.headroom_pct / 100)));
    }
    if (valid(diagnostics.cache_bytes) && valid(diagnostics.cache_restore_limit_bytes) && diagnostics.cache_restore_limit_bytes > 0) {
      const fraction = diagnostics.cache_bytes / diagnostics.cache_restore_limit_bytes;
      rows.push(meterRow('Cache occupancy of restore limit', `${bytes(diagnostics.cache_bytes)} / ${bytes(diagnostics.cache_restore_limit_bytes)}`, fraction, pressureTone(fraction)));
    }
    const queue = [];
    if (valid(diagnostics.cpu_admission_waiters)) queue.push(['Admission waiters', number(diagnostics.cpu_admission_waiters)]);
    if (valid(diagnostics.cpu_admission_timeouts)) queue.push(['Admission timeouts', number(diagnostics.cpu_admission_timeouts)]);
    const unavailable = [];
    if (!valid(node.headroom_pct)) unavailable.push('CPU-budget headroom');
    if (!(valid(diagnostics.cache_bytes) && valid(diagnostics.cache_restore_limit_bytes) && diagnostics.cache_restore_limit_bytes > 0)) unavailable.push('cache occupancy');
    if (!valid(diagnostics.cpu_admission_waiters) && !valid(diagnostics.cpu_admission_timeouts)) unavailable.push('admission queue');
    if (!rows.length && !queue.length && !unavailable.length) pressure.append(warning('No cache, session, error, CPU or queue measurement in the latest point.'));
    rows.forEach(row => pressure.append(row));
    if (queue.length) {
      pressure.append(element('h3', '', 'Admission queue'));
      pressure.append(facts(queue));
    }
    if (unavailable.length) pressure.append(element('p', 'note', `Unavailable in this snapshot: ${unavailable.join(', ')}.`));
    return pressure;
  }
  function diagnosticsSection(node) {
    const diagnostics = node.diagnostics || {};
    const gate = [];
    if (typeof diagnostics.cpu_budget_enabled === 'boolean') gate.push(['CPU budget', diagnostics.cpu_budget_enabled ? 'Enabled' : 'Disabled']);
    if (valid(diagnostics.cpu_admission_waiters)) gate.push(['Admission waiters', number(diagnostics.cpu_admission_waiters)]);
    if (valid(diagnostics.cpu_admission_timeouts)) gate.push(['Admission timeouts', number(diagnostics.cpu_admission_timeouts)]);
    if (valid(diagnostics.cpu_admission_wait_us)) gate.push(['Cumulative admission wait', latency(diagnostics.cpu_admission_wait_us)]);
    if (valid(diagnostics.cpu_peak_tokens)) gate.push(['Peak CPU tokens', number(diagnostics.cpu_peak_tokens)]);
    if (valid(diagnostics.cpu_allowance)) {
      const source = diagnostics.cpu_allowance_src ? ` · ${diagnostics.cpu_allowance_src}` : '';
      gate.push(['CPU allowance', `${number(diagnostics.cpu_allowance)} cores${source}`]);
    }
    const host = [];
    if (valid(diagnostics.cpu_throttled_periods) && diagnostics.cpu_throttled_periods > 0) {
      const periods = valid(diagnostics.cpu_throttle_periods) ? ` / ${number(diagnostics.cpu_throttle_periods)}` : '';
      host.push(['Throttled periods', `${number(diagnostics.cpu_throttled_periods)}${periods}`]);
    }
    if (valid(diagnostics.cpu_throttle_us) && diagnostics.cpu_throttle_us > 0) host.push(['Throttled time', latency(diagnostics.cpu_throttle_us)]);
    if (valid(diagnostics.cpu_steal_us) && diagnostics.cpu_steal_us > 0) host.push(['Stolen time', latency(diagnostics.cpu_steal_us)]);
    if (!gate.length && !host.length) return null;
    const block = element('div', 'detail-block');
    block.append(element('h2', '', 'CPU gate and host'));
    if (gate.length) block.append(facts(gate));
    if (host.length) {
      if (gate.length) block.append(element('h3', '', 'Host pressure'));
      block.append(facts(host));
    }
    return block;
  }
  function historyHas(history, key) {
    return (Array.isArray(history) ? history : []).some(point => valid(point?.[key]));
  }
  function fleetCapacity(fleet, nodes) {
    const headroom = fleet.headroom || {};
    const saturation = fleet.saturation || {};
    const skew = fleet.skew || {};
    const bindings = Array.isArray(fleet.bindings) ? fleet.bindings.filter(binding => binding && binding.resource) : [];
    const headRows = [];
    if (valid(headroom.pct)) headRows.push(['Fleet headroom', percentage(headroom.pct)]);
    if (valid(headroom.min_pct)) headRows.push(['Minimum node', `${percentage(headroom.min_pct)}${headroom.min_node ? ` · ${headroom.min_node}` : ''}`]);
    if (headroom.uniform_low === true) headRows.push(['Uniform low', 'Every reporting node is below the small-headroom threshold']);
    if (valid(headroom.nodes_reporting)) headRows.push(['Reporting nodes', number(headroom.nodes_reporting)]);
    const satRows = [];
    if (valid(saturation.admission_waiters)) satRows.push(['Admission waiters', number(saturation.admission_waiters)]);
    if (valid(saturation.admission_timeouts)) satRows.push(['Admission timeouts', number(saturation.admission_timeouts)]);
    if (valid(saturation.sessions_busy) && valid(saturation.sessions_total)) satRows.push(['Sessions busy / total', `${number(saturation.sessions_busy)} / ${number(saturation.sessions_total)}`]);
    else if (valid(saturation.sessions_total)) satRows.push(['Sessions total', number(saturation.sessions_total)]);
    if (valid(saturation.nodes_reporting)) satRows.push(['Reporting nodes', number(saturation.nodes_reporting)]);
    const skewRows = [];
    if (valid(skew.ratio)) skewRows.push(['Imbalance ratio', `${ratio(skew.ratio)}× peers`]);
    if (valid(skew.max_share)) skewRows.push(['Largest share', percent(skew.max_share)]);
    if (skew.busiest) skewRows.push(['Busiest node', skew.busiest]);
    if (typeof skew.settled === 'boolean') skewRows.push(['Window', skew.settled ? 'Settled' : 'Collecting samples']);
    const bindingRows = bindings.map(binding => {
      const names = Array.isArray(binding.nodes) && binding.nodes.length ? ` · ${binding.nodes.join(', ')}` : '';
      return [binding.resource, `${number(binding.count)} ${binding.count === 1 ? 'node' : 'nodes'}${names}`];
    });
    const hasSkew = fleet.skew && skewRows.length > 0;
    if (!headRows.length && !satRows.length && !hasSkew && !bindingRows.length) return null;
    const capacity = section('Fleet capacity', 'CPU-budget headroom, saturation, skew and bindings');
    const grid = element('div', 'detail-grid');
    if (headRows.length) {
      const block = element('div', 'detail-block');
      block.append(element('h2', '', 'CPU-budget headroom'));
      block.append(element('p', 'note', 'Headroom in CPU admission tokens, not guaranteed throughput reserve.'));
      if (valid(headroom.pct)) block.append(meterRow('CPU-budget headroom', percentage(headroom.pct), headroom.pct / 100, pressureTone(1 - headroom.pct / 100)));
      block.append(facts(headRows));
      grid.append(block);
    }
    if (satRows.length) {
      const block = element('div', 'detail-block');
      append(block, element('h2', '', 'Saturation'), facts(satRows));
      grid.append(block);
    }
    if (hasSkew) {
      const block = element('div', 'detail-block');
      block.append(element('h2', '', 'Load skew'));
      block.append(element('p', 'note', 'Request-share skew; heterogeneous nodes can correctly differ by share.'));
      block.append(facts(skewRows));
      grid.append(block);
    }
    if (bindingRows.length) {
      const block = element('div', 'detail-block');
      block.append(element('h2', '', 'Bindings'));
      block.append(facts(bindingRows));
      grid.append(block);
    }
    capacity.append(grid);
    return capacity;
  }
  let graphCache = null;
  const motionQuery = window.matchMedia('(prefers-reduced-motion: reduce)');

  function graphLabel(node, narrow) {
    let text = (node.name || node.address || '').replace(/:\d+$/, '');
    if (narrow && /^\d+\.\d+\.\d+\.\d+$/.test(text)) text = `…${text.split('.').slice(-2).join('.')}`;
    return text;
  }

  function openNode(id) {
    userNavigated = true;
    view = 'node';
    nodeID = id;
    modelName = null;
    render(true);
  }

  function trafficSparkline(history, first) {
    const points = (Array.isArray(history) ? history : []).filter(point => valid(point?.req_rate)).slice(-300);
    const svg = document.createElementNS(svgNS, 'svg');
    svg.setAttribute('class', 'graph-peek__spark');
    svg.setAttribute('viewBox', '0 0 340 46');
    svg.setAttribute('role', 'img');
    const values = points.map(point => point.req_rate);
    const latest = values.length ? values[values.length - 1] : null;
    const peak = values.length ? Math.max(...values) : null;
    svg.setAttribute('aria-label', values.length ? `Requests per second over the last five minutes. Latest ${rate(latest, 'req')}. Peak ${rate(peak, 'req')}.` : 'No measured traffic in the last five minutes.');
    if (values.length < 2) return svg;
    const max = Math.max(...values, 1);
    const step = 330 / (values.length - 1);
    const x = index => 5 + index * step;
    const y = value => 40 - (value / max) * 32;
    const line = values.map((value, index) => `${index ? 'L' : 'M'}${x(index).toFixed(1)},${y(value).toFixed(1)}`).join(' ');
    function add(tag, attrs) {
      const item = document.createElementNS(svgNS, tag);
      Object.entries(attrs).forEach(([name, value]) => item.setAttribute(name, value));
      svg.append(item);
      return item;
    }
    add('path', { class: 'graph-peek__area', d: `M5,42 ${line.replace(/^M/, 'L')} L${x(values.length - 1).toFixed(1)},42 Z` });
    add('path', { class: 'graph-peek__trace', d: line, 'data-tone': first ? 'first' : 'base' });
    add('circle', { class: 'graph-peek__dot', cx: x(values.length - 1), cy: y(latest), r: 2.5, 'data-tone': first ? 'first' : 'base' });
    return svg;
  }

  function renderGraphPeek(cache) {
    if (!cache.peek) return;
    const part = cache.hoveredId ? cache.parts.find(item => item.id === cache.hoveredId) : null;
    const node = part?.nodeData;
    cache.peek.replaceChildren();
    const head = element('div', 'graph-peek__head');
    let spark, facts;
    if (!node) {
      head.append(element('span', 'graph-peek__idle', 'Hover or focus a node to see its last five minutes of traffic.'));
      spark = trafficSparkline(null, false);
      facts = 'Select a node to open its full view.';
    } else {
      const point = node.point || {};
      const share = valid(cache.total) && cache.total > 0 && valid(point.req_rate) ? point.req_rate / cache.total : null;
      append(head,
        element('strong', 'graph-peek__name', node.name || node.address || 'Node'),
        element('span', 'graph-peek__meta', `${rate(point.req_rate, 'req')} · ${share === null ? 'share unavailable' : percent(share)} · p95 ${latency(node.p95_us)}`));
      spark = trafficSparkline(node.history, node.id === cache.firstId);
      facts = `${(node.health || 'unknown').replaceAll('_', ' ')} · ${(node.state || 'starting').replaceAll('_', ' ')} · select to open`;
    }
    cache.peek.append(head, spark, element('p', 'graph-peek__facts', facts));
  }

  function showGraphPeek(id) {
    if (!graphCache) return;
    clearTimeout(graphCache.hoverTimer);
    graphCache.hoveredId = id;
    renderGraphPeek(graphCache);
  }

  function hideGraphPeek(id) {
    if (!graphCache || graphCache.hoveredId !== id) return;
    clearTimeout(graphCache.hoverTimer);
    graphCache.hoverTimer = setTimeout(() => {
      if (graphCache && graphCache.hoveredId === id) {
        graphCache.hoveredId = null;
        renderGraphPeek(graphCache);
      }
    }, 400);
  }

  function buildGraph(nodes, narrow, key) {
    const width = narrow ? 380 : 720, height = narrow ? 380 : 360;
    const cx = width / 2, cy = narrow ? 190 : 170, ring = narrow ? 105 : 120;
    const svg = document.createElementNS(svgNS, 'svg');
    svg.setAttribute('class', 'fleet-graph');
    svg.setAttribute('viewBox', `0 0 ${width} ${height}`);
    svg.setAttribute('role', 'img');
    svg.setAttribute('aria-label', `Node graph. ${nodes.length} clickable nodes around the fleet total. Spoke width and mark size are each node's share of ${demo ? 'simulated ' : ''}requests; node fill is health, and the first node to inspect is drawn with an orange ring and lane. Choosing a node opens its view; the membership table carries the same rows.`);
    function add(tag, attrs, text, parent = svg) {
      const mark = document.createElementNS(svgNS, tag);
      Object.entries(attrs).forEach(([name, value]) => mark.setAttribute(name, value));
      if (text !== undefined) mark.textContent = text;
      parent.append(mark);
      return mark;
    }
    add('circle', { class: 'fleet-graph__ring', cx, cy, r: ring });
    add('circle', { class: 'fleet-graph__hub', cx, cy, r: 46 });
    add('text', { class: 'fleet-graph__meta', x: cx, y: cy - 19, 'text-anchor': 'middle' }, `${number(nodes.length)} nodes`);
    const hubTotal = add('text', { class: 'fleet-graph__total', x: cx, y: cy + 3, 'text-anchor': 'middle' }, '');
    add('text', { class: 'fleet-graph__meta', x: cx, y: cy + 21, 'text-anchor': 'middle' }, 'req/s');
    const parts = nodes.map((node, index) => {
      const angle = -Math.PI / 2 + index * 2 * Math.PI / nodes.length;
      const group = add('g', { class: 'fleet-graph__node-group', role: 'button', tabindex: '0', 'aria-label': 'Open node' });
      const spoke = add('line', { class: 'fleet-graph__spoke' }, undefined, group);
      const hit = add('line', { class: 'fleet-graph__hit' }, undefined, group);
      const flow = add('line', { class: 'fleet-graph__flow', 'stroke-dasharray': '3 9' }, undefined, group);
      const packet = add('circle', { class: 'fleet-graph__packet', r: '2.2', opacity: '0' }, undefined, group);
      const halo = add('circle', { class: 'fleet-graph__halo', opacity: '0' }, undefined, group);
      const hitDot = add('circle', { class: 'fleet-graph__hit-dot' }, undefined, group);
      const mark = add('circle', { class: 'fleet-graph__node' }, undefined, group);
      const title = document.createElementNS(svgNS, 'title');
      mark.append(title);
      const label = add('text', { class: 'fleet-graph__label' }, undefined, group);
      const cos = Math.cos(angle), sin = Math.sin(angle);
      label.setAttribute('x', cx + cos * (ring + 34));
      label.setAttribute('y', cy + sin * (ring + 34) + (sin > 0.35 ? 4 : sin < -0.35 ? -4 : 0));
      label.setAttribute('text-anchor', cos > 0.35 ? 'start' : cos < -0.35 ? 'end' : 'middle');
      label.textContent = graphLabel(node, narrow);
      const part = { id: node.id, index, cos, sin, group, spoke, hit, hitDot, flow, packet, halo, mark, label, title, hot: false, nodeX: 0, nodeY: 0, radius: 5 };
      group.addEventListener('click', () => openNode(part.id));
      group.addEventListener('pointerenter', () => showGraphPeek(part.id));
      group.addEventListener('focus', () => showGraphPeek(part.id));
      group.addEventListener('pointerleave', () => hideGraphPeek(part.id));
      group.addEventListener('blur', () => hideGraphPeek(part.id));
      group.addEventListener('keydown', event => {
        if (event.key === 'Enter' || event.key === ' ') {
          event.preventDefault();
          openNode(part.id);
        }
      });
      return part;
    });
    return { key, narrow, svg, parts, hubTotal, cx, cy, ring, raf: 0, hotIndex: -1, visible: true, observer: null, peek: null, hoveredId: null, hoverTimer: null, total: 0, firstId: null };
  }

  function updateGraph(cache, fleet, nodes) {
    const total = fleet.req_rate;
    const shares = nodes.map(node => valid(total) && total > 0 && valid(node.point?.req_rate) && ['connected', 'idle'].includes(node.state) ? node.point.req_rate / total : null);
    const maxShare = Math.max(...shares.filter(valid), 0.0001);
    const first = fleet.first_node;
    cache.hubTotal.textContent = number(total);
    nodes.forEach((node, index) => {
      const part = cache.parts[index];
      const share = shares[index];
      const lost = share === null;
      const radius = lost ? 5 : 5 + (share / maxShare) * 13;
      const width = 1.2 + (lost ? 0 : share / maxShare) * 7;
      const nx = cache.cx + part.cos * cache.ring, ny = cache.cy + part.sin * cache.ring;
      const hot = Boolean(first && (node.name === first.name || node.id === first.id));
      part.mark.setAttribute('cx', nx);
      part.mark.setAttribute('cy', ny);
      part.mark.setAttribute('r', radius);
      part.spoke.setAttribute('x1', cache.cx + part.cos * 51);
      part.spoke.setAttribute('y1', cache.cy + part.sin * 51);
      part.spoke.setAttribute('x2', cache.cx + part.cos * (cache.ring - radius - 3));
      part.spoke.setAttribute('y2', cache.cy + part.sin * (cache.ring - radius - 3));
      part.spoke.setAttribute('stroke-width', width.toFixed(1));
      part.spoke.classList.toggle('fleet-graph__spoke--lost', lost);
      part.hit.setAttribute('x1', cache.cx + part.cos * 81);
      part.hit.setAttribute('y1', cache.cy + part.sin * 81);
      part.hit.setAttribute('x2', cache.cx + part.cos * (cache.ring - radius - 3));
      part.hit.setAttribute('y2', cache.cy + part.sin * (cache.ring - radius - 3));
      part.flow.setAttribute('x1', nx - part.cos * (radius + 3));
      part.flow.setAttribute('y1', ny - part.sin * (radius + 3));
      part.flow.setAttribute('x2', cache.cx + part.cos * 51);
      part.flow.setAttribute('y2', cache.cy + part.sin * 51);
      part.flow.setAttribute('stroke-width', Math.max(1, width * 0.45).toFixed(1));
      part.flow.style.display = lost ? 'none' : '';
      part.packet.setAttribute('r', (lost ? 0 : 1.8 + (share / maxShare) * 1.6).toFixed(1));
      part.packet.setAttribute('opacity', lost ? '0' : '1');
      part.packet.dataset.tone = hot ? 'hot' : 'base';
      part.nodeX = nx;
      part.nodeY = ny;
      part.radius = radius;
      part.hitDot.setAttribute('cx', nx);
      part.hitDot.setAttribute('cy', ny);
      part.hitDot.setAttribute('r', radius + 8);
      part.halo.setAttribute('cx', nx);
      part.halo.setAttribute('cy', ny);
      part.halo.setAttribute('r', radius + 5);
      part.halo.setAttribute('opacity', hot ? '0.55' : '0');
      const labelText = graphLabel(node, cache.narrow);
      part.label.textContent = hot && !cache.narrow ? `${labelText} · inspect first` : labelText;
      part.group.dataset.focusKey = `graph-node-${node.id}`;
      part.group.setAttribute('aria-label', `Open ${node.name || node.address}. State ${(node.state || 'starting').replaceAll('_', ' ')}. ${rate(node.point?.req_rate, 'req')}. ${lost ? 'Share unavailable' : `${percent(share)} of requests`}.${hot ? ' First node to inspect.' : ''}`);
      part.hot = hot;
      part.mark.dataset.health = severity(node.health);
      if (['connected', 'idle'].includes(node.state)) delete part.mark.dataset.state;
      else part.mark.dataset.state = 'lost';
      delete part.mark.dataset.tone;
      [part.spoke, part.flow].forEach(mark => {
        if (hot) mark.dataset.tone = 'hot'; else delete mark.dataset.tone;
      });
      part.label.classList.toggle('fleet-graph__label--hot', hot);
      part.title.textContent = `${node.name || node.address} · ${lost ? 'share unavailable' : `${percent(share)} of requests`} · ${(node.health || 'unknown').replaceAll('_', ' ')}`;
      part.nodeData = node;
    });
    cache.hotIndex = nodes.findIndex(node => Boolean(first && (node.name === first.name || node.id === first.id)));
    cache.total = total;
    cache.firstId = first?.id || null;
    if (cache.hoveredId) renderGraphPeek(cache);
  }

  function graphStill(cache) {
    cache.parts.forEach(part => {
      part.flow.setAttribute('stroke-dashoffset', '0');
      part.packet.setAttribute('opacity', '0');
    });
    if (cache.hotIndex >= 0) cache.parts[cache.hotIndex].halo.setAttribute('opacity', '0.55');
  }

  function graphPulse(cache) {
    if (motionQuery.matches || !cache.svg.isConnected || cache.visible === false) {
      cache.raf = 0;
      graphStill(cache);
      return;
    }
    const now = performance.now();
    const period = 12;
    cache.parts.forEach(part => {
      const offset = -((now / 1000 * 7) + part.index * (period / cache.parts.length)) % period;
      part.flow.setAttribute('stroke-dashoffset', offset.toFixed(2));
      if (!part.packet.getAttribute('r') || part.packet.getAttribute('r') === '0') return;
      const travel = (now / 2400 + part.index * 0.11) % 1;
      const startX = part.nodeX - part.cos * (part.radius + 3);
      const startY = part.nodeY - part.sin * (part.radius + 3);
      const endX = cache.cx + part.cos * 51;
      const endY = cache.cy + part.sin * 51;
      part.packet.setAttribute('cx', (startX + (endX - startX) * travel).toFixed(1));
      part.packet.setAttribute('cy', (startY + (endY - startY) * travel).toFixed(1));
      part.packet.setAttribute('opacity', (Math.sin(Math.PI * travel) * 0.95).toFixed(2));
    });
    if (cache.hotIndex >= 0) {
      const hot = cache.parts[cache.hotIndex];
      const pulse = 0.5 + 0.5 * Math.sin(now / 520);
      hot.halo.setAttribute('opacity', (0.25 + pulse * 0.4).toFixed(2));
      hot.halo.setAttribute('r', (Number(hot.mark.getAttribute('r')) + 4 + pulse * 2.5).toFixed(1));
    }
    cache.raf = requestAnimationFrame(() => graphPulse(cache));
  }

  function startGraph(cache) {
    if (cache.visible === false) return;
    if (motionQuery.matches) {
      if (cache.raf) cancelAnimationFrame(cache.raf);
      cache.raf = 0;
      graphStill(cache);
      return;
    }
    if (cache.raf) return;
    cache.raf = requestAnimationFrame(() => graphPulse(cache));
  }

  function observeGraph(cache) {
    if (cache.observer) return;
    cache.observer = new IntersectionObserver(entries => {
      const visible = entries.some(entry => entry.isIntersecting);
      cache.visible = visible;
      if (visible) startGraph(cache);
      else if (cache.raf) {
        cancelAnimationFrame(cache.raf);
        cache.raf = 0;
      }
    });
    cache.observer.observe(cache.svg);
  }

  motionQuery.addEventListener('change', () => {
    if (!graphCache) return;
    if (motionQuery.matches) startGraph(graphCache);
    else if (graphCache.svg.isConnected) startGraph(graphCache);
  });

  function fleetGraph(fleet, nodes) {
    const narrow = window.matchMedia('(max-width: 640px)').matches;
    const key = `${narrow}:${nodes.map(node => node.id).join('|')}`;
    if (!graphCache || graphCache.key !== key) {
      if (graphCache) {
        if (graphCache.raf) cancelAnimationFrame(graphCache.raf);
        if (graphCache.observer) graphCache.observer.disconnect();
      }
      graphCache = buildGraph(nodes, narrow, key);
    }
    updateGraph(graphCache, fleet, nodes);
    const block = section('Node graph', `${nodes.length} nodes · ${demo ? 'simulated ' : ''}share · orange ring = inspect first`);
    block.id = 'node-graph';
    block.append(graphCache.svg);
    block.append(element('p', 'note', 'Each node sits on the ring with one spoke to the fleet total. A wider spoke and larger mark mean a larger share. Node fill is health; the first node to inspect carries the orange ring and lane, and its traffic pulses brightest. Choose a node here or in the membership table below to open its view.'));
    if (!graphCache.peek) {
      graphCache.peek = element('div', 'graph-peek');
      graphCache.peek.setAttribute('role', 'status');
      graphCache.peek.setAttribute('aria-live', 'polite');
    }
    block.append(graphCache.peek);
    renderGraphPeek(graphCache);
    observeGraph(graphCache);
    startGraph(graphCache);
    return block;
  }

  function nodeAction(node) {
    const advice = node.advice;
    if (!advice) {
      const quiet = element('section', 'action');
      quiet.id = 'node-action';
      quiet.dataset.tone = 'quiet';
      quiet.append(element('h2', '', 'No action from current evidence'));
      quiet.append(element('p', 'action__text', 'The node names no repair. Its health and measured budget provide no action.'));
      return quiet;
    }
    const diagnostics = node.diagnostics || {};
    const block = element('section', 'action');
    block.id = 'node-action';
    const head = element('div', 'action__head');
    head.append(element('h2', '', 'What to do'));
    const cpuBound = (valid(diagnostics.cpu_admission_timeouts) && diagnostics.cpu_admission_timeouts > 0) ||
      (valid(node.headroom_pct) && node.headroom_pct < 15);
    head.append(element('span', 'action__tag', cpuBound ? 'CPU budget' : 'node advice'));
    block.append(head, element('p', 'action__text', String(advice)));
    const foot = element('div', 'action__foot');
    const facts = [];
    if (valid(node.headroom_pct)) facts.push(`Headroom ${percentage(node.headroom_pct)}`);
    if (valid(diagnostics.cpu_admission_timeouts)) facts.push(`${number(diagnostics.cpu_admission_timeouts)} admission timeouts`);
    if (valid(node.p95_us)) facts.push(`p95 ${latency(node.p95_us)}`);
    if (facts.length) foot.append(element('span', 'action__why', facts.join(' · ')));
    block.append(foot);
    return block;
  }

  function healthLegend() {
    const legend = element('div', 'legend');
    legend.id = 'health-legend';
    legend.setAttribute('aria-label', 'Colour legend');
    [
      ['healthy', 'Healthy'],
      ['degraded', 'Degraded'],
      ['critical', 'Critical'],
      ['lost', 'Lost'],
      ['ring', 'Inspect first']
    ].forEach(([tone, label]) => {
      const item = element('span', 'legend__item');
      const dot = element('span', 'legend__dot');
      dot.dataset.tone = tone;
      append(item, dot, element('span', '', label));
      legend.append(item);
    });
    return legend;
  }

  function fleetAction(fleet, nodes) {
    const first = fleet.first_node;
    const text = fleet.advice;
    const bindings = Array.isArray(fleet.bindings) ? fleet.bindings.filter(binding => binding && binding.resource) : [];
    if (!text && !first && !bindings.length) {
      const quiet = element('section', 'action');
      quiet.id = 'fleet-action';
      quiet.dataset.tone = 'quiet';
      quiet.append(element('h2', '', 'No action from current evidence'));
      quiet.append(element('p', 'action__text', 'Every reporting node is inside its budget and no resource binds. This panel changes when the evidence does.'));
      return quiet;
    }
    const block = element('section', 'action');
    block.id = 'fleet-action';
    const head = element('div', 'action__head');
    head.append(element('h2', '', 'What to do'));
    const resource = bindings.length ? bindings.map(binding => binding.resource.replaceAll('_', ' ')).join(' + ') : (first?.action || 'action');
    head.append(element('span', 'action__tag', resource));
    block.append(head);
    block.append(element('p', 'action__text', text || `Inspect ${first?.name || 'the first node'} first.`));
    if (first) {
      const foot = element('div', 'action__foot');
      const button = element('button', 'action__button', `Inspect ${first.name || first.id}`);
      button.type = 'button';
      button.addEventListener('click', () => openNode(first.id));
      const why = [first.action, first.phase, valid(first.share) ? `${percent(first.share)} of tail` : null].filter(Boolean).join(' · ');
      append(foot, button, element('span', 'action__why', why || 'Open the node named first'));
      block.append(foot);
    }
    return block;
  }

  function loadBar(fleet, nodes) {
    const total = fleet.req_rate;
    if (!valid(total) || total <= 0) return null;
    const measured = nodes.filter(node => valid(node.point?.req_rate) && ['connected', 'idle'].includes(node.state));
    if (!measured.length) return null;
    const first = fleet.first_node;
    const block = section('Load distribution', `${measured.length} of ${nodes.length} nodes · fill is health · stripe is inspect first`);
    block.id = 'load-distribution';
    const bar = element('div', 'loadbar');
    bar.setAttribute('role', 'img');
    bar.setAttribute('aria-label', `Request share by node: ${measured.map(node => `${node.name || node.address} ${percent(node.point.req_rate / total)}`).join(', ')}.`);
    measured.forEach(node => {
      const share = node.point.req_rate / total;
      const segment = element('span', 'loadbar__seg');
      segment.style.width = `${Math.max(0, share * 100).toFixed(2)}%`;
      segment.dataset.health = severity(node.health);
      if (first && (node.id === first.id || node.name === first.name)) segment.dataset.first = 'true';
      segment.title = `${node.name || node.address} · ${percent(share)} · ${(node.health || 'unknown').replaceAll('_', ' ')}`;
      bar.append(segment);
    });
    block.append(bar);
    const foot = element('div', 'loadbar__foot');
    const target = first ? measured.find(node => node.id === first.id || node.name === first.name) : null;
    if (target) foot.append(element('span', 'loadbar__first', `Inspect first: ${target.name || target.address} · ${percent(target.point.req_rate / total)}`));
    const lost = nodes.length - measured.length;
    if (lost > 0) foot.append(element('span', 'loadbar__lost', `${number(lost)} ${lost === 1 ? 'node' : 'nodes'} carry no measured share`));
    block.append(foot);
    return block;
  }

  function nodeShare(node, fleet) {
    const total = fleet.req_rate;
    if (!valid(total) || total <= 0 || !['connected', 'idle'].includes(node.state) || !valid(node.point?.req_rate)) return null;
    return node.point.req_rate / total;
  }

  function decimate(points, limit) {
    const list = Array.isArray(points) ? points : [];
    if (list.length <= limit) return list;
    if (limit <= 1) return [list[list.length - 1]];
    return Array.from({ length: limit }, (_, index) => list[Math.round(index * (list.length - 1) / (limit - 1))]);
  }

  function alignRates(history, times, tolerance) {
    const samples = (Array.isArray(history) ? history : [])
      .map(point => ({ at: Date.parse(point.at), value: valid(point.req_rate) ? point.req_rate : null }))
      .filter(sample => Number.isFinite(sample.at))
      .sort((left, right) => left.at - right.at);
    let cursor = 0;
    return times.map(at => {
      const target = Date.parse(at);
      if (!Number.isFinite(target)) return null;
      while (cursor + 1 < samples.length && Math.abs(samples[cursor + 1].at - target) <= Math.abs(samples[cursor].at - target)) cursor += 1;
      const sample = samples[cursor];
      return sample && Math.abs(sample.at - target) <= tolerance ? sample.value : null;
    });
  }

  function tinySpark(history, health) {
    const points = decimate(windowPoints(history), 60).filter(point => valid(point.req_rate));
    if (points.length < 2) return element('span', 'health-tile__nohist', 'History unavailable');
    const svg = document.createElementNS(svgNS, 'svg');
    svg.setAttribute('class', 'health-tile__spark');
    svg.setAttribute('viewBox', '0 0 100 24');
    svg.setAttribute('preserveAspectRatio', 'none');
    svg.setAttribute('role', 'img');
    svg.dataset.health = health;
    const values = points.map(point => point.req_rate);
    const peak = Math.max(...values, 1);
    const x = index => index / (values.length - 1) * 100;
    const y = value => 22 - Math.max(0, value) / peak * 18;
    const line = values.map((value, index) => `${index ? 'L' : 'M'}${x(index).toFixed(2)},${y(value).toFixed(2)}`).join(' ');
    function add(tag, attrs) {
      const mark = document.createElementNS(svgNS, tag);
      Object.entries(attrs).forEach(([name, value]) => mark.setAttribute(name, value));
      svg.append(mark);
      return mark;
    }
    add('path', { class: 'area', d: `M0,23 ${line.replace(/^M/, 'L')} L100,23 Z` });
    add('path', { class: 'trace', d: line });
    add('circle', { class: 'end-dot', cx: x(values.length - 1), cy: y(values[values.length - 1]), r: 1.6 });
    svg.setAttribute('aria-label', `Requests per second over the window. Latest ${rate(values[values.length - 1], 'req')}. Peak ${rate(Math.max(...values), 'req')}.`);
    return svg;
  }

  function healthRibbon(nodes) {
    const total = nodes.length;
    if (!total) return null;
    const counts = { healthy: 0, degraded: 0, critical: 0, no_data: 0 };
    nodes.forEach(node => { counts[severity(node.health)] += 1; });
    const reporting = nodes.filter(node => ['connected', 'idle'].includes(node.state)).length;
    const labels = [['healthy', 'Healthy'], ['degraded', 'Degraded'], ['critical', 'Critical'], ['no_data', 'No data']];
    const block = element('div', 'health-ribbon');
    const bar = element('div', 'health-ribbon__bar');
    bar.setAttribute('role', 'img');
    bar.setAttribute('aria-label', `Fleet health: ${labels.map(([key, label]) => `${counts[key]} ${label.toLowerCase()}`).join(', ')} across ${total} nodes. ${reporting} of ${total} reporting.`);
    labels.forEach(([key, label]) => {
      if (!counts[key]) return;
      const segment = element('span', 'health-ribbon__seg');
      segment.dataset.health = key;
      segment.style.width = `${counts[key] / total * 100}%`;
      segment.title = `${counts[key]} ${label.toLowerCase()}`;
      bar.append(segment);
    });
    const foot = element('div', 'health-ribbon__foot');
    labels.forEach(([key, label]) => {
      const item = element('span', 'health-ribbon__item');
      const dot = element('span', 'health-ribbon__dot');
      dot.dataset.health = key;
      append(item, dot, document.createTextNode(`${label} `), element('strong', '', number(counts[key])));
      foot.append(item);
    });
    foot.append(element('span', '', `${reporting} of ${total} reporting`));
    append(block, bar, foot);
    return block;
  }

  function healthTiles(fleet, nodes) {
    const grid = element('div', 'health-tiles');
    nodes.forEach(node => {
      const name = node.name || node.address || 'Unnamed node';
      const point = node.point || {};
      const share = nodeShare(node, fleet);
      const tile = element('button', 'health-tile');
      tile.type = 'button';
      tile.dataset.focusKey = `health-${node.id}`;
      tile.setAttribute('aria-label', [
        `Open ${name}.`,
        `Health ${severity(node.health).replaceAll('_', ' ')}.`,
        `Share ${share === null ? 'unavailable' : percent(share)}.`,
        `p95 ${latency(node.p95_us)}.`,
        `CPU ${percentage(point.cpu_pct)}.`,
        `Cache ${percentage(point.cache_hit_rate)}.`,
        `Errors ${rate(point.err_rate, 'err')}.`,
        `Sample ${node.last_ok ? timeAgo(node.last_ok) : 'unavailable'}.`
      ].join(' '));
      const head = element('div', 'health-tile__head');
      append(head, element('span', 'health-tile__name', name), badge(node.health));
      const facts = element('div', 'health-tile__facts');
      [
        ['Share', share === null ? 'Unavailable' : percent(share)],
        ['p95', latency(node.p95_us)],
        ['CPU', percentage(point.cpu_pct)],
        ['Cache', percentage(point.cache_hit_rate)],
        ['Errors', rate(point.err_rate, 'err')],
        ['Sample', node.last_ok ? timeAgo(node.last_ok) : 'No sample']
      ].forEach(([label, value]) => {
        const item = element('div', 'health-tile__fact');
        append(item, element('span', '', label), element('strong', '', value));
        facts.append(item);
      });
      append(tile, head, tinySpark(node.history, severity(node.health)), facts);
      tile.addEventListener('click', () => openNode(node.id));
      grid.append(tile);
    });
    return grid;
  }

  function p95Chart(fleet, nodes) {
    const measured = nodes.filter(node => valid(node.p95_us)).sort((left, right) => right.p95_us - left.p95_us);
    if (!measured.length) return warning('No node reported a p95 latency in this window.');
    const max = Math.max(...measured.map(node => node.p95_us), valid(fleet.p95_us) ? fleet.p95_us : 0, 1);
    const block = element('div', 'p95chart');
    block.setAttribute('role', 'img');
    block.setAttribute('aria-label', `p95 latency by node: ${measured.map(node => `${node.name || node.address} ${latency(node.p95_us)}`).join(', ')}. Fleet p95 ${latency(fleet.p95_us)}.`);
    measured.forEach(node => {
      const row = element('div', 'p95-row');
      const track = element('span', 'p95-track');
      const fill = element('span', 'p95-fill');
      fill.dataset.health = severity(node.health);
      fill.style.width = `${(node.p95_us / max * 100).toFixed(1)}%`;
      track.append(fill);
      if (valid(fleet.p95_us)) {
        const rule = element('span', 'p95-rule');
        rule.style.left = `${(fleet.p95_us / max * 100).toFixed(1)}%`;
        rule.title = `Fleet p95 ${latency(fleet.p95_us)}`;
        track.append(rule);
      }
      append(row, element('span', 'p95-name', node.name || node.address || 'Unnamed node'), track, element('span', 'p95-value', latency(node.p95_us)));
      block.append(row);
    });
    block.append(element('p', 'note', valid(fleet.p95_us) ? `Vertical rule: fleet p95 ${latency(fleet.p95_us)}.` : 'The fleet p95 is unavailable; bars compare against the slowest node.'));
    return block;
  }

  function clusterHealth(fleet, nodes) {
    const block = section('Cluster health', `${nodes.length} ${nodes.length === 1 ? 'node' : 'nodes'} · health and latency at a glance`);
    block.id = 'cluster-health';
    const ribbon = healthRibbon(nodes);
    if (ribbon) block.append(ribbon);
    block.append(healthTiles(fleet, nodes));
    block.append(element('h3', '', 'p95 latency by node'));
    block.append(p95Chart(fleet, nodes));
    return block;
  }

  function shareHistory(fleet, nodes) {
    const times = windowPoints(fleet.history).map(point => point.at);
    if (times.length < 2) return null;
    const measured = nodes.filter(node => ['connected', 'idle'].includes(node.state) && valid(node.point?.req_rate));
    if (measured.length < 2) return null;
    const ranked = measured.slice().sort((left, right) => right.point.req_rate - left.point.req_rate);
    const top = ranked.slice(0, 8);
    const remainderCount = ranked.length - top.length;
    const series = top.map(node => ({
      name: node.name || node.address || 'Node',
      // Node and fleet samples use independent clock reads; align within 1.5 poll intervals.
      values: alignRates(node.history, times, 1500)
    }));
    const totals = new Map((Array.isArray(fleet.history) ? fleet.history : []).map(point => [point.at, valid(point.req_rate) ? point.req_rate : null]));
    const remainder = times.map((at, index) => {
      const total = totals.get(at);
      if (!valid(total) || !series.every(item => valid(item.values[index]))) return null;
      const known = series.reduce((sum, item) => sum + item.values[index], 0);
      return Math.max(0, total - known);
    });
    if (remainderCount > 0) series.push({ name: `Other (${remainderCount} nodes)`, values: remainder, rest: true });
    const stackSums = times.map((_, index) => {
      const values = series.map(item => item.values[index]);
      return values.every(valid) ? values.reduce((sum, value) => sum + value, 0) : null;
    });
    const validIndices = stackSums.map((value, index) => valid(value) ? index : -1).filter(index => index >= 0);
    if (!validIndices.length) return null;
    const max = Math.max(...validIndices.map(index => stackSums[index]), 1);
    const lastIndex = validIndices[validIndices.length - 1];
    const latestTotal = stackSums[lastIndex] || 1;
    const latest = series.map(item => {
      const value = item.values[lastIndex];
      return `${item.name} ${valid(value) ? percent(value / latestTotal) : 'Unavailable'}`;
    }).join(' · ');
    const summary = `Latest share of requests: ${latest}.`;
    const width = window.matchMedia('(max-width: 640px)').matches ? 340 : 600;
    const height = 205;
    const left = 65, right = width - 15, chartTop = 12, bottom = 170;
    const stamped = times.map(Date.parse);
    const span = Math.max(1, stamped[stamped.length - 1] - stamped[0]);
    const x = index => left + (stamped[index] - stamped[0]) / span * (right - left);
    const y = value => bottom - Math.max(0, value) / max * (bottom - chartTop);
    const svg = document.createElementNS(svgNS, 'svg');
    svg.setAttribute('viewBox', `0 0 ${width} ${height}`);
    svg.setAttribute('role', 'img');
    svg.setAttribute('aria-label', `Request share over time. ${summary} The ${top.length} busiest nodes are drawn individually${remainderCount ? ` and ${remainderCount} in Other` : ''}.`);
    function add(tag, attrs, text) {
      const mark = document.createElementNS(svgNS, tag);
      Object.entries(attrs).forEach(([name, value]) => mark.setAttribute(name, value));
      if (text !== undefined) mark.textContent = text;
      svg.append(mark);
      return mark;
    }
    [chartTop, (chartTop + bottom) / 2, bottom].forEach((row, index) => {
      add('line', { class: 'gridline', x1: left, x2: right, y1: row, y2: row });
      add('text', { class: 'axis', x: left - 9, y: row + 4, 'text-anchor': 'end' }, axisNumber(max * (1 - index / 2)));
    });
    add('text', { class: 'axis', x: left, y: 199 }, stamp(times[0]));
    add('text', { class: 'axis', x: right, y: 199, 'text-anchor': 'end' }, stamp(times[lastIndex]));
    add('text', { class: 'axis', x: right, y: 12, 'text-anchor': 'end' }, 'req/s');
    let lower = times.map(() => 0);
    series.forEach((item, index) => {
      const upper = item.values.map((value, at) => lower[at] === null || !valid(value) ? null : lower[at] + value);
      const opacity = item.rest ? '0.28' : Math.max(0.12, 0.82 - index * 0.09).toFixed(2);
      let start = -1;
      function flush(end) {
        if (start < 0) return;
        const upperPath = [];
        const lowerPath = [];
        for (let at = start; at <= end; at += 1) {
          upperPath.push(`${at === start ? 'M' : 'L'}${x(at).toFixed(1)},${y(upper[at]).toFixed(1)}`);
        }
        for (let at = end; at >= start; at -= 1) {
          lowerPath.push(`L${x(at).toFixed(1)},${y(lower[at]).toFixed(1)}`);
        }
        const band = add('path', { class: 'share-band', d: `${upperPath.join(' ')} ${lowerPath.join(' ')} Z`, fill: item.rest ? 'var(--secondary)' : 'var(--paper)', 'fill-opacity': opacity });
        band.dataset.rest = item.rest ? 'true' : 'false';
        start = -1;
      }
      upper.forEach((value, at) => {
        if (valid(value)) {
          if (start < 0) start = at;
        } else {
          flush(at - 1);
        }
      });
      flush(upper.length - 1);
      lower = upper;
    });
    const figure = element('div', 'share-history');
    figure.append(element('span', 'chart-label', 'Request share over time'), element('p', 'chart-summary', summary), svg);
    const legend = element('div', 'share-legend');
    series.forEach((item, index) => {
      const entry = element('span', 'share-legend__item');
      const dot = element('span', 'share-legend__dot');
      if (item.rest) dot.classList.add('share-legend__dot--rest');
      else dot.style.opacity = Math.max(0.12, 0.82 - index * 0.09).toFixed(2);
      append(entry, dot, element('span', '', item.name));
      legend.append(entry);
    });
    figure.append(legend);
    return figure;
  }

  function meanOf(nodes, read) {
    const values = nodes.map(read).filter(valid);
    return values.length ? values.reduce((sum, value) => sum + value, 0) / values.length : null;
  }

  function comparisonSection(node, fleet, nodes) {
    const peers = nodes.filter(item => item.id !== node.id);
    if (!peers.length) return null;
    const share = nodeShare(node, fleet);
    const fleetP95 = valid(fleet.p95_us) ? fleet.p95_us : null;
    const p95Reference = fleetP95 ?? meanOf(peers, item => item.p95_us);
    const cpuMean = meanOf(peers, item => item.point?.cpu_pct);
    const cacheMean = meanOf(peers, item => item.point?.cache_hit_rate);
    const rows = [];
    function addRow(label, value, reference, fraction, tone) {
      const row = element('div', 'compare-row');
      const track = element('span', 'compare-track');
      track.setAttribute('aria-hidden', 'true');
      const fill = element('span', 'compare-fill');
      fill.dataset.tone = tone;
      fill.style.width = `${valid(fraction) ? clamp(fraction, 0, 1) * 100 : 0}%`;
      track.append(fill);
      append(row, element('span', 'compare-name', label), track, element('span', 'compare-value', reference ? `${value} · ${reference}` : value));
      rows.push(row);
    }
    addRow('Share of requests', share === null ? 'Unavailable' : percent(share), '', share, 'good');
    const p95Fraction = valid(node.p95_us) && valid(p95Reference) && p95Reference > 0 ? node.p95_us / p95Reference : null;
    addRow('p95 latency', latency(node.p95_us), valid(p95Reference) ? `${fleetP95 === null ? 'peer mean' : 'fleet'} ${latency(p95Reference)}` : 'fleet unavailable', p95Fraction, valid(p95Fraction) && p95Fraction > 1 ? 'hot' : 'good');
    const cpuFraction = valid(node.point?.cpu_pct) && valid(cpuMean) && cpuMean > 0 ? node.point.cpu_pct / cpuMean : null;
    addRow('CPU usage', percentage(node.point?.cpu_pct), valid(cpuMean) ? `peer mean ${percentage(cpuMean)}` : 'peer mean unavailable', cpuFraction, valid(cpuFraction) && cpuFraction > 1 ? 'warn' : 'good');
    const cacheFraction = valid(node.point?.cache_hit_rate) && valid(cacheMean) && cacheMean > 0 ? node.point.cache_hit_rate / cacheMean : null;
    addRow('Cache hit ratio', percentage(node.point?.cache_hit_rate), valid(cacheMean) ? `peer mean ${percentage(cacheMean)}` : 'peer mean unavailable', cacheFraction, valid(cacheFraction) && cacheFraction < 1 ? 'warn' : 'good');
    const block = section('Against the fleet', `This node compared with ${peers.length} ${peers.length === 1 ? 'peer' : 'peers'}`);
    block.id = 'node-compare';
    const list = element('div', 'compare');
    rows.forEach(row => list.append(row));
    block.append(list, element('p', 'note', 'Bars compare measured values; they are not health thresholds.'));
    return block;
  }

  function latencyRange(node) {
    const diagnostics = node.diagnostics || {};
    const rows = [];
    const server = [node.p50_us, node.p95_us, node.p99_us];
    if (server.some(valid)) rows.push({ label: 'Server', kind: 'server', values: server });
    const executed = [diagnostics.uncached_p50_us, diagnostics.uncached_p95_us, diagnostics.uncached_p99_us];
    if (executed.some(valid)) rows.push({ label: 'Executed', kind: 'executed', values: executed });
    if (!rows.length) return warning('No latency percentiles are reported for this node.');
    const narrow = window.matchMedia('(max-width: 640px)').matches;
    const width = narrow ? 340 : 600;
    const left = narrow ? 76 : 96;
    const right = width - 18;
    const height = 26 + rows.length * 44;
    const max = Math.max(...rows.flatMap(row => row.values.filter(valid)), 1);
    const x = value => left + Math.max(0, value) / max * (right - left);
    const svg = document.createElementNS(svgNS, 'svg');
    svg.setAttribute('viewBox', `0 0 ${width} ${height}`);
    svg.setAttribute('role', 'img');
    svg.setAttribute('aria-label', `Latency percentiles. ${rows.map(row => `${row.label}: p50 ${latency(row.values[0])}, p95 ${latency(row.values[1])}, p99 ${latency(row.values[2])}`).join('. ')}.`);
    function add(tag, attrs, text) {
      const mark = document.createElementNS(svgNS, tag);
      Object.entries(attrs).forEach(([name, value]) => mark.setAttribute(name, value));
      if (text !== undefined) mark.textContent = text;
      svg.append(mark);
      return mark;
    }
    [0, 0.5, 1].forEach(part => {
      add('line', { class: 'gridline', x1: x(max * part), x2: x(max * part), y1: 8, y2: height - 18 });
      add('text', { class: 'axis', x: x(max * part), y: height - 4, 'text-anchor': part === 0 ? 'start' : part === 1 ? 'middle' : 'end' }, latency(max * part));
    });
    rows.forEach((row, index) => {
      const rowY = 24 + index * 44;
      add('text', { class: 'row-label', x: 0, y: rowY + 4 }, row.label);
      add('line', { class: 'track', x1: left, x2: right, y1: rowY, y2: rowY });
      row.values.forEach(value => {
        if (!valid(value)) return;
        add('circle', { class: 'marker', 'data-kind': row.kind, cx: x(value), cy: rowY, r: 4 });
        add('text', { class: 'label', x: x(value), y: rowY - 9, 'text-anchor': 'middle' }, latency(value));
      });
    });
    const block = element('div', 'latency-band');
    block.append(svg, element('p', 'note', 'Markers are p50, p95 and p99 on a shared scale. Executed percentiles cover requests that ran.'));
    return block;
  }

  function sessionsHistory(node) {
    const models = Array.isArray(node.models) ? node.models : [];
    const byAt = new Map();
    models.forEach(model => (Array.isArray(model.history) ? model.history : []).forEach(point => {
      if (!point?.at) return;
      const entry = byAt.get(point.at) || { at: point.at, busy: 0, total: 0, busyKnown: false, totalKnown: false };
      if (valid(point.sessions_busy)) { entry.busy += point.sessions_busy; entry.busyKnown = true; }
      if (valid(point.sessions_total)) { entry.total += point.sessions_total; entry.totalKnown = true; }
      byAt.set(point.at, entry);
    }));
    return [...byAt.values()]
      .sort((left, right) => Date.parse(left.at) - Date.parse(right.at))
      .map(entry => ({ at: entry.at, sessions_busy: entry.busyKnown ? entry.busy : null, sessions_total: entry.totalKnown ? entry.total : null }));
  }

  function nodeContext(node, fleet, cluster) {
    const signals = Array.isArray(node.signals) ? node.signals.filter(Boolean) : [];
    const share = nodeShare(node, fleet);
    const name = node.name || node.address || 'Unnamed node';
    const address = node.address && node.address !== name ? node.address : '';
    const block = element('section', 'node-context');
    block.setAttribute('aria-label', `Node context: ${name}`);
    const nodeList = Array.isArray(snapshot.nodes) ? snapshot.nodes : [];
    const index = cluster ? nodeList.findIndex(item => item.id === node.id) : -1;
    if (cluster && index >= 0) {
      const mode = element('div', 'node-context__mode');
      append(mode,
        element('span', 'node-context__mode-label', 'Node view'),
        element('span', 'node-context__mode-position', `Node ${index + 1} of ${nodeList.length}`));
      block.append(mode);
    }
    const head = element('div', 'node-context__head');
    const state = element('span', 'pill', (node.state || 'starting').replaceAll('_', ' '));
    state.dataset.tone = stateTone(node.state);
    if (cluster && index >= 0) head.append(element('strong', 'node-context__name', name));
    else append(head, element('span', 'node-context__eyebrow', 'Node view'), element('strong', 'node-context__name', name));
    if (address) head.append(element('span', 'node-context__address', address));
    head.append(badge(node.health), state);
    if (cluster) {
      const back = element('button', 'node-context__back', '← Fleet overview');
      back.type = 'button';
      back.dataset.focusKey = 'node-back';
      back.addEventListener('click', () => { userNavigated = true; view = 'fleet'; modelName = null; render(true); });
      head.append(back);
    }
    block.append(head);
    const facts = element('div', 'node-context__facts');
    const entries = [];
    if (cluster) entries.push(['Share', share === null ? 'Unavailable' : percent(share)]);
    entries.push(['p95', latency(node.p95_us)], ['Last sample', node.last_ok ? timeAgo(node.last_ok) : 'No successful sample']);
    entries.forEach(([label, value]) => {
      const item = element('span');
      append(item, document.createTextNode(`${label} `), element('strong', '', value));
      facts.append(item);
    });
    block.append(facts);
    if (signals.length) {
      const list = element('ul', 'node-context__signals');
      list.setAttribute('aria-label', 'Health signals');
      signals.forEach(signal => list.append(element('li', '', signal)));
      block.append(list);
    } else {
      block.append(element('p', 'note', 'No health signals reported.'));
    }
    return block;
  }

  function fleetView(fleet, nodes) {
    const content = document.createDocumentFragment();
    content.append(hero([
      metric('Requests/s', rate(fleet.req_rate, 'req'), 'Fleet total'),
      metric('Tokens/s', rate(fleet.tok_rate, 'tok'), 'Fleet total'),
      metric('p95 latency', latency(fleet.p95_us), 'Recent completed requests'),
      metric('Nodes', number(fleet.discovered), 'Discovered members')
    ], fleet.history));
    content.append(titleBand('Fleet overview', demo ? (demoCopy.fleetDescription || 'Simulated fleet. Every figure is generated in your browser.') : 'Every discovered node. Select a row to inspect its measured history.', fleet.health, fleet.reason || snapshot.error, [
      ['Membership', `${number(fleet.discovered)} discovered · ${number(fleet.active_nodes)} active · ${number(fleet.idle)} idle`],
      ['Orphaned', number(fleet.orphaned)],
      ['Snapshot', `${stamp(snapshot.at)} local`]
    ]));
    const capacity = element('div', 'metric-line');
    append(capacity,
      metric('Error rate', rate(fleet.err_rate, 'err'), 'Fleet failures'),
      metric('Active requests', number(fleet.active), 'In flight now'),
      metric('Connections', number(fleet.conns), 'Open client connections'),
      metric('Unreachable / stale', valid(fleet.unreachable) && valid(fleet.stale) ? `${number(fleet.unreachable)} / ${number(fleet.stale)}` : 'Unavailable', 'Lost capacity'));
    content.append(capacity);
    content.append(fleetAction(fleet, nodes));
    content.append(clusterHealth(fleet, nodes));
    content.append(fleetGraph(fleet, nodes));
    content.append(healthLegend());
    const distribution = loadBar(fleet, nodes);
    if (distribution) content.append(distribution);
    const capacitySection = fleetCapacity(fleet, nodes);
    if (capacitySection) content.append(capacitySection);
    const trends = section('Fleet history', `${windowMinutes} min window · ${sampleWord} points only`);
    const graph = element('div', 'chart-grid');
    append(graph,
      chart('Request throughput', fleet.history, [{ key: 'req_rate', label: 'Requests/s' }], 'req/s', value => rate(value, 'req')),
      chart('Token throughput', fleet.history, [{ key: 'tok_rate', label: 'Tokens/s' }], 'tok/s', value => rate(value, 'tok')),
      chart('Tail latency', fleet.history, [{ key: 'p95_us', label: 'Fleet p95' }], 'µs', latency));
    if (historyHas(fleet.history, 'headroom_pct')) {
      graph.append(chart('CPU-budget headroom', fleet.history, [{ key: 'headroom_pct', label: 'Headroom' }], '%', percentage));
    }
    if (historyHas(fleet.history, 'imbalance_ratio')) {
      graph.append(chart('Request-share skew', fleet.history, [{ key: 'imbalance_ratio', label: 'Imbalance ratio' }], '×', value => `${ratio(value)}×`));
    }
    if (historyHas(fleet.history, 'err_rate')) {
      graph.append(chart('Fleet errors', fleet.history, [{ key: 'err_rate', label: 'Errors/s' }], 'err/s', value => rate(value, 'err')));
    }
    if (historyHas(fleet.history, 'active')) {
      graph.append(chart('In-flight requests', fleet.history, [{ key: 'active', label: 'In flight' }], 'requests', value => number(value)));
    }
    if (historyHas(fleet.history, 'admission_waiters')) {
      graph.append(chart('Admission waiters', fleet.history, [{ key: 'admission_waiters', label: 'Waiters' }], 'waiters', value => number(value)));
    }
    if (historyHas(fleet.history, 'sessions_busy') || historyHas(fleet.history, 'sessions_total')) {
      graph.append(chart('Sessions', fleet.history, [{ key: 'sessions_busy', label: 'Busy' }, { key: 'sessions_total', label: 'Total' }], 'sessions', value => number(value)));
    }
    trends.append(graph);
    const share = shareHistory(fleet, nodes);
    if (share) trends.append(share);
    content.append(trends);
    const membership = section('Fleet membership', `${nodes.length} ${nodes.length === 1 ? 'node' : 'nodes'} · discovery order`);
    membership.id = 'fleet-membership';
    if (!nodes.length) membership.append(warning('No nodes discovered yet. Check configured targets and DNS; discovery continues automatically.'));
    else {
      const table = element('div', 'table fleet-table');
      const header = element('div', 'table-head');
      ['NODE / ADDRESS', 'REACHABILITY', 'REQUESTS', 'SHARE', 'P95', 'CPU', 'CACHE HIT', 'ERRORS', 'LAST SAMPLE'].forEach(text => header.append(element('span', '', text)));
      table.append(header);
      const total = fleet.req_rate;
      nodes.forEach(node => {
        const state = node.state || 'starting';
        const name = node.name || node.address || 'Unnamed node';
        const signals = Array.isArray(node.signals) ? node.signals.filter(Boolean) : [];
        const isFirst = fleet.first_node && (node.id === fleet.first_node.id || node.name === fleet.first_node.name);
        const row = element('button', 'node-row');
        row.type = 'button';
        row.dataset.focusKey = `node-${node.id}`;
        row.setAttribute('aria-label', [
          `Open ${name}.`,
          `State ${state.replaceAll('_', ' ')}.`,
          `Requests ${rate(node.point?.req_rate, 'req')}.`,
          `p95 ${latency(node.p95_us)}.`,
          isFirst ? 'First node to inspect.' : null,
          node.reason && node.reason !== 'Connected' ? `Reason ${node.reason}.` : null,
          signals.length ? `Signals ${signals.join(', ')}.` : null
        ].filter(Boolean).join(' '));
        const identity = element('span');
        append(identity, element('span', 'row-name', name));
        if (isFirst) identity.append(element('span', 'row-first', 'Inspect first'));
        identity.append(element('span', 'row-sub', `${node.address || 'Address unavailable'}${node.orphaned ? ' · orphaned' : ''}`));
        if (node.reason && node.reason !== 'Connected') identity.append(element('span', 'row-sub', `Reason: ${node.reason}`));
        if (signals.length) identity.append(element('span', 'row-sub', `Signals: ${signals.join(' · ')}`));
        const reach = element('span', 'row-value');
        const pill = element('span', 'pill', state.replaceAll('_', ' '));
        pill.dataset.tone = stateTone(state);
        append(reach, element('span', 'cell-label', 'Reachability'), badge(node.health), pill);
        append(row, identity, reach,
          rowCell('Requests', rate(node.point?.req_rate, 'req'), 'row-value'),
          rowCell(`Share of ${sampleWord} requests`, valid(total) && total > 0 && ['connected', 'idle'].includes(node.state) && valid(node.point?.req_rate) ? percent(node.point.req_rate / total) : 'Unavailable', 'row-value'),
          rowCell('p95 latency', latency(node.p95_us), 'row-value'),
          rowCell('CPU usage', percentage(node.point?.cpu_pct), 'row-value'),
          rowCell('Cache hit ratio', percentage(node.point?.cache_hit_rate), 'row-value'),
          rowCell('Error rate', rate(node.point?.err_rate, 'err'), 'row-value'),
          rowCell('Last sample', node.last_ok ? `${stamp(node.last_ok)} · ${timeAgo(node.last_ok)}` : 'No successful sample', 'row-value'));
        row.addEventListener('click', () => { userNavigated = true; view = 'node'; nodeID = node.id; modelName = null; render(true); });
        table.append(row);
      });
      membership.append(table);
    }
    content.append(membership);
    return content;
  }
  function modelView(model) {
    const detail = element('section', 'model-detail');
    const head = element('div', 'section-head');
    append(head, element('h2', '', model.name || 'Unnamed model'), element('p', 'meta', [model.status, valid(model.dim) ? `${number(model.dim)} dimensions` : null, model.pooling, model.quantization].filter(Boolean).join(' · ') || 'Identity unavailable'));
    detail.append(head);
    const metrics = element('div', 'metric-line');
    append(metrics, metric('Requests/s', rate(model.point?.req_rate, 'req'), 'Model throughput'), metric('Tokens/s', rate(model.point?.tok_rate, 'tok'), 'Model throughput'), metric('Lifetime average latency', latency(model.point?.avg_latency_us), 'All completed requests'), metric('Error rate', rate(model.point?.err_rate, 'err'), `${demo ? 'Simulated' : 'Measured'} model errors`));
    detail.append(metrics);
    const plots = element('div', 'chart-grid');
    append(plots,
      chart('Model requests', model.history, [{ key: 'req_rate', label: 'Requests/s' }], 'req/s', value => rate(value, 'req')),
      chart('Model tokens', model.history, [{ key: 'tok_rate', label: 'Tokens/s' }], 'tok/s', value => rate(value, 'tok')),
      chart('Lifetime average request latency', model.history, [{ key: 'avg_latency_us', label: 'Lifetime mean latency' }], 'µs', latency),
      chart('Cache hit ratio', model.history, [{ key: 'cache_hit_rate', label: 'Cache hit' }], '%', percentage));
    detail.append(plots);
    const blocks = element('div', 'detail-grid');
    const diagnostics = model.diagnostics || {};
    const latencyFacts = [
      ['p50 / p95 / p99', `${latency(model.p50_us)} / ${latency(model.p95_us)} / ${latency(model.p99_us)}`],
      ['Cumulative dispatch wait', latency(model.point?.dispatch_wait_us)], ['Cumulative admission wait', latency(model.point?.admission_wait_us)], ['Cumulative inference run', latency(model.point?.run_us)], ['Lifetime runs', number(model.point?.runs)],
      ['Busy / total sessions', `${number(model.point?.sessions_busy)} / ${number(model.point?.sessions_total)}`]
    ];
    if (valid(diagnostics.dispatch_wait_mean_us)) latencyFacts.push(['Mean dispatch wait / run', latency(diagnostics.dispatch_wait_mean_us)]);
    if (valid(diagnostics.admission_wait_mean_us)) latencyFacts.push(['Mean admission wait / run', latency(diagnostics.admission_wait_mean_us)]);
    if (valid(diagnostics.run_mean_us)) latencyFacts.push(['Mean inference / run', latency(diagnostics.run_mean_us)]);
    const latencyBlock = element('div', 'detail-block');
    append(latencyBlock, element('h2', '', 'Latency and scheduling'), facts(latencyFacts));
    const cacheFacts = [
      ['Cache hit ratio', percentage(model.point?.cache_hit_rate)], ['Attribution', model.point?.stale === true ? 'Stale measurement' : model.point?.stale === false ? 'Current measurement' : 'Unavailable'],
      ['Latest point', model.point?.at ? `${stamp(model.point.at)} local` : 'Unavailable']
    ];
    if (valid(diagnostics.cache_entries)) cacheFacts.push(['Cache entries', number(diagnostics.cache_entries)]);
    if (valid(diagnostics.cache_bytes)) cacheFacts.push(['Cache memory', bytes(diagnostics.cache_bytes)]);
    if (valid(diagnostics.cache_max_bytes)) cacheFacts.push(['Cache maximum', bytes(diagnostics.cache_max_bytes)]);
    const cacheBlock = element('div', 'detail-block');
    append(cacheBlock, element('h2', '', 'Cache and freshness'), facts(cacheFacts));
    if (model.advice) cacheBlock.append(advice(model.advice));
    append(blocks, latencyBlock, cacheBlock);
    detail.append(blocks);
    return detail;
  }
  function advice(text) {
    const block = element('div', 'advice');
    append(block, element('span', 'advice__label', 'Suggested action'), element('p', 'advice__text', String(text)));
    return block;
  }
  const EVENTS_SHOWN = 8;
  function eventView(recent) {
    const shown = recent.slice(0, EVENTS_SHOWN);
    const meta = `${shown.length < recent.length ? `Newest ${shown.length} of ${number(recent.length)}` : `Newest ${shown.length}`} · ${windowMinutes} min window · no payloads`;
    const list = section('Completed requests', meta);
    list.id = 'completed-requests';
    list.classList.add('events');
    if (!shown.length) { list.append(warning('No completed requests in this window.')); return list; }
    const table = element('div', 'table');
    const header = element('div', 'table-head');
    ['TIME', 'LATENCY', 'MODEL', 'RESULT'].forEach(label => header.append(element('span', '', label)));
    table.append(header);
    shown.forEach(event => {
      const details = element('details');
      details.dataset.eventKey = String(event.at_us);
      const summary = element('summary');
      summary.dataset.focusKey = `event-${event.at_us}`;
      summary.setAttribute('aria-label', `${stamp(event.at_us / 1000)}. ${latency(event.latency_us)}. ${event.model || 'Unattributed model'}. ${event.error ? 'Error' : 'Completed'}. Expand for phase details.`);
      const result = element('span', event.error ? 'pill' : '', event.error ? 'Error' : 'Completed');
      if (event.error) result.dataset.tone = 'hot';
      append(summary, element('span', 'event-time', stamp(event.at_us / 1000)), element('span', '', latency(event.latency_us)), element('span', 'event-model', event.model || 'Unattributed model'), result);
      const body = element('div', 'event-facts');
      const factsList = [
        ['Cache path', valid(event.cached_texts) ? event.cached_texts > 0 ? `${number(event.cached_texts)} cached texts` : 'No cached texts' : 'Unavailable'],
        ['Text count', valid(event.texts) ? `${number(event.texts)} texts` : 'Unavailable'],
        ['Attribution', event.attributed === true ? 'Measured' : 'Unavailable'],
        ['Dispatch', event.attributed === true ? latency(event.dispatch_us) : 'Unavailable'],
        ['Admission', event.attributed === true ? latency(event.admit_us) : 'Unavailable']
      ];
      if (valid(event.preprocess_us)) factsList.push(['Preprocess', latency(event.preprocess_us)]);
      factsList.push(['Run', event.attributed === true ? latency(event.run_us) : 'Unavailable']);
      body.append(facts(factsList));
      append(details, summary, body);
      table.append(details);
    });
    list.append(table);
    return list;
  }
  function nodeView(node) {
    const content = document.createDocumentFragment();
    const point = node.point || {};
    const fleet = snapshot.fleet || {};
    const nodes = Array.isArray(snapshot.nodes) ? snapshot.nodes : [];
    const recent = recentEvents(node.events);
    content.append(nodeContext(node, fleet, nodes.length > 1));
    content.append(hero([
      metric('Requests/s', rate(point.req_rate, 'req'), 'Node total'),
      metric('Tokens/s', rate(point.tok_rate, 'tok'), 'Node total'),
      metric('Error rate', rate(point.err_rate, 'err'), `${demo ? 'Simulated' : 'Measured'} failures`),
      metric('Active requests', number(point.active), 'In flight now')
    ], node.history));
    content.append(titleBand(node.name || node.address || 'Unnamed node', `${node.address || 'Address unavailable'} · ${node.orphaned ? 'orphaned peer · ' : ''}${(node.state || 'starting').replaceAll('_', ' ')}`, node.health, node.reason, [
      ['Last success', node.last_ok ? `${stamp(node.last_ok)} local · ${timeAgo(node.last_ok)}` : 'No successful sample'],
      ['Sample', point.at ? `${stamp(point.at)} local` : `No ${sampleWord} point`]
    ]));
    const secondary = element('div', 'metric-line');
    append(secondary,
      metric('CPU usage', percentage(point.cpu_pct), 'Average per core'),
      metric('Memory', memory(point.mem_mb), 'Resident memory'),
      metric('Connections', number(point.conns), 'Open client connections'),
      metric('Uptime', valid(point.uptime_secs) ? `${number(point.uptime_secs / 60)} min` : 'Unavailable', 'Since process start'));
    content.append(secondary);
    content.append(nodeAction(node));
    content.append(pressureSection(node));
    content.append(tailSection(node, recent));
    content.append(pathSection(node));
    const comparison = comparisonSection(node, fleet, nodes);
    if (comparison) content.append(comparison);
    const traffic = section('Traffic history', `${windowMinutes} min window · ${sampleWord} points only`);
    const charts = element('div', 'chart-grid');
    append(charts,
      chart('Requests', node.history, [{ key: 'req_rate', label: 'Requests/s' }], 'req/s', value => rate(value, 'req')),
      chart('Tokens', node.history, [{ key: 'tok_rate', label: 'Tokens/s' }], 'tok/s', value => rate(value, 'tok')),
      chart('Memory', node.history, [{ key: 'mem_mb', label: 'Memory MB' }], 'MB', memory),
      chart('CPU usage', node.history, [{ key: 'cpu_pct', label: 'CPU %' }], '%', percentage),
      chart('Cache hit ratio', node.history, [{ key: 'cache_hit_rate', label: 'Cache hit' }], '%', percentage),
      chart('Connections', node.history, [{ key: 'conns', label: 'Connections' }], 'count', value => number(value)),
      chart('Active requests', node.history, [{ key: 'active', label: 'In flight' }], 'requests', value => number(value)),
      chart('Errors', node.history, [{ key: 'err_rate', label: 'Errors/s' }], 'err/s', value => rate(value, 'err')));
    const sessions = sessionsHistory(node);
    if (sessions.length) charts.append(chart('Sessions', sessions, [{ key: 'sessions_busy', label: 'Busy' }, { key: 'sessions_total', label: 'Total' }], 'sessions', value => number(value)));
    traffic.append(charts);
    content.append(traffic);
    const signalsBlock = element('section', 'detail-grid');
    signalsBlock.setAttribute('aria-label', 'Node signals');
    const nodeDiagnostics = node.diagnostics || {};
    const cacheFacts = [
      ['Cache hits', rate(point.cache_hit_ps, 'hits')],
      ['Cache misses', rate(point.cache_miss_ps, 'misses')],
      ['Cache evictions', rate(point.cache_evict_ps, 'evictions')]
    ];
    if (valid(nodeDiagnostics.cache_bytes)) cacheFacts.push(['Cache occupancy', bytes(nodeDiagnostics.cache_bytes)]);
    if (valid(nodeDiagnostics.cache_restore_limit_bytes) && nodeDiagnostics.cache_restore_limit_bytes > 0) {
      cacheFacts.push(['Restore limit', bytes(nodeDiagnostics.cache_restore_limit_bytes)]);
      if (valid(nodeDiagnostics.cache_restore_headroom_bytes)) cacheFacts.push(['Restore headroom', bytes(nodeDiagnostics.cache_restore_headroom_bytes)]);
      if (valid(nodeDiagnostics.cache_restore_skipped)) cacheFacts.push(['Restore skipped', number(nodeDiagnostics.cache_restore_skipped)]);
    }
    const service = element('div', 'detail-block');
    append(service, element('h2', '', 'Cache traffic'), facts(cacheFacts));
    const truncation = [];
    if (valid(nodeDiagnostics.truncated_texts) && nodeDiagnostics.truncated_texts > 0) truncation.push(['Dropped texts', number(nodeDiagnostics.truncated_texts)]);
    if (valid(nodeDiagnostics.truncated_pairs) && nodeDiagnostics.truncated_pairs > 0) truncation.push(['Dropped pairs', number(nodeDiagnostics.truncated_pairs)]);
    if (valid(nodeDiagnostics.truncated_images) && nodeDiagnostics.truncated_images > 0) truncation.push(['Dropped images', number(nodeDiagnostics.truncated_images)]);
    if (valid(nodeDiagnostics.truncated_window) && nodeDiagnostics.truncated_window > 0) truncation.push(['Dropped this window', number(nodeDiagnostics.truncated_window)]);
    if (truncation.length) {
      service.append(element('h3', '', 'Dropped inputs'), facts(truncation));
      if (nodeDiagnostics.truncated_window > 0) service.append(warning(`${number(nodeDiagnostics.truncated_window)} inputs were dropped by the per-command limit in this window.`));
    }
    const computeFacts = [
      ['CPU token budget', point.cpu_plan_known === true ? number(point.cpu_budget) : 'Unavailable'],
      ['Active CPU tokens', point.cpu_plan_known === true ? number(point.cpu_active_tokens) : 'Unavailable']
    ];
    if (valid(node.headroom_pct)) computeFacts.push(['CPU-budget headroom', percentage(node.headroom_pct)]);
    const compute = element('div', 'detail-block');
    append(compute, element('h2', '', 'Compute budget'), facts(computeFacts));
    append(signalsBlock, service, compute);
    const gateBlock = diagnosticsSection(node);
    if (gateBlock) signalsBlock.append(gateBlock);
    content.append(signalsBlock);
    const models = Array.isArray(node.models) ? node.models : [];
    const modelSection = section('Loaded models', `${models.length} ${models.length === 1 ? 'model' : 'models'}`);
    modelSection.id = 'loaded-models';
    if (!models.length) modelSection.append(warning('No models reported by this node.'));
    else {
      const table = element('div', 'table');
      const header = element('div', 'table-head');
      ['MODEL / STATUS', 'REQUESTS', 'LIFETIME AVG', 'ERRORS', 'SESSIONS'].forEach(label => header.append(element('span', '', label)));
      table.append(header);
      models.forEach(model => {
        const row = element('button', 'model-row');
        row.type = 'button';
        row.dataset.focusKey = `model-${model.name}`;
        row.setAttribute('aria-pressed', String(model.name === modelName));
        row.setAttribute('aria-label', `Open model ${model.name || 'unnamed'}. ${rate(model.point?.req_rate, 'req')}. Lifetime average latency ${latency(model.point?.avg_latency_us)}.`);
        const identity = element('span');
        append(identity, element('span', 'row-name', model.name || 'Unnamed model'), element('span', 'row-sub', model.status || 'Status unavailable'));
        append(row, identity, rowCell('Requests', rate(model.point?.req_rate, 'req'), 'row-value'), rowCell('Lifetime average latency', latency(model.point?.avg_latency_us), 'row-value'), rowCell('Errors', rate(model.point?.err_rate, 'err'), 'row-value'), rowCell('Sessions busy / total', `${number(model.point?.sessions_busy)} / ${number(model.point?.sessions_total)}`, 'row-value'));
        row.addEventListener('click', () => { modelName = model.name === modelName ? null : model.name; render(false); });
        table.append(row);
      });
      modelSection.append(table);
      const selected = models.find(model => model.name === modelName);
      if (selected) modelSection.append(modelView(selected));
    }
    content.append(modelSection, eventView(recent));
    return content;
  }
  function render(moveFocus = false) {
    if (!snapshot) return;
    const focused = document.activeElement?.dataset?.focusKey;
    const expanded = new Set([...main.querySelectorAll('details[open]')].map(item => item.dataset.eventKey));
    const nodes = Array.isArray(snapshot.nodes) ? snapshot.nodes : [];
    if (!userNavigated && nodes.length > 1) view = 'fleet';
    else if (nodes.length === 1 && view !== 'node') view = 'node';
    if (view === 'node' && !nodes.some(node => node.id === nodeID)) {
      nodeID = nodes[0]?.id ?? null;
      modelName = null;
    }
    document.body.dataset.view = view === 'node' ? 'node' : view === 'fleet' ? 'fleet' : 'none';
    document.body.dataset.cluster = nodes.length > 1 ? 'true' : 'false';
    const selectedNode = view === 'node' ? nodes.find(node => node.id === nodeID) : null;
    const baseTitle = demoMode ? 'sidekick · cluster demo' : 'sidekick';
    const nodeLabel = selectedNode ? selectedNode.name || selectedNode.address : null;
    document.title = nodeLabel ? `${baseTitle} · node ${nodeLabel}` : baseTitle;
    renderNavigation(nodes);
    let content;
    if (!nodes.length) {
      content = element('section', 'waiting');
      append(content, element('h1', '', 'Waiting for nodes.'), element('p', '', snapshot.error || 'No nodes discovered yet. The monitor keeps resolving configured targets.'));
    } else if (view === 'fleet') content = fleetView(snapshot.fleet || {}, nodes);
    else content = nodeView(nodes.find(node => node.id === nodeID) || nodes[0]);
    const banner = element('p', 'inline-status');
    banner.id = 'freshness';
    main.replaceChildren(banner, content);
    main.querySelectorAll('details').forEach(item => { if (expanded.has(item.dataset.eventKey)) item.open = true; });
    updateConnection();
    if (moveFocus) { main.focus(); window.scrollTo(0, 0); }
    else if (focused) {
      const target = [...navigation.querySelectorAll('[data-focus-key]'), ...main.querySelectorAll('[data-focus-key]')].find(item => item.dataset.focusKey === focused);
      if (target) target.focus({ preventScroll: true });
    }
  }
  function updateConnection() {
    if (demoMode) {
      const text = demo ? demoCopy.status || 'Demo · simulated measurements' : 'Demo generator unavailable';
      if (text !== lastStatus) {
        const ageText = element('span', 'age');
        ageText.setAttribute('aria-hidden', 'true');
        connection.replaceChildren(document.createTextNode(text), ageText);
        connection.dataset.state = demo ? 'demo' : 'error';
        lastStatus = text;
      }
      const age = connection.querySelector('.age');
      if (age) age.textContent = snapshot?.at ? `· simulated ${timeAgo(snapshot.at)}` : '';
      const demoBanner = document.getElementById('freshness');
      if (demoBanner) {
        demoBanner.textContent = demoCopy.freshness || 'Simulated demo · every number is generated in the browser · no node is contacted.';
        demoBanner.hidden = false;
      }
      return;
    }
    const sampleAt = Date.parse(snapshot?.at);
    const old = lastReceived && Date.now() - lastReceived > 5000;
    const sourceOld = Number.isFinite(sampleAt) && Date.now() - sampleAt > 5000;
    let state = !snapshot ? fetchError ? 'error' : 'connecting' : streamError || old || sourceOld ? 'stale' : lastReceived ? 'live' : 'connecting';
    const text = state === 'live' ? 'Live measurements' : state === 'stale' ? streamError ? 'Stream interrupted · reconnecting' : 'Sampling paused · waiting for data' : state === 'error' ? 'Snapshot unavailable · reconnecting' : 'Connecting live stream';
    if (text !== lastStatus) {
      const ageText = element('span', 'age');
      ageText.setAttribute('aria-hidden', 'true');
      connection.replaceChildren(document.createTextNode(text), ageText);
      connection.dataset.state = state;
      lastStatus = text;
    }
    const age = connection.querySelector('.age');
    if (age) age.textContent = snapshot?.at ? `· last snapshot ${timeAgo(snapshot.at)}` : '';
    const banner = document.getElementById('freshness');
    if (banner) {
      banner.textContent = state === 'live' ? `Latest complete snapshot · ${stamp(snapshot.at)} local · updates continue automatically.` :
        state === 'stale' ? `Previous measurements only · last snapshot ${stamp(snapshot.at)} local. Reconnecting.` :
          `Last available snapshot · ${stamp(snapshot.at)} local. Waiting for the live stream.`;
      const nodes = Array.isArray(snapshot.nodes) ? snapshot.nodes : [];
      const selected = view === 'node' ? nodes.find(node => node.id === nodeID) : null;
      const impaired = selected ? !['connected', 'idle'].includes(selected.state) : nodes.some(node => !['connected', 'idle'].includes(node.state));
      if (impaired) banner.textContent += selected ? ` Node state: ${selected.state || 'starting'}; last-known values may be historical.` : ' Some nodes are not currently connected; inspect their rows for last successful samples.';
      if (snapshot.error) banner.textContent += ` Discovery: ${snapshot.error}`;
      banner.hidden = state === 'live' && !snapshot.error && !impaired;
    }
  }
  let scrollAt = 0;
  let pendingRender = false;
  // The whole view is rebuilt per frame; a rebuild landing mid-gesture drops
  // frames on a PiP surface, so hold it until scrolling goes quiet.
  window.addEventListener('scroll', () => { scrollAt = performance.now(); }, { passive: true });
  function receive(data, live) {
    if (!data || typeof data !== 'object' || !Array.isArray(data.nodes)) return;
    snapshot = data;
    if (live) { lastReceived = Date.now(); streamError = false; }
    fetchError = false;
    if (performance.now() - scrollAt < 250) { pendingRender = true; return; }
    render();
  }
  rangeButtons.forEach(button => button.addEventListener('click', () => {
    windowMinutes = Number(button.dataset.range);
    rangeButtons.forEach(option => option.setAttribute('aria-pressed', String(option === button)));
    render();
  }));
  if (demoMode) {
    if (demo) {
      demo.start(receive);
    } else {
      main.replaceChildren(append(element('section', 'waiting'), element('h1', '', 'The demo generator did not load.'), element('p', '', 'This page simulates a fleet in the browser. Reload to try again.')));
      updateConnection();
    }
  } else {
    fetch('api/snapshot', { headers: { Accept: 'application/json' } })
      .then(response => { if (!response.ok) throw Error('Snapshot unavailable'); return response.json(); })
      .then(data => { if (!snapshot || Date.parse(data.at) >= Date.parse(snapshot.at)) receive(data, false); })
      .catch(() => { fetchError = true; if (!snapshot) main.replaceChildren(append(element('section', 'waiting'), element('h1', '', 'Cannot reach the monitor.'), element('p', '', 'The first snapshot is unavailable. Keep this page open; the live stream will reconnect automatically.'))); updateConnection(); });
    if (typeof EventSource === 'undefined') {
      streamError = true;
      updateConnection();
    } else {
      const source = new EventSource('api/stream');
      source.onmessage = event => {
        try { receive(JSON.parse(event.data), true); }
        catch (_) { streamError = true; updateConnection(); }
      };
      source.onerror = () => { streamError = true; updateConnection(); };
    }
  }
  setInterval(() => {
    updateConnection();
    if (pendingRender && performance.now() - scrollAt > 250) { pendingRender = false; render(); }
  }, 1000);
})();
