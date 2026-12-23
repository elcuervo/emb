#!/usr/bin/env ruby
# frozen_string_literal: true

# Replay a line-delimited corpus over RESP2. Each client owns a disjoint range
# of requests; a twin sends the same input to both models in one EMB.MULTI.
# Report one latency (ms) per input, in corpus order, only on complete success.

require 'socket'
require 'optparse'
require 'json'

args = { port: 16_379, clients: 4, pipeline: 1, count: 400, model: 'minilm' }
OptionParser.new do |o|
  o.banner = 'Usage: load.rb --corpus FILE --latencies FILE --dim N [options]'
  o.on('--port N', Integer) { |v| args[:port] = v }
  o.on('--clients N', Integer) { |v| args[:clients] = v }
  o.on('--pipeline N', Integer) { |v| args[:pipeline] = v }
  o.on('--count N', Integer) { |v| args[:count] = v }
  o.on('--model M') { |v| args[:model] = v }
  o.on('--dim N', Integer) { |v| args[:dim] = v }
  o.on('--second-model M') { |v| args[:second_model] = v }
  o.on('--second-dim N', Integer) { |v| args[:second_dim] = v }
  o.on('--corpus FILE') { |v| args[:corpus] = v }
  o.on('--latencies FILE') { |v| args[:latencies] = v }
end.parse!

%i[clients pipeline count dim].each do |key|
  abort "#{key} must be positive" unless args[key]&.positive?
end
abort 'expected --corpus and --latencies' unless args[:corpus] && args[:latencies]
if args[:second_model] || args[:second_dim]
  abort 'expected --second-model and positive --second-dim' unless args[:second_model] && args[:second_dim]&.positive?
end

texts = File.foreach(args[:corpus], mode: 'rb', chomp: true).take(args[:count])
abort "corpus smaller than count (#{texts.size} < #{args[:count]})" if texts.size < args[:count]

CLOCK = Process::CLOCK_MONOTONIC

def command(*parts)
  "*#{parts.size}\r\n".b << parts.map { |part| "$#{part.bytesize}\r\n".b << part.b << "\r\n" }.join
end

def expect_header(sock, expected)
  line = sock.gets(1024)
  raise "expected #{expected.inspect}, got #{line.inspect}" unless line == expected
end

def read_embedding(sock, bytes)
  expect_header(sock, "$#{bytes}\r\n")
  body = sock.read(bytes + 2)
  raise 'incomplete embedding or invalid bulk terminator' unless body&.bytesize == bytes + 2 && body.end_with?("\r\n")
end

count, pipeline = args.values_at(:count, :pipeline)
clients = [args[:clients], count].min
model, second = args.values_at(:model, :second_model)
bytes = args[:dim] * 4
second_bytes = args[:second_dim] * 4 if second
latencies = Array.new(count)
errors = Queue.new
gate = Queue.new

threads = clients.times.map do |client|
  first = client * count / clients
  last = (client + 1) * count / clients
  batches = (first...last).each_slice(pipeline).map do |indices|
    payload = ''.b
    indices.each do |i|
      text = texts[i]
      payload << (second ? command('EMB.MULTI', model, text, second, text) : command('EMB', model, text))
    end
    [indices.first, indices.size, payload]
  end
  Thread.new do
    sock = gate.pop
    next unless sock

    begin
      batches.each do |index, size, payload|
        submitted = Process.clock_gettime(CLOCK)
        sock.write(payload)
        size.times do |offset|
          if second
            expect_header(sock, "*2\r\n")
            read_embedding(sock, bytes)
            read_embedding(sock, second_bytes)
          else
            read_embedding(sock, bytes)
          end
          latencies[index + offset] = (Process.clock_gettime(CLOCK) - submitted) * 1000
        end
      end
    rescue StandardError => e
      errors << "client #{client}: #{e.class}: #{e.message}"
    ensure
      sock.close
    end
  end
end

sockets = []
begin
  clients.times do
    sock = Socket.tcp('127.0.0.1', args[:port], connect_timeout: 10)
    sockets << sock
    sock.timeout = 30
  end
  start = Process.clock_gettime(CLOCK)
  sockets.each { |sock| gate << sock }
rescue StandardError => e
  sockets.each(&:close)
  clients.times { gate << nil }
  errors << "connect: #{e.class}: #{e.message}"
end
threads.each(&:join)
wall = Process.clock_gettime(CLOCK) - start if start

abort "load.rb: #{errors.pop}" unless errors.empty?
File.write(args[:latencies], latencies.join("\n") + "\n")
puts JSON.generate(count: count, clients: args[:clients], pipeline: pipeline, wall_seconds: wall)
