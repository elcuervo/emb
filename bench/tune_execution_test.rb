# frozen_string_literal: true

# Run inside nix develop with TUNE_MODELS pointing to two ready model configs.
require 'json'
require 'open3'
require 'socket'
require 'tmpdir'

class ExecutionSweepTest
  def initialize
    @pair = File.expand_path(ENV.fetch('TUNE_MODELS'))
    @bin = File.expand_path(ENV.fetch('EMB_BIN', './bin/emb'))
    @driver = File.expand_path('bench/fargate/load.rb')
  end

  def assert(condition, message)
    raise message unless condition
  end

  def run
    with_fixture do |env, pidfile, _dir|
      stdout, stderr, status = sweep(env.merge('CELLS' => 'cold,warm,fixed-no-cache'))
      assert(status.success?, "valid sweep failed: #{stderr}")
      cells = stdout.lines.map { |line| JSON.parse(line) }
      assert(cells.map { |cell| cell.fetch('cell') } == %w[cold warm fixed-no-cache], "unexpected cells: #{stdout}")
      cells.each do |cell|
        expected_hits = cell['cell'] == 'warm' ? 17 : 0
        expected_requests = 17 - expected_hits
        assert(cell['count'] == 17 && cell['clients'] == 3 && cell['pipeline'] == 8,
               "wrong command accounting: #{cell}")
        assert(cell.fetch('models').size == 2, "missing model counters: #{cell}")
        cell.fetch('models').each_value do |delta|
          assert(delta.values_at('cache_hits', 'pool_requests') == [expected_hits, expected_requests],
                 "unexpected cache service: #{cell}")
          assert((expected_hits.zero? ? (1..17) : (0..0)).cover?(delta.fetch('runs')), "unexpected runs: #{cell}")
        end
      end
      assert_stopped(pidfile, 3)
    end

    with_fixture do |env, pidfile, _dir|
      TCPServer.open('127.0.0.1', 0) do |occupied|
        port = occupied.addr[1]
        invalid(env.merge('PORT' => port.to_s), /already occupied/)
        assert(!File.exist?(pidfile), 'started a server on an occupied port')
        Socket.tcp('127.0.0.1', port, connect_timeout: 1, &:close)
      end
    end

    with_fixture do |env, pidfile, dir|
      failed_driver = File.join(dir, 'fail-measurement.rb')
      File.write(failed_driver, <<~'RUBY')
        corpus = ARGV.fetch(ARGV.index('--corpus') + 1)
        abort 'deliberate driver failure' if File.basename(corpus) == 'cold.txt'
        exec RbConfig.ruby, ENV.fetch('SWEEP_REAL_DRIVER'), *ARGV
      RUBY
      invalid(env.merge('LOAD_DRIVER' => failed_driver), /driver failed/)
      assert_stopped(pidfile, 1)
    end

    with_fixture do |env, pidfile, dir|
      prime_second = File.join(dir, 'prime-second.rb')
      File.write(prime_second, <<~'RUBY')
        flag = ->(name) { ARGV.fetch(ARGV.index(name) + 1) }
        if File.basename(flag.call('--corpus')) == 'setup.txt'
          # Prime only the second model with the first cold text before the
          # counter boundary. Both real twin completions remain valid.
          exit 1 unless system('redis-cli', '-e', '-h', '127.0.0.1', '-p', flag.call('--port'),
                               'EMB', flag.call('--second-model'), 'twin inference cold 00000000', out: File::NULL)
        end
        exec RbConfig.ruby, ENV.fetch('SWEEP_REAL_DRIVER'), *ARGV
      RUBY
      invalid(env.merge('LOAD_DRIVER' => prime_second), /cache hits=1, pool requests=16/)
      assert_stopped(pidfile, 1)
    end
    puts 'execution sweep: valid cells, occupied port, failed driver and one-model cache hit verified'
  end

  def with_fixture
    Dir.mktmpdir('emb-tune-test-') do |dir|
      pidfile = File.join(dir, 'server.pids')
      wrapper = File.join(dir, 'emb')
      File.write(wrapper, <<~'SH')
        #!/usr/bin/env bash
        echo "$$" >> "$SWEEP_PIDFILE"
        exec "$SWEEP_REAL_BIN" "$@"
      SH
      File.chmod(0o700, wrapper)
      port = TCPServer.open('127.0.0.1', 0) { |listener| listener.addr[1] }
      yield({ 'TUNE_MODELS' => @pair, 'EMB_BIN' => wrapper, 'LOAD_DRIVER' => @driver,
              'MODES' => 'sequential', 'INTRAS' => '1', 'CELLS' => 'cold', 'N' => '17', 'C' => '3',
              'PIPELINE' => '8', 'PORT' => port.to_s, 'SWEEP_PIDFILE' => pidfile,
              'SWEEP_REAL_BIN' => @bin, 'SWEEP_REAL_DRIVER' => @driver }, pidfile, dir)
    ensure
      if File.exist?(pidfile)
        File.readlines(pidfile).each do |line|
          pid = Integer(line)
          Process.kill('KILL', pid) if alive?(pid)
        end
      end
    end
  end

  def sweep(env)
    Open3.capture3(env, 'bash', 'bench/tune-execution.sh')
  end

  def invalid(env, diagnostic)
    stdout, stderr, status = sweep(env)
    assert(!status.success? && stdout.empty? && stderr.match?(diagnostic),
           "expected failure #{diagnostic}, got #{status}: #{stdout}\n#{stderr}")
  end

  def alive?(pid)
    Process.kill(0, pid)
    true
  rescue Errno::ESRCH
    false
  end

  def assert_stopped(pidfile, expected)
    pids = File.readlines(pidfile).map { |line| Integer(line) }
    assert(pids.size == expected, "expected #{expected} owned server starts, got #{pids}")
    assert(pids.none? { |pid| alive?(pid) }, "owned server leaked: #{pids}")
  end
end

ExecutionSweepTest.new.run
