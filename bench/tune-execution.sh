#!/usr/bin/env bash
# Sweep ONNX execution mode and intra-op threads on same-text twin EMB.MULTI.
# Run inside nix develop. Optional comma-separated MODES (sequential,parallel),
# INTRAS (1,4), CELLS (cold,warm,fixed-no-cache); PORT=16381 N=3000 C=16 PIPELINE=1.
# TUNE_MODELS: YAML with a models mapping of two explicit model configs with dims.
# Model paths are relative to the repo root. EMB_BIN and LOAD_DRIVER override tools.
# ORT_LIB optionally supplies the ONNX Runtime library directory explicitly.
set -euo pipefail
cd "$(dirname "$0")/.."
exec ruby - <<'RUBY'
require 'json'
require 'open3'
require 'socket'
require 'tmpdir'
require 'yaml'

HOST = '127.0.0.1'
CACHE = '32MB'
CACHE_BYTES = 32_000_000

class InvalidCell < StandardError; end

class ExecutionSweep
  def initialize
    @port = positive('PORT', '16381')
    raise ArgumentError, 'PORT must be at most 65535' if @port > 65_535

    @count = positive('N', '3000')
    @clients = positive('C', '16')
    @pipeline = positive('PIPELINE', '1')
    @modes = choices('MODES', %w[sequential parallel])
    @intras = choices('INTRAS', %w[1 4]).map(&:to_i)
    @cells = choices('CELLS', %w[cold warm fixed-no-cache])
    @bin = File.expand_path(ENV.fetch('EMB_BIN', './bin/emb'))
    @driver = File.expand_path(ENV.fetch('LOAD_DRIVER', 'bench/fargate/load.rb'))
    @ort_lib = ENV['ORT_LIB']
    @proxy = ENV['TUNE_MODELS']
    @models = if @proxy
                YAML.safe_load_file(@proxy).fetch('models')
              else
                {
                  'siglip2' => {
                    'onnx' => './models/siglip2/text_model_int8.onnx',
                    'tokenizer' => './models/siglip2/tokenizer.json', 'output_tensor' => 'text_embeds',
                    'pooling' => 'none', 'normalize' => true, 'dim' => 768, 'max_length' => 64
                  },
                  'minilm' => {
                    'onnx' => './models/minilm/model.onnx',
                    'tokenizer' => './models/minilm/tokenizer.json', 'dim' => 384
                  }
                }
              end
    unless @models.is_a?(Hash) && @models.size == 2 && @models.all? do |name, cfg|
      name.is_a?(String) && !name.empty? && cfg.is_a?(Hash) &&
        cfg['dim'].is_a?(Integer) && cfg['dim'].positive?
    end
      raise ArgumentError, 'expected two named models with explicitly configured positive dims'
    end
  end

  def run
    @modes.product(@intras, @cells).each do |mode, intra, cell|
      result = Dir.mktmpdir('emb-tune-') { |dir| run_cell(dir, mode, intra, cell) }
      puts JSON.generate(result)
    rescue StandardError => e
      raise InvalidCell, "mode=#{mode} intra=#{intra} cell=#{cell}: #{e.message}"
    end
  end

  private

  def positive(name, default)
    value = Integer(ENV.fetch(name, default), 10)
    raise ArgumentError, "#{name} must be positive" unless value.positive?

    value
  end

  def choices(name, defaults)
    values = ENV.fetch(name, defaults.join(',')).split(',', -1)
    if values.empty? || values.uniq != values || !(values - defaults).empty?
      raise ArgumentError, "#{name} must select from #{defaults.join(',')} without duplicates"
    end

    values
  end

  def monotonic
    Process.clock_gettime(Process::CLOCK_MONOTONIC)
  end

  def redis(*args, format: '--json')
    out, err, status = Open3.capture3('redis-cli', '-2', format, '-e', '-h', HOST, '-p', @port.to_s, *args)
    raise InvalidCell, "#{args.join(' ')} failed: #{[out.strip, err.strip].reject(&:empty?).join(' ')}" unless status.success?

    format == '--json' ? JSON.parse(out) : out
  end

  def wait_ready(pid)
    deadline = monotonic + 120
    loop do
      if Process.waitpid(pid, Process::WNOHANG)
        raise InvalidCell, "owned server exited before readiness (#{$?})"
      end
      begin
        return if redis('EMB.READY') == 'OK'
      rescue InvalidCell
        # Connection refused or still loading.
      end
      raise InvalidCell, 'owned server not ready within 120s' if monotonic >= deadline

      sleep 0.2
    end
  end

  def stop(pid)
    return if Process.waitpid(pid, Process::WNOHANG)

    Process.kill('TERM', pid)
    deadline = monotonic + 5
    loop do
      return if Process.waitpid(pid, Process::WNOHANG)
      break if monotonic >= deadline

      sleep 0.02
    end
    Process.kill('KILL', pid)
    Process.waitpid(pid)
    raise InvalidCell, 'owned server did not stop after SIGTERM'
  rescue Errno::ECHILD
    # The readiness loop already reaped the process.
  end

  def info(pid, cached)
    fields = redis('INFO', 'server', 'cache', format: '--raw').each_line.filter_map do |line|
      line.strip.split(':', 2) if !line.start_with?('#') && line.include?(':')
    end.to_h
    raise InvalidCell, "port #{@port} is not served by owned pid #{pid}" unless fields['process_id'] == pid.to_s

    expected = cached ? CACHE_BYTES : 0
    actual = fields['cache_max_bytes']
    raise InvalidCell, "server cache limit #{actual.inspect}, expected #{expected}" unless actual == expected.to_s
  end

  def snapshot(pid, cached)
    info(pid, cached)
    @models.map do |name, cfg|
      row = redis('EMB.INFO', name).each_slice(2).to_h
      unless row['dim'] == cfg.fetch('dim') && row.fetch('embed_sessions_total').positive?
        raise InvalidCell, "#{name}: model pool is not ready at expected dimension #{cfg.fetch('dim')}"
      end
      [row.fetch('cache_hits') { cached ? raise(InvalidCell, "#{name}: missing cache_hits") : 0 },
       row.fetch('requests'), row.fetch('embed_runs')]
    end
  end

  def counters(before, after, cell)
    @models.keys.each_with_index.to_h do |name, i|
      hits, requests, runs = after[i].zip(before[i]).map { |finish, start| finish - start }
      expected_hits = cell == 'warm' ? @count : 0
      expected_requests = @count - expected_hits
      expected_runs = expected_requests.zero? ? (0..0) : (1..expected_requests)
      unless hits == expected_hits && requests == expected_requests && expected_runs.cover?(runs)
        raise InvalidCell, "#{name}: cache hits=#{hits}, pool requests=#{requests}, runs=#{runs}; " \
                           "expected #{expected_hits}, #{expected_requests}, #{expected_runs}"
      end
      [name, { cache_hits: hits, pool_requests: requests, runs: runs }]
    end
  end

  def drive(corpus, latencies, count)
    (first, first_cfg), (second, second_cfg) = @models.to_a
    out, status = Open3.capture2(RbConfig.ruby, @driver, '--port', @port.to_s, '--clients', @clients.to_s,
                                 '--count', count.to_s, '--pipeline', @pipeline.to_s,
                                 '--model', first, '--dim', first_cfg.fetch('dim').to_s,
                                 '--second-model', second, '--second-dim', second_cfg.fetch('dim').to_s,
                                 '--corpus', corpus, '--latencies', latencies)
    raise InvalidCell, "driver failed (#{status})" unless status.success?

    report = JSON.parse(out)
    unless report.values_at('count', 'clients', 'pipeline') == [count, @clients, @pipeline] &&
           report.fetch('wall_seconds').positive? && report.fetch('wall_seconds').finite?
      raise InvalidCell, "invalid driver report: #{report.inspect}"
    end

    report
  end

  def run_cell(dir, mode, intra, cell)
    Socket.open(Socket::AF_INET, Socket::SOCK_STREAM) do |probe|
      probe.setsockopt(Socket::SOL_SOCKET, Socket::SO_REUSEADDR, 1)
      probe.bind(Socket.sockaddr_in(@port, HOST))
    rescue Errno::EADDRINUSE
      raise InvalidCell, "port #{@port} is already occupied"
    end
    cached = cell != 'fixed-no-cache'
    address = "#{HOST}:#{@port}"
    config = File.join(dir, 'config.yaml')
    models = @models.transform_values do |cfg|
      cfg.merge('execution_mode' => mode, 'intra_op_threads' => intra, 'preload' => true)
    end
    File.write(config, YAML.dump('listen' => address, 'cache' => cached ? CACHE : '', 'models' => models))
    setup = File.join(dir, 'setup.txt')
    corpus = File.join(dir, "#{cell}.txt")
    latencies = File.join(dir, 'latencies.txt')
    File.write(setup, "twin inference setup 00000000\n")
    File.open(corpus, 'w') do |file|
      @count.times do |i|
        id = cell == 'fixed-no-cache' ? 0 : i
        file.printf("twin inference %s %08d\n", cell, id)
      end
    end

    log = File.join(dir, 'server.log')
    command = [@bin, '-config', config, '-listen', address]
    command.concat(['-ort-lib', @ort_lib]) if @ort_lib
    begin
      pid = Process.spawn(*command, out: log, err: [:child, :out])
      wait_ready(pid)
      info(pid, cached)
      drive(setup, latencies, 1)
      drive(corpus, latencies, @count) if cell == 'warm'
      before = snapshot(pid, cached)
      File.unlink(latencies)
      report = drive(corpus, latencies, @count)
      report.merge!(mode: mode, intra_op_threads: intra, cell: cell, model_pair: @proxy ? 'proxy' : 'default',
                    models: counters(before, snapshot(pid, cached), cell))
      values = File.readlines(latencies).map { |line| Float(line) }.sort!
      unless values.size == @count && values.first >= 0 && values.last.finite?
        raise InvalidCell, "invalid latency samples (#{values.size}, expected #{@count})"
      end
      [50, 95, 99].each { |p| report["p#{p}_ms"] = values[(@count * p + 99) / 100 - 1] }
      report['commands_per_second'] = @count / report.fetch('wall_seconds')
      report
    rescue StandardError
      warn File.read(log) if File.exist?(log)
      raise
    ensure
      stop(pid) if pid
    end
  end
end

%w[INT TERM].each { |signal| Signal.trap(signal) { raise Interrupt, "received SIG#{signal}" } }
begin
  ExecutionSweep.new.run
rescue StandardError, Interrupt => e
  abort "execution sweep: #{e.message}"
end
RUBY
