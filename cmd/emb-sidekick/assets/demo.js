// Synthetic demo data for /demo.html. Mirrors the snapshot shape in
// snapshot.go; nothing here touches the network, a node, or the live page.
// Fixed seeds keep two loads identical at the same tick.
(() => {
  'use strict';

  const NODE_COUNT = 12;
  const WINDOW = 300;
  const HOT = 8;
  const FLEET_REQ = 64800;
  const MODELS = [
    { name: 'minilm', dim: 384, share: 0.68, latency: 9200, cache: 80 },
    { name: 'bge', dim: 384, share: 0.32, latency: 12400, cache: 74 }
  ];
  const WEIGHTS = [1.0, 0.97, 1.02, 0.99, 1.04, 0.96, 1.01, 0.98, 1.24, 0.95, 1.0, 1.03];

  function mulberry32(seed) {
    let a = seed >>> 0;
    return () => {
      a = (a + 0x6D2B79F5) >>> 0;
      let t = Math.imul(a ^ (a >>> 15), 1 | a);
      t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t;
      return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
    };
  }
  const clamp = (value, low, high) => Math.min(high, Math.max(low, value));
  const iso = ms => new Date(ms).toISOString();
  const round = (value, digits = 1) => {
    const factor = 10 ** digits;
    return Math.round(value * factor) / factor;
  };

  const baseNow = Date.now();
  const weightSum = WEIGHTS.reduce((sum, weight) => sum + weight, 0);
  const historyRand = mulberry32(0x51de);

  const nodes = WEIGHTS.map((weight, index) => {
    const address = `10.0.20.${11 + index}:6379`;
    const bound = index === HOT || index === 3 || index === 10;
    return {
      index,
      id: address,
      address,
      base: FLEET_REQ * weight / weightSum,
      tokPerReq: 3 + (index % 3) * 0.05,
      errBase: index === HOT ? 1.2 : 0.15,
      phase: historyRand() * Math.PI * 2,
      cpuBase: index === HOT ? 94 : bound ? 86 : 58 + historyRand() * 12,
      cacheBase: index === HOT ? 71 : 76 + historyRand() * 5,
      memBase: index === HOT ? 2410 : 1800 + historyRand() * 380,
      connsBase: 190 + historyRand() * 50,
      activeBase: 88 + historyRand() * 28,
      uptimeBase: 6 * 86400 + Math.floor(historyRand() * 30 * 86400),
      p95: index === HOT ? 47000 : 21000 + historyRand() * 7000,
      headroom: index === HOT ? 6 : bound ? 11 : 21 + historyRand() * 10,
      waiters: index === HOT ? 18 : Math.floor(historyRand() * 4),
      timeouts: index === HOT ? 1400 : bound ? 180 + Math.floor(historyRand() * 220) : 0,
      history: [],
      models: MODELS.map(model => ({
        ...model,
        history: [],
        runs: 0,
        cacheEntries: Math.floor(gradual(index, model) * 2100)
      }))
    };
  });

  function gradual(index, model) {
    return 0.8 + model.share * 0.3 + (index % 4) * 0.02;
  }

  function pointFor(node, second, timestamp, rand) {
    const wave = 1 + 0.045 * Math.sin((second + node.phase * 10) / 47) + 0.02 * (rand() * 2 - 1);
    const req = node.base * wave;
    const tok = req * node.tokPerReq * (1 + 0.02 * (rand() * 2 - 1));
    const hit = clamp(node.cacheBase + 1.2 * Math.sin(second / 83 + node.phase) + 0.4 * (rand() * 2 - 1), 40, 96);
    const miss = req * (1 - hit / 100);
    return {
      at: iso(timestamp),
      req_rate: round(req),
      tok_rate: round(tok),
      err_rate: round(node.errBase * (0.7 + 0.6 * rand())),
      active: Math.round(node.activeBase + 12 * Math.sin(second / 31 + node.phase)),
      conns: Math.round(node.connsBase + 14 * Math.sin(second / 53 + node.phase)),
      mem_mb: Math.round(node.memBase + 18 * Math.sin(second / 97 + node.phase)),
      cpu_pct: round(clamp(node.cpuBase + 4 * Math.sin(second / 61 + node.phase) + 1.5 * (rand() * 2 - 1), 20, 99)),
      cache_hit_rate: round(hit),
      cache_hit_ps: round(req * hit / 100),
      cache_miss_ps: round(miss),
      cache_evict_ps: round(miss * 0.02),
      uptime_secs: node.uptimeBase + second,
      cpu_budget: 8,
      cpu_active_tokens: node.index === HOT ? 8 : 6,
      cpu_plan_known: true
    };
  }

  function modelPointFor(node, model, second, timestamp, rand, reqRate, tokRate) {
    const share = model.share * (1 + 0.02 * Math.sin(second / 67 + node.phase));
    const req = reqRate * share;
    const tok = tokRate * share;
    const runs = Math.round((WINDOW + second) * req);
    return {
      at: iso(timestamp),
      req_rate: round(req),
      tok_rate: round(tok),
      err_rate: round(node.errBase * model.share * 0.4 * rand()),
      avg_latency_us: Math.round(model.latency * (0.92 + 0.08 * Math.sin(second / 71 + node.phase) + 0.03 * (rand() * 2 - 1))),
      cache_hit_rate: round(clamp(model.cache + 1.5 * Math.sin(second / 89 + node.phase), 40, 97)),
      runs,
      dispatch_wait_us: runs * 780,
      admission_wait_us: runs * 310,
      run_us: runs * model.latency,
      sessions_busy: Math.round((model.name === 'minilm' ? 9 : 5) + 2 * Math.sin(second / 43 + node.phase)),
      sessions_total: model.name === 'minilm' ? 14 : 8
    };
  }

  // Seed the retained window once; ticks append and drop one second.
  nodes.forEach(node => {
    for (let second = 0; second < WINDOW; second += 1) {
      const timestamp = baseNow - (WINDOW - 1 - second) * 1000;
      const point = pointFor(node, second, timestamp, historyRand);
      node.history.push(point);
      node.models.forEach(model => model.history.push(modelPointFor(node, model, second, timestamp, historyRand, point.req_rate, point.tok_rate)));
    }
  });

  function build(tick) {
    const now = baseNow + tick * 1000;
    const rand = mulberry32(0x7777 + tick);
    const eventRand = mulberry32(0xe4e4 + tick);
    const snapshot = { at: iso(now), fleet: {}, nodes: [], error: '' };

    nodes.forEach(node => {
      if (tick > 0) {
        const point = pointFor(node, WINDOW + tick - 1, now, rand);
        node.history.push(point);
        node.history.shift();
        node.models.forEach(model => {
          model.history.push(modelPointFor(node, model, WINDOW + tick - 1, now, rand, point.req_rate, point.tok_rate));
          model.history.shift();
        });
      }
      const point = node.history[node.history.length - 1];
      const models = node.models.map(model => {
        const sample = model.history[model.history.length - 1];
        model.runs = sample.runs;
        return {
          name: model.name,
          status: 'loaded',
          dim: model.dim,
          pooling: 'mean',
          quantization: 'int8',
          point: sample,
          history: model.history,
          p50_us: Math.round(model.latency * 0.42),
          p95_us: Math.round(model.latency * 1.9),
          p99_us: Math.round(model.latency * 3.4),
          diagnostics: {
            cache_entries: model.cacheEntries,
            cache_bytes: Math.round(model.cacheEntries * 384 * 4 * 1.4),
            cache_max_bytes: 1879048192,
            cached_reqs: Math.round(model.runs * 0.78),
            cache_misses: Math.round(model.runs * 0.22),
            cache_evictions: Math.round(model.runs * 0.004),
            runs: model.runs,
            dispatch_wait_mean_us: 780,
            admission_wait_mean_us: node.index === HOT ? 1900 : 310,
            run_mean_us: model.latency
          },
          advice: ''
        };
      });
      const events = [];
      for (let event = 0; event < 128; event += 1) {
        const model = eventRand() < MODELS[0].share ? MODELS[0] : MODELS[1];
        const offset = Math.floor(eventRand() * WINDOW * 1000);
        const error = eventRand() < (node.index === HOT ? 0.03 : 0.004);
        const texts = 1 + Math.floor(eventRand() * 3);
        events.push({
          at_us: (now - offset) * 1000,
          model: model.name,
          texts,
          latency_us: Math.round(node.p95 * (0.4 + eventRand() * 1.3) * (error ? 2 : 1)),
          error,
          cached_texts: eventRand() < 0.78 ? texts : 0,
          attributed: false
        });
      }
      const address = node.address;
      const advice = node.index === HOT
        ? `Raise cpu_budget on ${address}: 96% of its CPU budget is held and ${node.timeouts.toLocaleString('en-US')} runs waited past the queue bound in this window.`
        : '';
      snapshot.nodes.push({
        id: address,
        name: address,
        address,
        phase: node.phase,
        state: 'connected',
        health: 'healthy',
        reason: 'Connected',
        orphaned: false,
        last_ok: iso(now),
        point,
        history: node.history,
        models,
        events,
        diagnostics: {
          cpu_budget_enabled: true,
          cpu_peak_tokens: 8,
          cpu_allowance: 3.5,
          cpu_allowance_src: 'cgroup',
          cpu_admission_wait_us: (240 + node.timeouts) * 1800,
          cpu_admission_waiters: node.waiters,
          cpu_admission_timeouts: node.timeouts,
          cpu_throttle_periods: 0,
          cpu_throttled_periods: 0,
          cpu_throttle_us: 0,
          cpu_steal_us: 0,
          cache_bytes: Math.round(node.memBase * 0.42 * 1048576),
          cache_restore_limit_bytes: 2147483648,
          cache_restore_headroom_bytes: Math.round(268435456 + node.index * 1048576),
          cache_restore_skipped: 0,
          truncated_texts: 0,
          truncated_pairs: 0,
          truncated_images: 0,
          truncated_window: 0,
          cached_pct: point.cache_hit_rate,
          cached_requests: Math.round(point.req_rate * WINDOW * 0.78),
          reran_requests: Math.round(point.req_rate * WINDOW * 0.22),
          attributed_requests: Math.round(point.req_rate * WINDOW),
          total_path_requests: Math.round(point.req_rate * WINDOW),
          uncached_p50_us: Math.round(node.p95 * 0.32),
          uncached_p95_us: Math.round(node.p95 * 1.05),
          uncached_p99_us: Math.round(node.p95 * 2.1),
          uncached_n: Math.round(point.req_rate * WINDOW * 0.22)
        },
        headroom_pct: round(node.headroom),
        signals: node.index === HOT ? ['Admission timeouts'] : [],
        p50_us: Math.round(node.p95 * 0.36),
        p95_us: Math.round(node.p95),
        p99_us: Math.round(node.p95 * 2.1),
        advice
      });
    });

    const totalReq = snapshot.nodes.reduce((sum, node) => sum + node.point.req_rate, 0);
    const totalTok = snapshot.nodes.reduce((sum, node) => sum + node.point.tok_rate, 0);
    const totalErr = snapshot.nodes.reduce((sum, node) => sum + node.point.err_rate, 0);
    const totalActive = snapshot.nodes.reduce((sum, node) => sum + node.point.active, 0);
    const totalConns = snapshot.nodes.reduce((sum, node) => sum + node.point.conns, 0);
    const totalWaiters = snapshot.nodes.reduce((sum, node) => sum + node.diagnostics.cpu_admission_waiters, 0);
    const totalTimeouts = snapshot.nodes.reduce((sum, node) => sum + node.diagnostics.cpu_admission_timeouts, 0);
    const totalSessionsBusy = snapshot.nodes.reduce((sum, node) => sum + node.models.reduce((sum2, model) => sum2 + model.point.sessions_busy, 0), 0);
    const totalSessions = snapshot.nodes.reduce((sum, node) => sum + node.models.reduce((sum2, model) => sum2 + model.point.sessions_total, 0), 0);
    const weightedP95 = snapshot.nodes.reduce((sum, node) => sum + node.point.req_rate * node.p95_us, 0) / totalReq;
    const hot = snapshot.nodes[HOT];
    const maxShare = hot.point.req_rate / totalReq;
    const history = [];
    for (let second = 0; second < WINDOW; second += 1) {
      const sample = snapshot.nodes.reduce((acc, node) => {
        const point = node.history[second];
        acc.req = (acc.req || 0) + point.req_rate;
        acc.tok = (acc.tok || 0) + point.tok_rate;
        acc.err = (acc.err || 0) + point.err_rate;
        acc.active = (acc.active || 0) + point.active;
        acc.headroom = (acc.headroom || 0) + point.req_rate * node.headroom_pct;
        acc.sessionsBusy = (acc.sessionsBusy || 0) + node.models.reduce((sum, model) => sum + model.history[second].sessions_busy, 0);
        acc.sessionsTotal = (acc.sessionsTotal || 0) + node.models.reduce((sum, model) => sum + model.history[second].sessions_total, 0);
        return acc;
      }, {});
      const hotSample = hot.history[second].req_rate;
      const secondReq = snapshot.nodes.reduce((sum, node) => sum + node.history[second].req_rate, 0);
      const secondP95 = snapshot.nodes.reduce((sum, node) => sum + node.history[second].req_rate * node.p95_us * (1 + 0.05 * Math.sin((second + node.phase * 20) / 53)), 0) / secondReq;
      history.push({
        at: snapshot.nodes[0].history[second].at,
        req_rate: round(sample.req),
        tok_rate: round(sample.tok),
        err_rate: round(sample.err),
        p95_us: Math.round(secondP95),
        active: Math.round(sample.active),
        headroom_pct: round(sample.headroom / sample.req),
        admission_waiters: totalWaiters,
        sessions_busy: Math.round(sample.sessionsBusy),
        sessions_total: Math.round(sample.sessionsTotal),
        imbalance_ratio: round((hotSample / sample.req) / (1 / NODE_COUNT), 2)
      });
    }

    snapshot.fleet = {
      health: 'healthy',
      reason: 'All twelve nodes are connected and answering.',
      req_rate: round(totalReq),
      tok_rate: round(totalTok),
      err_rate: round(totalErr),
      p95_us: Math.round(weightedP95),
      active: Math.round(totalActive),
      conns: Math.round(totalConns),
      headroom: {
        pct: round(snapshot.nodes.reduce((sum, node) => sum + node.headroom_pct, 0) / NODE_COUNT),
        min_pct: hot.headroom_pct,
        min_node: hot.name,
        uniform_low: false,
        nodes_reporting: NODE_COUNT
      },
      saturation: {
        admission_waiters: totalWaiters,
        admission_timeouts: totalTimeouts,
        sessions_busy: totalSessionsBusy,
        sessions_total: totalSessions,
        nodes_reporting: NODE_COUNT
      },
      skew: {
        busiest: hot.name,
        ratio: round(maxShare / (1 / NODE_COUNT), 2),
        max_share: round(maxShare, 4),
        settled: true
      },
      bindings: [{ resource: 'cpu_budget', count: 3, nodes: [snapshot.nodes[HOT].name, snapshot.nodes[3].name, snapshot.nodes[10].name] }],
      first_node: { id: hot.id, name: hot.name, action: 'raise cpu_budget', phase: 'admit', share: 0.9 },
      history,
      discovered: NODE_COUNT,
      active_nodes: NODE_COUNT,
      idle: 0,
      orphaned: 0,
      unreachable: 0,
      stale: 0,
      advice: `Raise cpu_budget on ${hot.name}: it holds 96% of its budget and ${totalTimeouts.toLocaleString('en-US')} runs waited past the queue bound in this window.`
    };
    return snapshot;
  }

  function check(snapshot) {
    const total = snapshot.nodes.reduce((sum, node) => sum + node.point.req_rate, 0);
    if (Math.abs(total - snapshot.fleet.req_rate) > 0.5) throw new Error('fleet rate does not equal the sum of its nodes');
    snapshot.nodes.forEach(node => {
      if (node.history.length !== WINDOW) throw new Error(`${node.name} history is not ${WINDOW} points`);
    });
    if (snapshot.fleet.history.length !== WINDOW) throw new Error('fleet history is not five minutes');
  }

  window.sidekickDemo = {
    copy: {
      status: 'Demo · simulated measurements',
      fleetDescription: 'Simulated fleet of twelve nodes. Every figure is generated in your browser; no node is contacted.',
      freshness: 'Simulated demo · every number is generated in the browser · no node is contacted · not a benchmark.'
    },
    start(receive) {
      let tick = 0;
      let stopped = false;
      const fail = error => {
        stopped = true;
        const band = document.getElementById('demo-band');
        if (band) {
          band.dataset.state = 'error';
          band.textContent = `DEMO · self-check failed: ${error.message}`;
        }
        console.error('sidekick demo self-check:', error);
      };
      const emit = () => {
        if (stopped) return;
        const snapshot = build(tick);
        try {
          check(snapshot);
        } catch (error) {
          fail(error);
          return;
        }
        receive(snapshot, true);
        tick += 1;
      };
      emit();
      setInterval(emit, 1000);
    }
  };
})();
