# frozen_string_literal: true

require 'emb'
require 'json'

def clock
  Process.clock_gettime(Process::CLOCK_MONOTONIC)
end

def search(client, query)
  Emb::BatchScope.wrap do
    sig = client[:sig][query[0, 126]]
    e5 = client[:e5]["query: #{query}"]
    [sig.to_a, e5.to_a].each do |vec|
      raise 'bad embedding' unless vec.length == 768 && vec.all?(&:finite?) && vec.any?(&:nonzero?)
    end
  end
end

srand(648)
options = JSON.parse(ARGV.fetch(0), symbolize_names: true)
options[:connection_lifetime] = :adaptive if options[:connection_lifetime] == 'adaptive'
# Each Puma worker owns a five-socket pool. Establish every flow before the replay.
clients = Array.new(20) do
  client = Emb.new(url: 'redis://127.0.0.1:16400', pool: 5, lazy: :batch, read_timeout: 5,
                   reconnect_attempts: 1, **options)
  5.times { raise 'ping failed' unless client.ping == 'PONG' }
  client
end
rng = Random.new(648)
terms = %w[winter sunrise sunset foggy spring summer warm bright blue urban yellow peaceful tropical autumn holiday rustic cozy snow misty busy rainy stormy].product(
  %w[forest beach cafe office laptop skyline valley river ocean mountains city park desert coffee road street waterfall wedding garden family train boat]
).map { |pair| pair.join(' ') }
jobs = Queue.new
workers = clients.flat_map do |client|
  Array.new(5) do
    Thread.new do
      while (job = jobs.pop)
        due, text, replies = job
        search(client, text)
        replies << (clock - due) * 1000
      end
    end
  end
end
Thread.abort_on_exception = true
$stdout.sync = true
[['normal', 65, 0.31], ['peak', 90, 0.35], ['low_hit', 70, 0.18]].each do |label, rate, fraction|
  count = rate * 6
  hits = (count * fraction).round
  queries = Array.new(hits) { "sunlit lake #{rng.rand(5)}" }
  queries.concat(Array.new(count - hits) { "#{terms.sample(random: rng)} #{terms.sample(random: rng)}" })
  queries.shuffle!(random: rng)
  gaps = Array.new(count) { -Math.log(1 - rng.rand) }
  scale = count.to_f / rate / gaps.sum
  replies = Queue.new
  due = clock
  queries.zip(gaps).each do |text, gap|
    due += gap * scale
    sleep([0, due - clock].max)
    jobs << [due, text, replies]
  end
  times = Array.new(count) { replies.pop }.sort
  puts JSON.generate(phase: label, n: count, p50: times[count / 2].round(2), p95: times[(count * 0.95).ceil - 1].round(2),
                     p99: times[(count * 0.99).ceil - 1].round(2))
  # Take counters after all replies, before sending the next phase.
  STDIN.readline
end
jobs.close
workers.each(&:value)
