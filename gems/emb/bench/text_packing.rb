# frozen_string_literal: true

# cd gems/emb && bundle exec ruby bench/text_packing.rb
# Dedicated loopback server on :27531, cache disabled, preloaded fp32 MiniLM,
# one worker, eight intra-op threads, max_length 128, batching enabled.
# Timed work includes collecting, forcing and decoding; checks and EMB.STATS
# are outside. A/A and A/B pairs alternate order. No telemetry required.
require 'emb'

URL = 'redis://127.0.0.1:27531'
ROUNDS = 5
REPLAYS = 2
LIMITS = { max_texts: 8, max_command_bytes: 8192 }.freeze
MIXED = Array.new(8) { |i| [('hello ' * (i.even? ? 17 : 125)) + i.to_s] }.freeze
REPEATS = Array.new(8) { |i| ('hello ' * 49) + (i % 2).to_s }.freeze

# Distinct *calls* even though there are only two distinct input texts.
SCENARIOS = {
  by_length: [:multi, MIXED, 4],
  deduplicate: [:multi, [REPEATS.take(3), REPEATS.drop(3)], 8],
  eager_deduplicate: [false, [REPEATS], 8]
}.freeze

def preflight(client)
  expected = { workers: 1, intra_op_threads: 8, max_length: 128, batch_determinism: 'passed',
               batch_determinism_tolerance: '0', quantization: 'fp32', execution_provider_resolved: 'cpu' }
  info = client.info(:minilm)
  abort "unexpected MiniLM configuration: #{info}" unless info.slice(*expected.keys) == expected
  abort 'disable the response cache first' unless client.config['cache'] == ''
  LIMITS.each do |key, minimum|
    limit = Integer(client.config[key])
    abort "server #{key} below benchmark bound" if limit.positive? && limit < minimum
  end
end

def run_scope(client, groups)
  Emb::BatchScope.wrap do
    pending = groups.map { |texts| client[:minilm][*texts] }
    pending.map(&:to_a)
  end
end

def bytes(groups, results)
  groups.zip(results).flat_map do |texts, result|
    rows = texts.size == 1 ? [result] : result
    abort 'unexpected number of rows' unless rows.size == texts.size
    rows.map { |row| vector_bytes(row) }
  end
end

def vector_bytes(row)
  abort 'invalid MiniLM vector' unless row&.size == 384 && row.all?(&:finite?)

  row.pack('e*')
end

def cpu(stats)
  stats.fetch(:cpu_user_usec) + stats.fetch(:cpu_sys_usec)
end

def counters(before, after)
  keys = %i[total_errors truncated_texts]
  abort 'server errors or truncation' unless before.values_at(*keys) == after.values_at(*keys)

  { cpu_ms: (cpu(after) - cpu(before)) / (1000.0 * REPLAYS),
    tokens: (after[:total_tokens] - before[:total_tokens]).fdiv(REPLAYS),
    commands: (after[:total_requests] - before[:total_requests]).fdiv(REPLAYS) }
end

def measure(client, groups, expected)
  before = client.stats
  started = Process.clock_gettime(Process::CLOCK_MONOTONIC)
  results = Array.new(REPLAYS) { run_scope(client, groups) }
  wall = Process.clock_gettime(Process::CLOCK_MONOTONIC) - started
  stats = counters(before, client.stats)
  results.each { |rows| abort 'output bytes or order changed' unless bytes(groups, rows) == expected }
  stats.merge(ms: wall * 1000 / REPLAYS)
end

def median(values)
  values.sort.fetch(values.size / 2).round(3)
end

def summary(side)
  side.first.keys.to_h { |key| [key, median(side.map { |sample| sample.fetch(key) })] }
end

def report(label, pairs)
  medians = pairs.transpose.map { |side| summary(side) }
  reductions = %i[ms cpu_ms].to_h do |key|
    [key, pairs.map { |a, b| (100 * (1 - (b[key] / a[key]))).round(2) }]
  end
  puts "#{label} median #{medians}; paired savings (%) #{reductions}"
end

def timings(base, other, groups, expected)
  Array.new(ROUNDS) do |round|
    order = round.even? ? [base, other] : [other, base]
    measured = order.map { |client| measure(client, groups, expected) }
    round.even? ? measured : measured.reverse
  end
end

def compare(name, mode, groups, chunk)
  feature = name == :by_length ? :by_length : :deduplicate
  opts = { url: URL, pool: 1, lazy: mode, batch_size: chunk }
  base = Emb.new(**opts)
  opt = Emb.new(**opts, text_packing: LIMITS.merge(feature => [:minilm]))
  expected = bytes(groups, run_scope(base, groups))
  measure(opt, groups, expected)
  report("#{name} A/A", timings(base, base, groups, expected))
  report("#{name} A/B", timings(base, opt, groups, expected))
end

preflight(Emb.new(url: URL))
SCENARIOS.each { |name, args| compare(name, *args) }
