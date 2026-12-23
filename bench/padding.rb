#!/usr/bin/env ruby
# frozen_string_literal: true

# Compare isolated server test binaries. JSON Lines on stdout, startup and
# diagnostics on stderr. No clocks or allocation counters shared with Ruby.
require 'digest'
require_relative 'fargate/load'

class PaddingServer
  def initialize(binary, limit, library: nil)
    @control, child = UNIXSocket.pair
    env = { 'EMB_PADDING_FD' => '3', 'EMB_PADDING_LIMIT' => limit.to_s }
    env['EMB_TEST_ORT_LIB'] = File.expand_path(library) if library
    @pid = Process.spawn(env, File.expand_path(binary), '-test.run=^$', '-test.bench=^BenchmarkPaddingReplay$',
                         '-test.benchtime=1x', 3 => child, out: :err, chdir: File.expand_path('../internal/server', __dir__))
    child.close
    @control.timeout = 60
    layout = JSON.parse(@control.readline)
    warn JSON.generate(layout.merge(binary: binary))
    @port = Integer(layout.fetch('addr').split(':').last)
  ensure
    unless @port
      child&.close
      close if @control
    end
  end

  def close
    @control.close
    return unless @pid

    pid, @pid = @pid, nil
    status = wait_for_exit(pid, 3)
    unless status
      signal_child(pid, 'TERM')
      unless wait_for_exit(pid, 1)
        signal_child(pid, 'KILL')
        Process.detach(pid).join(1)
      end
    end
    return if $! # Preserve the startup or replay error that triggered cleanup.

    raise 'server benchmark shutdown timed out' unless status
    raise 'server benchmark failed' unless status.success?
  end

  def snapshot
    @control.puts('snapshot')
    JSON.parse(@control.readline)
  end

  # Build the reference outside the timed pass. One connection at depth one
  # leaves no other request to pad a row, even when the replay sends arrays.
  def solo_digest(texts, twin)
    replies = []
    options = { port: @port, clients: 1, pipeline: 1, model: 'minilm', dim: 384, replies: replies }
    options.merge!(second_model: 'bge', second_dim: 384) if twin
    CorpusReplay.run(twin ? texts : texts.flatten, **options)
    reply_digest(replies)
  end

  # BenchmarkPaddingReplay enforces an empty cache and a drained, error-free
  # pool at each snapshot. Requests count commands; runs count physical batches.
  def replay(texts, clients, models)
    options = { port: @port, clients: clients, pipeline: 1, model: models.first, dim: 384 }
    options.merge!(second_model: models.last, second_dim: 384) if models.size == 2
    replies = Array.new(texts.size)
    before = snapshot
    samples, wall = CorpusReplay.run(texts, **options, replies: replies)
    after = snapshot
    delta = after.to_h { |k, v| [k, v - before.fetch(k)] }
    lengths = texts.flatten.map { |s| [s.split.size + 2, 128].min }
    total = lengths.sum
    width = lengths.max
    %w[minilm bge].each do |model|
      active = models.include?(model)
      count = active ? texts.size : 0
      tokens = active ? total : 0
      rows = active ? lengths.size : 0
      raise "invalid request count: #{delta}" unless delta.fetch("#{model}_requests") == count
      raise "wrong real tokens: #{delta}" unless delta.fetch("#{model}_tokens") == tokens
      runs = delta.fetch("#{model}_runs")
      raise "invalid runs: #{delta}" unless active ? runs.between?(1, rows) : runs.zero?

      slots = delta.fetch("#{model}_slots")
      minimum = runs == 1 ? rows * width : tokens
      maximum = runs == rows ? tokens : rows * width
      raise "invalid slots: #{delta}" unless slots.between?(minimum, maximum)
    end
    [replies, delta, samples, wall, after.fetch('rss')]
  end

  def measure(texts, clients, twin)
    replies, delta, samples, wall, rss = replay(texts, clients, twin ? %w[minilm bge] : %w[minilm])
    samples.sort!
    raise 'incomplete results' unless samples.size == texts.size && samples.first.positive?
    [50, 95, 99].each { |p| delta["p#{p}"] = samples[(samples.size * p + 99) / 100 - 1] }
    delta.merge!(rss_mib: rss / 1048576.0, commands: texts.size, clients: clients,
                 rows: texts.flatten.size * (twin ? 2 : 1), rate: texts.size / wall,
                 cpu_ms: delta.fetch('cpu_us') / 1000.0 / texts.size, errors: 0, hits: 0)
    delta.delete('rss')
    delta[:reply_digest] = reply_digest(replies)
    delta
  end

  private

  def wait_for_exit(pid, seconds)
    deadline = Process.clock_gettime(Process::CLOCK_MONOTONIC) + seconds
    loop do
      result = Process.wait2(pid, Process::WNOHANG)
      return result.last if result
      return if Process.clock_gettime(Process::CLOCK_MONOTONIC) >= deadline

      sleep 0.05
    end
  end

  def signal_child(pid, signal)
    Process.kill(signal, pid)
  rescue Errno::ESRCH
    # The child exited between the poll and the signal; still reap it.
  end

  def reply_digest(replies)
    digest = Digest::SHA256.new
    replies.each { |rows| rows.each { |vector| digest.update(vector) } }
    digest.hexdigest
  end
end

# Each aligned client's contiguous range has all three lengths. A staggered
# client starts one phase later; shuffle permutes the same corpus globally.
def workloads(count, id_words)
  raise 'count must be a positive multiple of 24' unless count.positive? && (count % 24).zero?
  raise 'use 2 or 3 identifier words and enough unique ids' unless [2, 3].include?(id_words) && count <= 26**id_words

  build = lambda do |lengths|
    Array.new(count) do |i|
      # Separate one-letter words keep both tokenizers' lengths independent
      # of the identifier, including when the long tail is truncated.
      id = Array.new(id_words) { |k| (97 + i / (26**k) % 26).chr }.join(' ')
      id + ' river' * lengths[i % lengths.size]
    end
  end
  aligned = build.call([8, 40, 160])
  raise 'corpus identifiers repeated' unless aligned.uniq.size == count
  staggered = aligned.each_slice(count / 8).with_index.flat_map { |part, i| part.rotate(i % 3) }
  shuffled = aligned.shuffle(random: Random.new(20_261_012))
  { 'shuffled' => shuffled, 'staggered' => staggered, 'aligned' => aligned,
    'short' => build.call([8]), 'long' => build.call([160]), 'serial' => shuffled,
    'single' => shuffled, 'multi-text' => shuffled.each_slice(3).to_a }
end

# Only the candidate sees mixed commands. The original binary establishes
# exact per-model bytes with one single-text EMB in flight across both models.
def verify_padding(base, candidate, iterations)
  raise 'need at least two iterations' if iterations < 2

  lengths = [3, 4, 5, 13, 15, 16, 45, 47, 48, 63, 64, 127, 128, 162]
  words = %w[red tree water green dog blue stone river]
  repeated = lengths.map { |n| 'river' + ' river' * (n - 3) }
  # Vary the prefix too, so the last two inputs remain distinct at the cap.
  varied = lengths.to_h do |n|
    [n, Array.new(n - 2) { |i| words[(n + i) % words.size] }.join(' ')]
  end
  texts = repeated + varied.values
  models = %w[minilm bge]
  reference = models.to_h do |model|
    replies, delta = base.replay(texts, 1, [model])
    raise "not serialized: #{delta}" unless delta.fetch("#{model}_runs") == texts.size

    [model, texts.zip(replies.map(&:first)).to_h]
  end

  # These scalar tails all cross a vector boundary before the next width.
  # No padding is possible, including when the final text is truncated.
  tails = varied.fetch_values(5, 13, 45, 63, 127, 162)
  %w[forward reverse].each do |order|
    batches = [repeated, varied.values, repeated.zip(varied.values.reverse).flatten]
    twins = texts
    forced = tails
    if order == 'reverse'
      batches = batches.reverse.map(&:reverse)
      twins = twins.reverse
      forced = forced.reverse
    end

    check = lambda do |cell, active, commands, clients, expected, exact_runs: nil|
      iterations.times do |i|
        replies, delta = candidate.replay(commands, clients, active)
        label = "#{cell} #{active.join('+')} #{order} iteration #{i + 1}"
        unless replies == expected
          index = commands.each_index.find { |j| replies[j] != expected[j] }
          row = expected[index].each_index.find { |j| replies[index][j] != expected[index][j] }
          raise "embedding drift from solo: #{label} command #{index} row #{row}"
        end
        if exact_runs && delta.fetch("#{active.first}_runs") != exact_runs
          raise "expected #{exact_runs} unpadded runs: #{label} #{delta}"
        end
        counters = delta.select { |key, _| key.start_with?('minilm_', 'bge_') }
        puts JSON.generate(counters.merge(cell: cell, models: active, order: order, iteration: i + 1,
                                          clients: clients, commands: commands.size, errors: 0, hits: 0))
      end
    end

    models.each do |model|
      solo = reference.fetch(model)
      check.call('cross-tail', [model], [forced], 1, [solo.fetch_values(*forced)], exact_runs: forced.size)
      check.call('multi-text', [model], batches, batches.size, batches.map { |batch| solo.fetch_values(*batch) })
    end
    check.call('twin', models, twins, 8, twins.map { |text| models.map { |model| reference.fetch(model).fetch(text) } })
  end
end

return unless $PROGRAM_NAME == __FILE__

verify = ARGV.first == '--verify'
ARGV.shift if verify
base, candidate = ARGV
unless ARGV.size == 2 && !(verify && candidate == 'control')
  abort 'usage: ruby bench/padding.rb BASE.test {control|CANDIDATE.test} or ruby bench/padding.rb --verify BASE.test CANDIDATE.test'
end
control = candidate == 'control'
unless verify
  count = Integer(ENV.fetch('COUNT', 24))
  pairs = Integer(ENV.fetch('PAIRS', 5))
  raise 'need at least five pairs' if pairs < 5
  id_words = Integer(ENV.fetch('ID_WORDS', 2))
  cells = workloads(count, id_words)
  selected = ENV.fetch('CELLS', cells.keys.join(',')).split(',')
end
servers = {}
$stdout.sync = true
begin
  servers['base'] = PaddingServer.new(base, 16_384)
  other = control ? 'cap128' : 'candidate'
  servers[other] = PaddingServer.new(control ? base : candidate, control ? 128 : 16_384,
                                     library: control ? nil : ENV['CANDIDATE_ORT_LIB'])
  if verify
    verify_padding(servers.fetch('base'), servers.fetch(other), Integer(ENV.fetch('ITERATIONS', 5)))
    return
  end

  servers.each_value { |server| server.measure(cells.fetch('aligned').first(3), 1, true) }
  selected.each do |name|
    texts = cells.fetch(name)
    clients = name == 'serial' ? 1 : 8
    twin = !%w[single multi-text].include?(name)
    digest = Digest::SHA256.hexdigest(texts.flatten.sort.join("\n"))
    unless %w[short long].include?(name)
      raise 'corpus mismatch' unless texts.flatten.sort == cells.fetch('aligned').sort
    end
    distribution = clients.times.map do |i|
      range = (i * texts.size / clients)...((i + 1) * texts.size / clients)
      texts[range].flatten.map { |s| s.split.size - id_words }.tally
    end
    warn JSON.generate(cell: name, corpus: digest, client_lengths: distribution)
    expected = servers.fetch('base').solo_digest(texts, twin)
    pairs.times do |pair|
      arms = control ? %w[base repeat cap128] : %w[base candidate]
      arms.reverse! if !control && pair.odd?
      arms.each do |arm|
        result = servers.fetch(arm == 'repeat' ? 'base' : arm).measure(texts, clients, twin)
        raise "embedding drift from solo: #{name} #{arm}" unless expected == result.fetch(:reply_digest)
        puts JSON.generate(result.merge(cell: name, arm: arm, pair: pair, corpus: digest))
      end
    end
  end
ensure
  begin
    servers['base']&.close
  ensure
    servers[other]&.close
  end
end
