#!/usr/bin/env ruby
# frozen_string_literal: true

# Compare matching JSONL replays. Fail closed on incomplete pairs, different
# work, changed output or any failed acceptance gate.
require 'json'

def median(values)
  v = values.sort
  (v[(v.size - 1) / 2] + v[v.size / 2]) / 2.0
end

def summary(values)
  [median(values), values.min, values.max].map { |v| v.round(2) }
end

def pairs(rows, other)
  groups = rows.group_by { |r| r.fetch('pair') }
  raise 'need at least five contiguous pairs' unless groups.size >= 5 && groups.keys.sort == (0...groups.size).to_a

  groups.values.map do |group|
    expected = other == 'candidate' ? %w[base candidate] : %w[base cap128 repeat]
    raise 'incomplete or duplicate arms' unless group.map { |r| r.fetch('arm') }.sort == expected

    %W[base #{other}].map { |arm| group.find { |r| r.fetch('arm') == arm } }
  end
end

def change(pairs, key)
  pairs.map { |a, b| 100.0 * (b.fetch(key) - a.fetch(key)) / a.fetch(key) }
end

def load_cells(file)
  File.readlines(file).map do |line|
    r = JSON.parse(line)
    raise 'cache service or failed replay' unless r.fetch('errors').zero? && r.fetch('hits').zero?
    %w[slots runs tokens].each { |k| r[k] = r.fetch("minilm_#{k}") + r.fetch("bge_#{k}") }
    %w[alloc_bytes allocs].each { |k| r[k] = r.fetch(k).fdiv(r.fetch('commands')) }
    r
  end.group_by { |r| r.fetch('cell') }
end

abort 'usage: ruby bench/padding_report.rb CONTROL.jsonl [POLICY.jsonl]' unless (1..2).cover?(ARGV.size)
control = load_cells(ARGV[0])
policy = ARGV[1] && load_cells(ARGV[1])
raise 'different or empty cells' if control.empty? || (policy && control.keys.sort != policy.keys.sort)

failures = []
control.each do |cell, rows|
  aa = pairs(rows, 'repeat')
  ab = policy ? pairs(policy.fetch(cell), 'candidate') : pairs(rows, 'cap128')
  identity = %w[corpus clients commands rows minilm_tokens bge_tokens reply_digest]
  raise "work or output mismatch in #{cell}" unless (rows + ab.flatten).map { |r| r.fetch_values(*identity) }.uniq.one?

  result = { cell: cell, pairs: ab.size, rows: rows.first.fetch('rows'), tokens: rows.first.fetch('tokens') }
  %w[rate cpu_ms slots runs p50 p95 p99 rss_mib alloc_bytes allocs].each do |key|
    a, b = ab.transpose.map { |side| side.map { |r| r.fetch(key) } }
    noise = change(aa, key).map(&:abs).max
    deltas = change(ab, key)
    delta = median(deltas)
    better = key == 'rate' ? 1 : -1
    wins = deltas.count { |d| d * better > 0 }
    result[key] = { a: summary(a), b: summary(b), delta: delta.round(2), noise: noise.round(2), wins: wins }
    next unless policy

    case cell
    when 'shuffled'
      if %w[rate cpu_ms].include?(key) && (delta * better < 10 || delta * better <= noise || wins * 5 < ab.size * 4)
        failures << "#{cell}: #{key} improvement below gate"
      end
      failures << 'shuffled: no slot reduction' if key == 'slots' && delta >= 0
    when 'staggered'
      failures << "#{cell}: #{key} did not improve" if %w[rate cpu_ms slots].include?(key) && delta * better <= 0
    else
      limit = { 'rate' => 5, 'cpu_ms' => 5, 'p95' => 10, 'rss_mib' => 10 }[key]
      failures << "#{cell}: #{key} regression" if limit && -delta * better > [limit, noise].max
    end
  end
  puts JSON.generate(result)
end
abort failures.join("\n") unless failures.empty?
